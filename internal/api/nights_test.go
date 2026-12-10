package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/rules"
)

const (
	ruleFraudPayee = "TEST: if the payee is confirmed fraud, decline it as mule activity, freeze the account, and don't check any further rules."
	ruleHoldBig    = "TEST: if the amount is 1000 Taka or more, hold it for the analysts as an account takeover, and keep checking the rest."
)

func init() {
	must(rules.Seed(ruleFraudPayee, `{"fact":"counterparty.confirmed_fraud","op":"eq","value":true}`, "DECLINE", "MULE_ACTIVITY", true, true))
	must(rules.Seed(ruleHoldBig, `{"fact":"event.amount","op":"gte","value":1000}`, "HOLD", "ACCOUNT_TAKEOVER", false, false))
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

type night struct {
	t   *testing.T
	url string
	sid string
}

var cust = map[string]any{"id": "C-1", "segment": "SALARIED", "age_band": "26-35", "account_age_days": 100,
	"last_active_days": 1, "avg_monthly_out": 30000, "home_geo": "Dhaka"}

func ts(min int) string {
	return time.Date(2026, 12, 10, 22, 0, 0, 0, time.FixedZone("", 6*3600)).Add(time.Duration(min) * time.Minute).Format("2006-01-02T15:04:05-07:00")
}

func newNight(t *testing.T, srv *httptest.Server, balance int64, capacity int, ruleTexts ...string) *night {
	n := &night{t: t, url: srv.URL, sid: fmt.Sprintf("S-%d", time.Now().UnixNano())}
	var rs []any
	for i, tx := range ruleTexts {
		rs = append(rs, map[string]any{"id": fmt.Sprintf("R-%d", i+1), "priority": (i + 1) * 10, "enabled": true, "text": tx})
	}
	if rs == nil {
		rs = []any{}
	}
	st, b := n.send(map[string]any{"seq": 1, "type": "SESSION_START", "ts": ts(0), "config": map[string]any{
		"night_start": ts(0), "night_end": ts(300), "hold_capacity_per_hour": capacity, "gap_timeout_ms": 1500,
		"accounts": []any{map[string]any{"account_id": "A-1", "customer_id": "C-1", "balance": balance},
			map[string]any{"account_id": "A-2", "customer_id": "C-2", "balance": 0}},
		"rules": map[string]any{"version": "T", "default": map[string]any{"decision": "APPROVE", "reason": "NONE"}, "rules": rs},
	}})
	if st != 200 || b["decision"] != "ACK" {
		t.Fatalf("start: %d %v", st, b)
	}
	return n
}

func (n *night) send(ev map[string]any) (int, map[string]any) {
	if _, ok := ev["session_id"]; !ok {
		ev["session_id"] = n.sid
	}
	if _, ok := ev["received_at"]; !ok {
		ev["received_at"] = ev["ts"]
	}
	b, _ := json.Marshal(ev)
	return n.raw(b)
}

func (n *night) raw(b []byte) (int, map[string]any) {
	resp, err := http.Post(n.url+"/decide", "application/json", bytes.NewReader(b))
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return resp.StatusCode, m
}

func transfer(seq, min int, amount any, payee string) map[string]any {
	return map[string]any{"seq": seq, "type": "TRANSFER", "ts": ts(min), "customer": cust, "account_id": "A-1",
		"amount": amount, "rail": "NPSB", "device_id": "D-1", "geo": "Dhaka",
		"counterparty": map[string]any{"account_id": payee, "bank": "X", "name": "Y", "first_seen": nil}}
}

func TestValidation(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	n := newNight(t, srv, 100000, 5)
	cases := []struct {
		name string
		ev   map[string]any
		raw  string
		want string
	}{
		{"malformed", nil, `{"seq":`, "MALFORMED_JSON"},
		{"array", nil, `[1,2]`, "MALFORMED_JSON"},
		{"trailing", nil, `{"a":1} x`, "MALFORMED_JSON"},
		{"null amount", transfer(2, 1, nil, "X-1"), "", "MISSING_FIELD"},
		{"neg amount", transfer(2, 1, -5, "X-1"), "", "INVALID_FIELD"},
		{"string amount", transfer(2, 1, "5", "X-1"), "", "INVALID_FIELD"},
		{"float amount", transfer(2, 1, 1.5, "X-1"), "", "INVALID_FIELD"},
		{"bool amount", transfer(2, 1, true, "X-1"), "", "INVALID_FIELD"},
		{"unknown type", map[string]any{"seq": 2, "type": "NOPE", "ts": ts(1)}, "", "UNKNOWN_TYPE"},
		{"bad ts", map[string]any{"seq": 2, "type": "SIM_SWAP", "ts": "2026-12-10 22:00", "customer": cust}, "", "INVALID_FIELD"},
		{"no ts", map[string]any{"seq": 2, "type": "SIM_SWAP", "customer": cust}, "", "MISSING_FIELD"},
		{"unknown session", map[string]any{"session_id": "nope", "seq": 2, "type": "SIM_SWAP", "ts": ts(1), "customer": cust}, "", "UNKNOWN_SESSION"},
	}
	for _, c := range cases {
		var st int
		var b map[string]any
		if c.ev != nil {
			st, b = n.send(c.ev)
		} else {
			st, b = n.raw([]byte(c.raw))
		}
		if st != 400 || b["error"] != c.want {
			t.Errorf("%s: got %d %v want %s", c.name, st, b, c.want)
		}
	}
	bad := transfer(2, 1, 10, "X-1")
	bad["account_id"] = "A-9"
	if st, b := n.send(bad); st != 400 || b["error"] != "UNKNOWN_ACCOUNT" {
		t.Errorf("unknown account: %d %v", st, b)
	}
	in := transfer(2, 1, 10, "A-404")
	in["rail"] = "INTERNAL"
	if st, b := n.send(in); st != 400 || b["error"] != "UNKNOWN_ACCOUNT" {
		t.Errorf("internal unknown: %d %v", st, b)
	}
	// 400s did not take seq 2's turn.
	if st, b := n.send(transfer(2, 1, 10, "X-1")); st != 200 || b["decision"] != "APPROVE" || b["balance_after"] != 99990.0 {
		t.Errorf("valid seq 2: %d %v", st, b)
	}
}

func TestDuplicatesGapStale(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	n := newNight(t, srv, 100000, 5)
	ev := transfer(2, 1, 100, "X-1")
	_, first := n.send(ev)
	dup := transfer(2, 1, 100, "X-1")
	dup["received_at"] = ts(3)
	if st, b := n.send(dup); st != 200 || fmt.Sprint(b) != fmt.Sprint(first) {
		t.Errorf("dup: %d %v vs %v", st, b, first)
	}
	if st, b := n.send(transfer(2, 1, 200, "X-1")); st != 409 || b["error"] != "PAYLOAD_MISMATCH" {
		t.Errorf("mismatch: %d %v", st, b)
	}
	// seq 3 lost: seq 4 waits for the gap timer, then runs.
	t0 := time.Now()
	st, b := n.send(transfer(4, 5, 100, "X-1"))
	if el := time.Since(t0); st != 200 || el < 1400*time.Millisecond || el > 3*time.Second {
		t.Errorf("gap: %d %v after %v", st, b, el)
	}
	if b["balance_after"] != 99800.0 {
		t.Errorf("gap balance %v", b["balance_after"])
	}
	if st, b := n.send(transfer(3, 3, 100, "X-1")); st != 409 || b["error"] != "STALE_SEQ" {
		t.Errorf("stale: %d %v", st, b)
	}
}

func TestBurst(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	n := newNight(t, srv, 100000, 5)
	var wg sync.WaitGroup
	var mu sync.Mutex
	approves, declines := 0, 0
	for i := 30; i >= 1; i-- {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			st, b := n.send(transfer(seq+1, 1, 10000, "X-1"))
			mu.Lock()
			defer mu.Unlock()
			if st != 200 {
				t.Errorf("seq %d: %d %v", seq+1, st, b)
			}
			switch b["decision"] {
			case "APPROVE":
				approves++
			case "DECLINE":
				declines++
			}
		}(i)
	}
	wg.Wait()
	if approves != 10 || declines != 20 {
		t.Errorf("approves %d declines %d", approves, declines)
	}
}

