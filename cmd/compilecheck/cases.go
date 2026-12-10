package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/rules"
)

// runCases compiles [{id,text,expected}] one ruleset per case and diffs with expected.
func runCases(data []byte) {
	var cases []struct {
		ID       string         `json:"id"`
		Text     string         `json:"text"`
		Expected map[string]any `json:"expected"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		panic(err)
	}
	var arr []any
	for _, c := range cases {
		arr = append(arr, map[string]any{"id": c.ID, "priority": json.Number("1"), "enabled": true, "text": c.Text})
	}
	t0 := time.Now()
	rs, err := rules.Compile(map[string]any{"version": "x", "default": map[string]any{"decision": "APPROVE", "reason": "NONE"}, "rules": arr}, time.Now().Add(60*time.Second))
	fmt.Printf("compile err=%v in %v\n", err, time.Since(t0))
	byID := map[string]rules.Rule{}
	for _, r := range rs.Rules {
		byID[r.ID] = r
	}
	ok := 0
	for _, c := range cases {
		r := byID[c.ID]
		w, _ := json.Marshal(r.When)
		var got, want any
		_ = json.Unmarshal(w, &got)
		wj, _ := json.Marshal(c.Expected["when"])
		_ = json.Unmarshal(wj, &want)
		same := reflect.DeepEqual(got, want) && r.Decision == c.Expected["decision"] && r.Reason == c.Expected["reason"] &&
			r.Freeze == (c.Expected["freeze"] == true) && r.Stop == (c.Expected["stop"] == true)
		if same {
			ok++
			continue
		}
		fmt.Printf("\n%s DIFF\n text: %s\n got:  %s %s %s f=%v s=%v\n want: %s %v %v f=%v s=%v\n verify: %v\n", c.ID, c.Text, w, r.Decision, r.Reason, r.Freeze, r.Stop, wj,
			c.Expected["decision"], c.Expected["reason"], c.Expected["freeze"], c.Expected["stop"], rules.Verify(r.Text, &r.When))
	}
	fmt.Printf("\n%d/%d match\n", ok, len(cases))
}
