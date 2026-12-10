// Package replay plays a night file against a base URL and diffs every answer.
package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"sync"
	"time"
)

type delivery struct {
	Event  map[string]any `json:"event"`
	Wave   string         `json:"wave"`
	Block  *int           `json:"block"`
	Status int            `json:"status"`
	Body   map[string]any `json:"body"`
}

type night struct {
	Night string `json:"night"`
	Waves []struct {
		Kind  string `json:"kind"`
		Order []int  `json:"order"`
	} `json:"waves"`
	Deliveries []delivery `json:"deliveries"`
}

// Report is the outcome of one replay.
type Report struct {
	Total, Passed int
	Diffs         []string
}

// Run replays file against base. sessionSuffix makes session ids unique per run.
func Run(base, file, sessionSuffix string) (*Report, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var n night
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, err
	}
	for _, d := range n.Deliveries {
		if sid, ok := d.Event["session_id"].(string); ok {
			d.Event["session_id"] = sid + sessionSuffix
		}
	}
	rep := &Report{}
	var mu sync.Mutex
	check := func(d delivery, status int, body []byte) {
		mu.Lock()
		defer mu.Unlock()
		rep.Total++
		var got map[string]any
		_ = json.Unmarshal(body, &got)
		if diff := compare(d, status, got); diff != "" {
			rep.Diffs = append(rep.Diffs, fmt.Sprintf("seq %v: %s (got %d %s)", d.Event["seq"], diff, status, body))
		} else {
			rep.Passed++
		}
	}
	i := 0
	for i < len(n.Deliveries) {
		d := n.Deliveries[i]
		if d.Wave != "ooo" || d.Block == nil {
			st, body, err := post(base, d.Event)
			if err != nil {
				return nil, err
			}
			check(d, st, body)
			i++
			continue
		}
		// collect the block
		blk := *d.Block
		var group []delivery
		for i < len(n.Deliveries) && n.Deliveries[i].Wave == "ooo" && n.Deliveries[i].Block != nil && *n.Deliveries[i].Block == blk {
			group = append(group, n.Deliveries[i])
			i++
		}
		order := group
		if blk < len(n.Waves) {
			bySeq := map[int]delivery{}
			for _, g := range group {
				bySeq[int(g.Event["seq"].(float64))] = g
			}
			order = nil
			for _, s := range n.Waves[blk].Order {
				if g, ok := bySeq[s]; ok {
					order = append(order, g)
				}
			}
		}
		var wg sync.WaitGroup
		for k, g := range order {
			wg.Add(1)
			go func(g delivery) {
				defer wg.Done()
				st, body, err := post(base, g.Event)
				if err != nil {
					st, body = 0, []byte(err.Error())
				}
				check(g, st, body)
			}(g)
			if k < len(order)-1 {
				time.Sleep(50 * time.Millisecond)
			}
		}
		wg.Wait()
	}
	return rep, nil
}

var client = &http.Client{Timeout: 10 * time.Second}

func post(base string, ev map[string]any) (int, []byte, error) {
	b, _ := json.Marshal(ev)
	resp, err := client.Post(base+"/decide", "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body, nil
}

func compare(d delivery, status int, got map[string]any) string {
	if status != d.Status {
		return fmt.Sprintf("status want %d", d.Status)
	}
	for k, want := range d.Body {
		if k == "explanation" {
			continue
		}
		if k == "facts" {
			wf, _ := want.(map[string]any)
			gf, _ := got["facts"].(map[string]any)
			for fk, fv := range wf {
				if !reflect.DeepEqual(fv, gf[fk]) {
					return fmt.Sprintf("facts.%s want %v", fk, fv)
				}
			}
			continue
		}
		if !reflect.DeepEqual(want, got[k]) {
			return fmt.Sprintf("%s want %v", k, want)
		}
	}
	return ""
}