func TestConsequences(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	n := newNight(t, srv, 100000, 1, ruleFraudPayee, ruleHoldBig)
	_, b := n.send(transfer(2, 1, 5000, "X-BAD"))
	if b["decision"] != "HOLD" || b["balance_after"] != 95000.0 || fmt.Sprint(b["matched_rules"]) != "[R-2]" {
		t.Fatalf("hold: %v", b)
	}
	_, b = n.send(transfer(3, 2, 5000, "X-OK"))
	if b["decision"] != "APPROVE" || fmt.Sprint(b["reason_codes"]) != "[HOLD_CAPACITY_EXCEEDED]" || fmt.Sprint(b["matched_rules"]) != "[R-2]" || b["balance_after"] != 90000.0 {
		t.Fatalf("capacity: %v", b)
	}
	_, b = n.send(map[string]any{"seq": 4, "type": "ANALYST_VERDICT", "ts": ts(3), "ref_seq": 2, "verdict": "FRAUD"})
	if b["decision"] != "ACK" {
		t.Fatalf("verdict: %v", b)
	}
	// repeat verdict changes nothing
	n.send(map[string]any{"seq": 5, "type": "ANALYST_VERDICT", "ts": ts(4), "ref_seq": 2, "verdict": "FRAUD"})
	_, b = n.send(transfer(6, 5, 10, "X-BAD"))
	f, _ := b["facts"].(map[string]any)
	if b["decision"] != "DECLINE" || f["counterparty.confirmed_fraud"] != true || b["balance_after"] != 95000.0 {
		t.Fatalf("fraud payee: %v", b)
	}
	if a := fmt.Sprint(b["actions"]); a != "[map[account_id:A-1 type:FREEZE]]" {
		t.Fatalf("freeze action: %v", a)
	}
	_, b = n.send(transfer(7, 6, 10, "X-OK"))
	if b["decision"] != "DECLINE" || fmt.Sprint(b["reason_codes"]) != "[ACCOUNT_FROZEN]" {
		t.Fatalf("frozen: %v", b)
	}
	_, b = n.send(map[string]any{"seq": 8, "type": "SALARY_CREDIT", "ts": ts(7), "customer": cust, "account_id": "A-1", "amount": 1000, "source": "ACME"})
	if b["decision"] != "APPROVE" || b["balance_after"] != 96000.0 {
		t.Fatalf("credit into frozen: %v", b)
	}
}

func TestInternalHoldLegit(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	n := newNight(t, srv, 100000, 5, ruleHoldBig)
	ev := transfer(2, 1, 5000, "A-2")
	ev["rail"] = "INTERNAL"
	_, b := n.send(ev)
	if b["decision"] != "HOLD" {
		t.Fatalf("hold: %v", b)
	}
	n.send(map[string]any{"seq": 3, "type": "ANALYST_VERDICT", "ts": ts(2), "ref_seq": 2, "verdict": "LEGIT"})
	// A-2 got the money: a 5000 transfer out of A-2 is now affordable (held again).
	ev2 := transfer(4, 3, 5000, "X-1")
	ev2["account_id"] = "A-2"
	ev2["customer"] = map[string]any{"id": "C-2", "segment": "SALARIED", "age_band": "26-35", "account_age_days": 100, "last_active_days": 1, "avg_monthly_out": 0, "home_geo": "Dhaka"}
	_, b = n.send(ev2)
	if b["decision"] != "HOLD" || b["balance_after"] != 0.0 {
		t.Fatalf("receiver credited on LEGIT: %v", b)
	}
}
