package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOrionRoutingReloadAndTimings(t *testing.T) {
	calls := make(chan map[string]any, 3)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if json.UnmarshalRead(r.Body, &req) != nil {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		calls <- req
		io.WriteString(w, `{"status":"completed","service_tier":"default","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"route\":\"llm\"}"}]}]}`)
	}))
	defer mock.Close()
	ctx := t.Context()
	control := configurationFixture(t, `{"mode":"hybrid","llm_base_url":"`+mock.URL+`","llm_api":"responses","llm_model":"main","routing":{"rules":[],"classifier":{"enabled":true}}}`)
	client := newLLMClient(control.active, "")
	client.Generation = control.generation
	client.Observe = control.observeGeneration
	control.engine.LLM = client
	_, err := control.Set(ctx, map[string]jsontext.Value{
		"llm_reasoning_effort":                jsontext.Value(`"medium"`),
		"llm_service_tier":                    jsontext.Value(`"fast"`),
		"routing.classifier.model":            jsontext.Value(`"small"`),
		"routing.classifier.reasoning_effort": jsontext.Value(`"low"`),
		"routing.classifier.service_tier":     jsontext.Value(`"default"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if model, effort, tier := control.generation(); model != "main" || effort != "" || tier != "" {
		t.Fatal("unapplied changes leaked")
	}
	next, err := readConfig(control.path)
	if err != nil || requiresRestart(control.active, next) {
		t.Fatalf("restart unexpectedly required: %v", err)
	}
	if _, err := control.Apply(ctx, "reload"); err != nil {
		t.Fatal(err)
	}
	decision := control.engine.Decide(ctx, "test classification")
	if decision.Source != "classifier" || decision.Route != "llm" {
		t.Fatalf("bad route: %+v", decision)
	}
	if _, err := client.Complete(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("got %d requests", len(calls))
	}
	first, second := <-calls, <-calls
	if first["model"] != "small" || first["service_tier"] != nil || second["model"] != "main" || second["service_tier"] != "fast" {
		t.Fatal("classifier overrides leaked into the main request")
	}
	stats := control.generationStats()
	if len(stats) != 2 || stats["classifier"].Effort != "low" || stats["main"].Effort != "medium" || stats["main"].Actual != "default" {
		t.Fatalf("wrong timing data: %+v", stats)
	}
	delete(stats, "main")
	if len(control.generationStats()) != 2 {
		t.Fatal("shared mutable stats")
	}
}

func TestOrionRejectInvalidSettings(t *testing.T) {
	for _, body := range []string{
		`{"llm_api":"responses","llm_service_tier":"turbo"}`,
		`{"llm_api":"responses","routing":{"classifier":{"service_tier":"bogus"}}}`,
		`{"llm_api":"responses","routing":{"classifier":{"model":"a b"}}}`,
		`{"llm_api":"responses","routing":{"classifier":{"reasoning_effort":"turbo"}}}`,
		`{"llm_api":"chat_completions","routing":{"classifier":{"model":"m"}}}`,
	} {
		if _, err := parseConfig([]byte(body), false); err == nil {
			t.Fatal("accepted " + body)
		}
	}
	if _, err := parseConfig([]byte(`{"llm_api":"responses","routing":{"classifier":{"reasoning_effort":"default"}}}`), false); err != nil {
		t.Fatal(err)
	}
}
