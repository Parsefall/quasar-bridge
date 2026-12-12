package llm

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"time"
)

type classifierKey struct{}
type override struct{ model, effort, tier string }

// WithClassifier scopes the overrides to one routing call. A structured call
// by another subsystem (for example home planning) is not a classification.
func WithClassifier(ctx context.Context, model, effort, tier string) context.Context {
	return context.WithValue(ctx, classifierKey{}, override{model, effort, tier})
}

func validEffort(v string) bool {
	return slices.Contains([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}, v)
}

func ValidateGeneration(model, effort, tier string, classifier bool) error {
	if model != "" && !validModelID(model) {
		return errors.New("invalid model ID")
	}
	if effort != "" && !validEffort(effort) && !(classifier && effort == "default") {
		return errors.New("invalid reasoning_effort")
	}
	switch tier {
	case "", "default", "fast", "ultrafast":
		return nil
	default:
		return errors.New("invalid service_tier")
	}
}

// Measurement contains no provider text, conversation or account identifiers.
type Measurement struct {
	Classifier   bool      `json:"classifier"`
	Model        string    `json:"model"`
	Effort       string    `json:"effort"`
	Requested    string    `json:"requested"`
	Actual       string    `json:"actual"`
	ActualEffort string    `json:"actual_effort"`
	Retry        bool      `json:"retry"`
	Success      bool      `json:"success"`
	ElapsedMS    int64     `json:"elapsed_ms"`
	At           time.Time `json:"at"`
}

func (c *Client) generation(ctx context.Context) Measurement {
	model, effort, tier := c.Model, c.ReasoningEffort, c.ServiceTier
	if c.Generation != nil {
		model, effort, tier = c.Generation()
	} else if c.API == "chatgpt" && c.SubscriptionModel != nil {
		model = c.SubscriptionModel()
	}
	o, classifier := ctx.Value(classifierKey{}).(override)
	if o.model != "" {
		model = o.model
	}
	if o.effort != "" {
		effort = o.effort
	}
	if effort == "default" {
		effort = ""
	}
	if o.tier != "" {
		tier = o.tier
	}
	if tier == "" {
		tier = "default"
	}
	return Measurement{Classifier: classifier, Model: model, Effort: effort, Requested: tier}
}

var errServiceTier = errors.New("provider rejected service_tier")

func tierRejected(status int, data []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	var failure struct {
		Error struct {
			Param string `json:"param"`
			Code  string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &failure) != nil || failure.Error.Param != "service_tier" {
		return false
	}
	switch failure.Error.Code {
	case "", "unsupported_value", "unsupported_parameter", "invalid_value", "invalid_request_error":
		return true
	}
	return false
}

func (c *Client) generate(ctx context.Context, request map[string]any, m Measurement) (msg Message, err error) {
	start := time.Now()
	if c.Observe != nil {
		defer func() {
			m.ElapsedMS = time.Since(start).Milliseconds()
			m.At = time.Now().UTC()
			m.Success = err == nil
			c.Observe(m)
		}()
	}
	if m.Requested != "default" {
		tier := m.Requested
		// The subscription transport accepts the original Fast spelling.
		if tier == "fast" && c.API == "chatgpt" {
			tier = "priority"
		}
		request["service_tier"] = tier
	}
	data, err := c.post(ctx, "/responses", request)
	// Only repeat on a definite pre-generation rejection of this parameter.
	// Never replay a completed response, a timeout, a quota or an auth failure.
	if err != nil && m.Requested != "default" && ctx.Err() == nil {
		failure, ok := errors.AsType[*HTTPError](err)
		if errors.Is(err, errServiceTier) || (ok && tierRejected(failure.StatusCode, []byte(failure.Body))) {
			delete(request, "service_tier")
			m.Retry = true
			data, err = c.post(ctx, "/responses", request)
		}
	}
	if err != nil {
		return Message{}, err
	}
	if c.Observe != nil {
		var report struct {
			Tier      string `json:"service_tier"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if json.Unmarshal(data, &report) == nil {
			switch report.Tier {
			case "priority", "fast":
				m.Actual = "fast"
			case "ultrafast", "default", "flex", "scale":
				m.Actual = report.Tier
			}
			if validEffort(report.Reasoning.Effort) {
				m.ActualEffort = report.Reasoning.Effort
			}
		}
	}
	return parseResponse(data)
}
