package rules

import (
	"encoding/json"
	"testing"
)

var night0 = []struct {
	text, when, dec, reason string
	freeze, stop            bool
}{
	{"If the customer's SIM was swapped 60 minutes ago or less, and it's a transfer to a payee they have never paid before, and on top of both of those either the amount is 50000 Taka or more or the account has already sent 1 or more outgoing payments (transfers, MFS cash-outs, card payments or bill payments) in the 10 minutes before this one, then decline it as an account takeover, freeze the account, and don't check any further rules.",
		`{"all":[{"fact":"f.mins_since_sim_swap","op":"lte","value":60},{"fact":"counterparty.is_new","op":"eq","value":true},{"any":[{"fact":"event.amount","op":"gte","value":50000},{"fact":"f.out_count_10m","op":"gte","value":1}]}]}`, "DECLINE", "ACCOUNT_TAKEOVER", true, true},
	{"Decline it as an account takeover and freeze the account when three things come together: the customer's latest SIM swap was 60 minutes ago or less, it's a transfer to a payee this customer has never paid before, and either the amount is at least 50000 Taka or this account already made at least 1 outgoing payment (a transfer, MFS cash-out, card payment or bill payment) in the 10 minutes before this one. Once that matches, don't check any further rules.",
		`{"all":[{"fact":"f.mins_since_sim_swap","op":"lte","value":60},{"fact":"counterparty.is_new","op":"eq","value":true},{"any":[{"fact":"event.amount","op":"gte","value":50000},{"fact":"f.out_count_10m","op":"gte","value":1}]}]}`, "DECLINE", "ACCOUNT_TAKEOVER", true, true},
	{"If the customer has failed to log in 2 or more times in the 45 minutes before this event, and their SIM was swapped 60 minutes ago or less, hold it for the analysts as an account takeover, and keep checking the rest.",
		`{"all":[{"fact":"f.failed_logins_45m","op":"gte","value":2},{"fact":"f.mins_since_sim_swap","op":"lte","value":60}]}`, "HOLD", "ACCOUNT_TAKEOVER", false, false},
}

func TestLexiconNight0(t *testing.T) {
	for i, c := range night0 {
		got, ok := Lexicon(c.text)
		if !ok {
			t.Fatalf("%d: lexicon failed", i)
		}
		w, _ := json.Marshal(got.When)
		if string(w) != c.when || got.Decision != c.dec || got.Reason != c.reason || got.Freeze != c.freeze || got.Stop != c.stop {
			t.Errorf("%d: got %s %s %s %v %v", i, w, got.Decision, got.Reason, got.Freeze, got.Stop)
		}
		if p := Verify(c.text, &got.When); len(p) > 0 {
			t.Errorf("%d verify: %v", i, p)
		}
	}
}

func TestOutcomeWords(t *testing.T) {
	for _, c := range night0 {
		o := Outcome1(c.text)
		if o.Decision != c.dec || o.Reason != c.reason || o.Freeze != c.freeze || o.Stop != c.stop || !o.StopKnown {
			t.Errorf("outcome %+v for %q", o, c.text)
		}
	}
}

func TestLeafSemantics(t *testing.T) {
	look := func(m map[string]any) Lookup {
		return func(f string) (any, bool) { v, ok := m[f]; return v, ok && v != nil }
	}
	cases := []struct {
		cond  string
		facts map[string]any
		want  bool
	}{
		{`{"fact":"x","op":"neq","value":"a"}`, map[string]any{}, false},
		{`{"not":{"fact":"x","op":"neq","value":"a"}}`, map[string]any{}, true},
		{`{"fact":"x","op":"not_in","value":["a"]}`, map[string]any{}, false},
		{`{"fact":"x","op":"eq","value":1}`, map[string]any{"x": true}, false},
		{`{"fact":"x","op":"gte","value":1}`, map[string]any{"x": true}, false},
		{`{"fact":"x","op":"in","value":[]}`, map[string]any{"x": "a"}, false},
		{`{"fact":"x","op":"not_in","value":[]}`, map[string]any{"x": "a"}, true},
		{`{"all":[]}`, map[string]any{}, true},
		{`{"any":[]}`, map[string]any{}, false},
		{`{"fact":"x","op":"contains_any","value":["BONUS"]}`, map[string]any{"x": "invest bonus"}, true},
		{`{"fact":"x","op":"contains_any","value":[""]}`, map[string]any{"x": ""}, true},
		{`{"fact":"x","op":"contains_any","value":[]}`, map[string]any{"x": "abc"}, false},
		{`{"fact":"x","op":"is_missing","value":null}`, map[string]any{"x": nil}, true},
		{`{"fact":"x","op":"eq","value":"7000"}`, map[string]any{"x": int64(7000)}, false},
		{`{"fact":"x","op":"gt","value":5000000000}`, map[string]any{"x": int64(6000000000)}, true},
		{`{"fact":"x","op":"in","value":[1,"a"]}`, map[string]any{"x": "a"}, true},
	}
	for _, c := range cases {
		var v any
		dec := json.NewDecoder(stringsReader(c.cond))
		dec.UseNumber()
		_ = dec.Decode(&v)
		cond, ok := ParseCond(v)
		if !ok {
			t.Fatalf("parse %s", c.cond)
		}
		if got := eval(&cond, look(c.facts)); got != c.want {
			t.Errorf("%s with %v: got %v", c.cond, c.facts, got)
		}
	}
}
