// Command compilecheck compiles every ruleset found in a night file and prints the trees.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/rules"
)

func main() {
	f, _ := os.ReadFile(os.Args[1])
	if len(f) > 0 && f[0] == '[' {
		runCases(f)
		return
	}
	var night struct {
		Deliveries []struct {
			Event map[string]any `json:"event"`
		} `json:"deliveries"`
	}
	dec := json.NewDecoder(bytesReader(f))
	dec.UseNumber()
	if err := dec.Decode(&night); err != nil {
		panic(err)
	}
	for _, d := range night.Deliveries {
		var rs map[string]any
		if c, ok := d.Event["config"].(map[string]any); ok {
			rs, _ = c["rules"].(map[string]any)
		} else if r, ok := d.Event["rules"].(map[string]any); ok {
			rs = r
		}
		if rs == nil {
			continue
		}
		t0 := time.Now()
		out, err := rules.Compile(rs, time.Now().Add(7*time.Second))
		fmt.Printf("seq %v: %v in %v\n", d.Event["seq"], err, time.Since(t0))
		for _, r := range out.Rules {
			w, _ := json.Marshal(r.When)
			fmt.Printf("  %s %s %s freeze=%v stop=%v\n    %s\n    verify: %v\n", r.ID, r.Decision, r.Reason, r.Freeze, r.Stop, w, rules.Verify(r.Text, &r.When))
		}
	}
}
