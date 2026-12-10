package rules

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestSalvageRetries: the LLM fails (quota) twice, then answers; Salvage must keep going.
func TestSalvageRetries(t *testing.T) {
	old, oldPause := askFn, SalvagePause
	defer func() { askFn, SalvagePause = old, oldPause }()
	SalvagePause = 10 * time.Millisecond
	var calls int32
	askFn = func(ctx context.Context, rs *Ruleset, idx []int, fb map[string]string) (map[string]llmRule, error) {
		if atomic.AddInt32(&calls, 1) <= 4 {
			return nil, errors.New("gemini 429")
		}
		out := map[string]llmRule{}
		for _, i := range idx {
			out[rs.Rules[i].ID] = llmRule{ID: rs.Rules[i].ID, When: json.RawMessage(`{"fact":"event.amount","op":"gte","value":777}`)}
		}
		return out, nil
	}
	text := "SALVAGE: if the amount is 777 Taka or more, hold it for the analysts as card testing, and keep checking the rest."
	raw := map[string]any{"version": "v", "default": map[string]any{"decision": "APPROVE", "reason": "NONE"},
		"rules": []any{map[string]any{"id": "R-S", "priority": json.Number("1"), "enabled": true, "text": text}}}
	rs, err := Compile(raw, time.Now().Add(2*time.Second))
	if err == nil || !rs.Rules[0].Broken {
		t.Fatalf("expected broken rule, err=%v", err)
	}
	got := Salvage(BrokenRules(rs), 5*time.Second)
	r, ok := got["R-S"]
	if !ok || r.Decision != "HOLD" || r.Reason != "CARD_TESTING" {
		t.Fatalf("salvage: %+v ok=%v calls=%d", r, ok, calls)
	}
	Refill(rs)
	if rs.Rules[0].Broken {
		t.Fatal("refill did not fix the broken rule")
	}
}
