package llm

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const timedResponse = `{"status":"completed","service_tier":"default","reasoning":{"effort":"low"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`

func TestOrionClassifierScopeAndReporting(t *testing.T) {
	var requests []map[string]any
	var reports []Measurement
	c := chatGPTFixtureClient(t, func(r *http.Request) string {
		var body map[string]any
		if err := json.UnmarshalRead(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, body)
		return completedEvent(timedResponse)
	})
	c.Generation = func() (string, string, string) { return "main", "medium", "fast" }
	c.Observe = func(m Measurement) { reports = append(reports, m) }
	ctx := t.Context()
	if _, err := c.Complete(WithClassifier(ctx, "route", "low", "ultrafast"), nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Complete(ctx, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Complete(WithClassifier(ctx, "", "default", "default"), nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Complete(WithClassifier(ctx, "", "", ""), nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Chat(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i, r := range requests {
		model, effort, tier := "main", "medium", "priority"
		if i == 0 {
			model, effort, tier = "route", "low", "ultrafast"
		}
		if i == 2 {
			if r["reasoning"] != nil || r["service_tier"] != nil || r["model"] != "main" {
				t.Fatal("did not clear overrides")
			}
		} else if r["model"] != model || r["service_tier"] != tier || r["reasoning"].(map[string]any)["effort"] != effort {
			t.Fatalf("wrong request %d: %v", i, r)
		}
		m := reports[i]
		if m.Classifier != (i == 0 || i == 2 || i == 3) || m.Actual != "default" || m.ActualEffort != "low" || m.Retry || !m.Success || m.At.IsZero() {
			t.Fatalf("incorrect report: %+v", m)
		}
	}
	if len(requests) != 5 || reports[0].Requested != "ultrafast" || reports[4].Requested != "fast" {
		t.Fatal("lost request or unexpected retry")
	}
}

func TestOrionBoundedTierFallback(t *testing.T) {
	for _, api := range []string{"chatgpt", "responses"} {
		for _, tc := range []struct {
			status int
			param  string
			retry  bool
		}{
			{400, "service_tier", true}, {422, "service_tier", true}, {400, "model", false}, {403, "service_tier", false}, {429, "service_tier", false}, {500, "service_tier", false},
		} {
			t.Run(fmt.Sprintf("%s-%d-%s", api, tc.status, tc.param), func(t *testing.T) {
				count := 0
				var m Measurement
				c := &Client{API: api, BaseURL: "https://api.openai.com/v1", Model: "fixture", ServiceTier: "fast", Observe: func(report Measurement) { m = report }}
				c.AccessToken = chatGPTFixtureClient(t, nil).AccessToken
				c.HTTP = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					count++
					var request map[string]any
					if json.UnmarshalRead(r.Body, &request) != nil {
						t.Fatal("bad request")
					}
					status := tc.status
					body := fmt.Sprintf(`{"error":{"param":%q,"code":"unsupported_value","message":"private test message"}}`, tc.param)
					if count == 1 {
						want := "fast"
						if api == "chatgpt" {
							want = "priority"
						}
						if request["service_tier"] != want {
							t.Fatal("wrong tier")
						}
					} else {
						if request["service_tier"] != nil || count > 2 {
							t.Fatal("unbounded retry")
						}
						status = 200
						body = timedResponse
						if api == "chatgpt" {
							body = completedEvent(body)
						}
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
				})}
				_, err := c.Complete(t.Context(), nil, false)
				if (err == nil) != tc.retry || m.Success != tc.retry || m.Retry != tc.retry || (count == 2) != tc.retry {
					t.Fatalf("count=%d error=%v report=%+v", count, err, m)
				}
				if err != nil && strings.Contains(err.Error(), "private") {
					t.Fatal("unsafe error")
				}
			})
		}
	}
}

func TestOrionUnknownProviderValues(t *testing.T) {
	var m Measurement
	c := chatGPTFixtureClient(t, func(*http.Request) string {
		return completedEvent(strings.NewReplacer("default", "secret", "low", "secret").Replace(timedResponse))
	})
	c.Observe = func(report Measurement) { m = report }
	if _, err := c.Complete(t.Context(), nil, false); err != nil || !m.Success || m.Actual != "" || m.ActualEffort != "" {
		t.Fatalf("report=%+v err=%v", m, err)
	}
}
