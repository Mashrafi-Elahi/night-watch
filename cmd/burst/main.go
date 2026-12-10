// Command burst fires 30 parallel cash-outs of 10000 at one account holding
// 100000 and checks that exactly 10 are approved and the balance ends at 0.
//
//	go run ./cmd/burst https://<host>
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

var client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 40, MaxConnsPerHost: 40}}

func post(base string, ev map[string]any) (int, map[string]any) {
	b, _ := json.Marshal(ev)
	resp, err := client.Post(base+"/decide", "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, map[string]any{"error": err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return resp.StatusCode, m
}

func main() {
	base := os.Args[1]
	// Warm 30 connections so the burst measures the server, not TLS handshakes.
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := client.Get(base + "/health")
			if err == nil {
				io.Copy(io.Discard, r.Body)
				r.Body.Close()
			}
		}()
	}
	wg.Wait()

	sid := fmt.Sprintf("BURST-%d", time.Now().UnixNano())
	ts := func(m int) string { return fmt.Sprintf("2026-12-10T22:%02d:00+06:00", m) }
	cust := map[string]any{"id": "C-1", "segment": "SALARIED", "age_band": "26-35", "account_age_days": 100,
		"last_active_days": 1, "avg_monthly_out": 30000, "home_geo": "Dhaka"}
	st, b := post(base, map[string]any{"session_id": sid, "seq": 1, "type": "SESSION_START", "ts": ts(0), "received_at": ts(0),
		"config": map[string]any{"night_start": ts(0), "night_end": "2026-12-11T04:00:00+06:00", "hold_capacity_per_hour": 5,
			"gap_timeout_ms": 1500, "accounts": []any{map[string]any{"account_id": "A-1", "customer_id": "C-1", "balance": 100000}},
			"rules": map[string]any{"version": "x", "default": map[string]any{"decision": "APPROVE", "reason": "NONE"}, "rules": []any{}}}})
	fmt.Println("SESSION_START:", st, b["decision"])

	counts := map[string]int{}
	minBal := 1 << 62
	var mu sync.Mutex
	t0 := time.Now()
	for seq := 31; seq >= 2; seq-- { // reverse order on purpose
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			st, b := post(base, map[string]any{"session_id": sid, "seq": seq, "type": "MFS_CASHOUT", "ts": ts(seq), "received_at": ts(seq),
				"customer": cust, "account_id": "A-1", "amount": 10000, "agent_id": "G-1", "geo": "Dhaka"})
			mu.Lock()
			defer mu.Unlock()
			key := fmt.Sprintf("%d %v %v", st, b["decision"], b["reason_codes"])
			if st != 200 {
				key = fmt.Sprintf("%d %v", st, b["error"])
			}
			counts[key]++
			if v, ok := b["balance_after"].(float64); ok && int(v) < minBal {
				minBal = int(v)
			}
		}(seq)
	}
	wg.Wait()
	fmt.Printf("30 parallel cash-outs in %v\n", time.Since(t0).Round(time.Millisecond))
	for k, v := range counts {
		fmt.Printf("  %2d x %s\n", v, k)
	}
	fmt.Println("lowest balance_after:", minBal)
	if counts["200 APPROVE [NONE]"] != 10 || minBal != 0 {
		os.Exit(1)
	}
}
