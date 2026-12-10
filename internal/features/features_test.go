package features

import (
	"testing"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/model"
)

var t0 = time.Date(2026, 12, 10, 22, 0, 0, 0, model.Dhaka)

func ev(seq int64, typ string, min float64, fields map[string]any) *model.Event {
	raw := map[string]any{"type": typ, "customer": map[string]any{"id": "C-1", "home_geo": "Dhaka", "avg_monthly_out": int64(1000)}}
	for k, v := range fields {
		raw[k] = v
	}
	return &model.Event{Raw: raw, Seq: seq, Type: typ, TS: t0.Add(time.Duration(min * float64(time.Minute)))}
}

func tr(seq int64, min float64, amt int64, payee, acct string, extra map[string]any) *model.Event {
	f := map[string]any{"account_id": acct, "amount": amt, "device_id": "D-1", "geo": "Dhaka",
		"counterparty": map[string]any{"account_id": payee, "first_seen": nil}}
	for k, v := range extra {
		f[k] = v
	}
	return ev(seq, model.Transfer, min, f)
}

func TestFeatures(t *testing.T) {
	hist := []*model.Event{
		ev(2, "LOGIN", 0, map[string]any{"device_id": "D-1", "success": false}),
		ev(3, "SIM_SWAP", 5, nil),
		ev(4, "LOGIN", 10, map[string]any{"device_id": "D-2", "success": false}),
		tr(5, 20, 12000, "X-1", "A-1", map[string]any{"memo": "first"}),
		tr(6, 25, 3000, "X-1", "A-2", nil),
		ev(7, model.MFSCashout, 28, map[string]any{"account_id": "A-1", "amount": int64(500), "agent_id": "G-1"}),
		ev(8, "BENEFICIARY_ADD", 29, map[string]any{"beneficiary": map[string]any{"account_id": "X-1"}}),
	}
	cur := tr(9, 30.5, 2000, "X-1", "A-1", nil)
	c := &Ctx{Ev: cur, History: hist, BalanceBefore: 777, FraudPayees: map[string]bool{"X-1": true}}
	want := map[string]any{
		"f.failed_logins_30m":                     int64(2),  // 22:00 is inside [22:00:30, 22:30:30]? no -> see below
		"f.failed_logins_20m":                     int64(0),  // 22:10 is before 22:10:30
		"f.mins_since_sim_swap":                   int64(25), // 25.5 floored
		"f.out_count_10m":                         int64(2),  // 22:20:30 window: transfer at 22:20 is outside; 22:25 is other account; cashout 22:28
		"f.out_sum_15m":                           int64(12500),
		"f.out_sum_30m_inc":                       int64(14500),
		"f.cp_senders_30m":                        int64(2), // A-1 and A-2, current counts
		"f.payers_60m":                            int64(2),
		"f.last_memo":                             "first",
		"f.last_out_memo":                         nil, // latest is the cash-out with no memo
		"f.tr_max_60m":                            int64(12000),
		"f.cash_max_45m":                          int64(500),
		"f.dev_big_60m":                           int64(1),
		"f.dev_people_60m":                        int64(1),
		"f.devices_60m":                           int64(2),
		"f.card_30m":                              nil, // transfer has no card_id
		"f.agents_90m":                            int64(1),
		"f.mins_since_out":                        int64(2),
		"f.mins_since_login":                      nil,
		"f.mins_since_fail":                       int64(20),
		"account.balance":                         int64(777),
		"txn.hour":                                int64(22),
		"txn.geo_is_home":                         true,
		"txn.amount_pct_of_monthly_avg":           int64(200),
		"counterparty.is_new":                     true,
		"counterparty.first_seen_days":            nil,
		"counterparty.confirmed_fraud":            true,
		"counterparty.mins_since_beneficiary_add": int64(1),
	}
	// failed_logins_30m: window [22:00:30, 22:30:30] excludes the 22:00:00 login.
	want["f.failed_logins_30m"] = int64(1)
	// out_count_10m: window [22:20:30, 22:30:30]: cash-out 22:28 only (A-1).
	want["f.out_count_10m"] = int64(1)
	// out_sum_15m: [22:15:30, 22:30:30]: transfer 12000 (22:20) + cash-out 500.
	for k, w := range want {
		got, ok := c.Value(k)
		if !ok {
			got = nil
		}
		if got != w {
			t.Errorf("%s: got %v (%T) want %v", k, got, got, w)
		}
	}
}

func TestBoundaryAndCalendar(t *testing.T) {
	hist := []*model.Event{ev(2, "LOGIN", 0, map[string]any{"device_id": "D-1", "success": false})}
	cur := tr(3, 45, 10, "X-9", "A-1", map[string]any{"counterparty": map[string]any{"account_id": "X-9", "first_seen": "2026-12-09"}})
	cur.TS = t0.Add(45 * time.Minute) // exactly 45 minutes later: both ends included
	c := &Ctx{Ev: cur, History: hist, FraudPayees: map[string]bool{}}
	if v, _ := c.Value("f.failed_logins_45m"); v != int64(1) {
		t.Errorf("inclusive window: %v", v)
	}
	if v, _ := c.Value("counterparty.first_seen_days"); v != int64(1) {
		t.Errorf("first_seen_days: %v", v)
	}
	if v, _ := c.Value("counterparty.is_new"); v != false {
		t.Errorf("is_new: %v", v)
	}
	if v, _ := c.Value("counterparty.confirmed_fraud"); v != false {
		t.Errorf("confirmed_fraud: %v", v)
	}
	// card max includes current on card_max_120m
	card := ev(4, model.CardTxn, 50, map[string]any{"account_id": "A-1", "amount": int64(900), "card_id": "K-1"})
	c2 := &Ctx{Ev: card, History: nil}
	if v, _ := c2.Value("f.card_max_120m"); v != int64(900) {
		t.Errorf("card_max_120m inc: %v", v)
	}
	if _, ok := c2.Value("f.card_max_30m"); ok {
		t.Errorf("card_max_30m should be missing")
	}
	if _, ok := c2.Value("txn.geo_is_home"); ok {
		t.Errorf("geo_is_home on card should be missing")
	}
	if _, ok := c2.Value("counterparty.is_new"); ok {
		t.Errorf("is_new on card should be missing")
	}
}
