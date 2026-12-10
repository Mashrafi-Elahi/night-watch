// Package features computes built-in facts and f.* features from the night's history.
package features

import (
	"fmt"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/model"
)

type agg int

const (
	count agg = iota
	sum
	maxAmt
	distinct
	latest
	minsSince
)

// Spec drives the one generic feature function.
type Spec struct {
	Types   []string
	Key     string // path shared with the current event
	Window  int64  // minutes; 0 = whole night
	Filter  func(e *model.Event) bool
	Agg     agg
	Field   string // distinct / latest field
	Inc     bool   // current event also counts if it qualifies
	ZeroNil bool   // true: 0 when nothing counts; false: missing
}

var out4 = []string{model.Transfer, model.MFSCashout, model.CardTxn, model.BillPay}

func failed(e *model.Event) bool  { v, ok := e.Get("success"); return ok && v == false }
func success(e *model.Event) bool { v, ok := e.Get("success"); return ok && v == true }

// Table is every feature keyword of Rule Language section 2.
var Table = map[string]Spec{
	"f.agents_90m":     {Types: []string{model.MFSCashout}, Key: "account_id", Window: 90, Agg: distinct, Field: "agent_id", Inc: true, ZeroNil: true},
	"f.bills_20m":      {Types: []string{model.BillPay}, Key: "account_id", Window: 20, Agg: count, ZeroNil: true},
	"f.card_30m":       {Types: []string{model.CardTxn}, Key: "card_id", Window: 30, Agg: count, ZeroNil: true},
	"f.card_cnt_5m":    {Types: []string{model.CardTxn}, Key: "card_id", Window: 5, Agg: count, ZeroNil: true},
	"f.card_count_10m": {Types: []string{model.CardTxn}, Key: "card_id", Window: 10, Agg: count, ZeroNil: true},
	"f.card_max_120m":  {Types: []string{model.CardTxn}, Key: "card_id", Window: 120, Agg: maxAmt, Inc: true},
	"f.card_max_30m":   {Types: []string{model.CardTxn}, Key: "card_id", Window: 30, Agg: maxAmt},
	"f.card_txn_15m":   {Types: []string{model.CardTxn}, Key: "card_id", Window: 15, Agg: count, ZeroNil: true},
	"f.cash_count_60m": {Types: []string{model.MFSCashout}, Key: "customer.id", Window: 60, Agg: count, ZeroNil: true},
	"f.cash_max_45m":   {Types: []string{model.MFSCashout}, Key: "account_id", Window: 45, Agg: maxAmt},
	"f.cashouts_10m":   {Types: []string{model.MFSCashout}, Key: "account_id", Window: 10, Agg: count, ZeroNil: true},
	"f.cp_senders_30m": {Types: []string{model.Transfer}, Key: "counterparty.account_id", Window: 30, Agg: distinct, Field: "account_id", Inc: true, ZeroNil: true},
	"f.cust_amt_60m":   {Types: []string{model.Transfer, "LOGIN"}, Key: "customer.id", Window: 60, Agg: sum, ZeroNil: true},
	"f.dev_big_60m": {Types: []string{model.Transfer, model.MFSCashout}, Key: "device_id", Window: 60, Agg: count, ZeroNil: true, Filter: func(e *model.Event) bool {
		v, ok := e.Get("amount")
		i, isInt := v.(int64)
		return ok && isInt && i >= 10000
	}},
	"f.dev_fail_30m":             {Types: []string{"LOGIN"}, Key: "device_id", Window: 30, Agg: count, ZeroNil: true, Filter: failed},
	"f.dev_people_60m":           {Types: []string{"LOGIN", model.Transfer}, Key: "device_id", Window: 60, Agg: distinct, Field: "customer.id", ZeroNil: true},
	"f.devices_60m":              {Types: []string{"LOGIN"}, Key: "customer.id", Window: 60, Agg: distinct, Field: "device_id", ZeroNil: true},
	"f.failed_25m":               {Types: []string{"LOGIN"}, Key: "customer.id", Window: 25, Agg: count, ZeroNil: true, Filter: failed},
	"f.last_memo":                {Types: []string{model.Transfer}, Key: "account_id", Agg: latest, Field: "memo"},
	"f.last_out_memo":            {Types: []string{model.Transfer, model.MFSCashout}, Key: "account_id", Agg: latest, Field: "memo"},
	"f.last_reset_method":        {Types: []string{"PASSWORD_RESET"}, Key: "customer.id", Agg: latest, Field: "method"},
	"f.mins_since_device_change": {Types: []string{"DEVICE_CHANGE"}, Key: "customer.id", Agg: minsSince},
	"f.mins_since_fail":          {Types: []string{"LOGIN"}, Key: "customer.id", Agg: minsSince, Filter: failed},
	"f.mins_since_login":         {Types: []string{"LOGIN"}, Key: "customer.id", Agg: minsSince, Filter: success},
	"f.mins_since_out":           {Types: out4, Key: "account_id", Agg: minsSince},
	"f.mins_since_reset":         {Types: []string{"PASSWORD_RESET"}, Key: "customer.id", Agg: minsSince},
	"f.mins_since_sim_swap":      {Types: []string{"SIM_SWAP"}, Key: "customer.id", Agg: minsSince},
	"f.new_device":               {Types: []string{"DEVICE_CHANGE"}, Key: "customer.id", Agg: latest, Field: "new_device_id"},
	"f.out_cnt_60m":              {Types: out4, Key: "account_id", Window: 60, Agg: count, ZeroNil: true},
	"f.out_new_sum_90m":          {Types: []string{model.Transfer}, Key: "account_id", Window: 90, Agg: sum, ZeroNil: true, Filter: func(e *model.Event) bool { _, ok := e.Get("counterparty.first_seen"); return !ok }},
	"f.out_sum_30m_inc":          {Types: out4, Key: "account_id", Window: 30, Agg: sum, Inc: true, ZeroNil: true},
	"f.payers_60m":               {Types: []string{model.Transfer}, Key: "counterparty.account_id", Window: 60, Agg: distinct, Field: "account_id", ZeroNil: true},
	"f.senders_15m":              {Types: []string{model.Transfer}, Key: "counterparty.account_id", Window: 15, Agg: distinct, Field: "account_id", Inc: true, ZeroNil: true},
	"f.senders_to_cp_60m":        {Types: []string{model.Transfer}, Key: "counterparty.account_id", Window: 60, Agg: distinct, Field: "account_id", Inc: true, ZeroNil: true},
	"f.small_card_10m": {Types: []string{model.CardTxn}, Key: "card_id", Window: 10, Agg: count, ZeroNil: true, Filter: func(e *model.Event) bool {
		v, ok := e.Get("amount")
		i, isInt := v.(int64)
		return ok && isInt && i <= 100
	}},
	"f.tr_max_60m": {Types: []string{model.Transfer}, Key: "account_id", Window: 60, Agg: maxAmt},
}

func init() {
	for _, n := range []int64{20, 30, 45, 60} {
		Table[fmt.Sprintf("f.failed_logins_%dm", n)] = Spec{Types: []string{"LOGIN"}, Key: "customer.id", Window: n, Agg: count, ZeroNil: true, Filter: failed}
	}
	for _, n := range []int64{10, 15, 20, 25, 30} {
		Table[fmt.Sprintf("f.out_count_%dm", n)] = Spec{Types: out4, Key: "account_id", Window: n, Agg: count, ZeroNil: true}
	}
	for _, n := range []int64{15, 30, 60, 90} {
		Table[fmt.Sprintf("f.out_sum_%dm", n)] = Spec{Types: out4, Key: "account_id", Window: n, Agg: sum, ZeroNil: true}
	}
}

// Builtins are the built-in fact keywords.
var Builtins = map[string]bool{
	"account.balance": true, "txn.hour": true, "txn.geo_is_home": true, "txn.amount_pct_of_monthly_avg": true,
	"counterparty.is_new": true, "counterparty.first_seen_days": true, "counterparty.confirmed_fraud": true,
	"counterparty.mins_since_beneficiary_add": true,
}

// Known reports whether name is a built-in fact or feature keyword.
func Known(name string) bool {
	if Builtins[name] {
		return true
	}
	_, ok := Table[name]
	return ok
}

// Ctx is what a money-out event's facts are computed from.
type Ctx struct {
	Ev            *model.Event
	History       []*model.Event // processed events, seq order, excluding Ev
	BalanceBefore int64
	FraudPayees   map[string]bool
}

// Value returns the value of a built-in fact or feature; ok=false is missing.
func (c *Ctx) Value(name string) (any, bool) {
	if Builtins[name] {
		return c.builtin(name)
	}
	if s, ok := Table[name]; ok {
		return c.feature(s)
	}
	return nil, false
}

func typeIn(t string, ts []string) bool {
	for _, x := range ts {
		if x == t {
			return true
		}
	}
	return false
}

func (c *Ctx) feature(s Spec) (any, bool) {
	key, ok := c.Ev.Get(s.Key)
	if !ok {
		return nil, false
	}
	keyS := fmt.Sprintf("%T:%v", key, key)
	t := c.Ev.TS
	from := t.Add(-time.Duration(s.Window) * time.Minute)
	qualifies := func(e *model.Event) bool {
		if !typeIn(e.Type, s.Types) {
			return false
		}
		k, ok := e.Get(s.Key)
		if !ok || fmt.Sprintf("%T:%v", k, k) != keyS {
			return false
		}
		if s.Window > 0 && (e.TS.Before(from) || e.TS.After(t)) {
			return false
		}
		return s.Filter == nil || s.Filter(e)
	}

	switch s.Agg {
	case latest, minsSince:
		for i := len(c.History) - 1; i >= 0; i-- {
			e := c.History[i]
			if !qualifies(e) {
				continue
			}
			if s.Agg == minsSince {
				return int64(t.Sub(e.TS) / time.Minute), true
			}
			return e.Get(s.Field)
		}
		return nil, false
	}

	evs := make([]*model.Event, 0, 8)
	for _, e := range c.History {
		if qualifies(e) {
			evs = append(evs, e)
		}
	}
	if s.Inc && qualifies(c.Ev) {
		evs = append(evs, c.Ev)
	}
	switch s.Agg {
	case count:
		return int64(len(evs)), true
	case sum:
		var total int64
		for _, e := range evs {
			if v, ok := e.Get("amount"); ok {
				if i, ok := v.(int64); ok {
					total += i
				}
			}
		}
		return total, true
	case maxAmt:
		var best int64
		found := false
		for _, e := range evs {
			if v, ok := e.Get("amount"); ok {
				if i, ok := v.(int64); ok && (!found || i > best) {
					best, found = i, true
				}
			}
		}
		if !found {
			if s.ZeroNil {
				return int64(0), true
			}
			return nil, false
		}
		return best, true
	case distinct:
		seen := map[string]bool{}
		for _, e := range evs {
			if v, ok := e.Get(s.Field); ok {
				seen[fmt.Sprintf("%T:%v", v, v)] = true
			}
		}
		return int64(len(seen)), true
	}
	return nil, false
}

func (c *Ctx) builtin(name string) (any, bool) {
	e := c.Ev
	isTransfer := e.Type == model.Transfer
	switch name {
	case "account.balance":
		return c.BalanceBefore, true
	case "txn.hour":
		return int64(e.TS.In(model.Dhaka).Hour()), true
	case "txn.geo_is_home":
		geo, ok1 := e.Get("geo")
		home, ok2 := e.Get("customer.home_geo")
		if !ok1 || !ok2 {
			return nil, false
		}
		return geo == home, true
	case "txn.amount_pct_of_monthly_avg":
		avg := e.Int("customer.avg_monthly_out")
		if avg < 1 {
			avg = 1
		}
		return e.Int("amount") * 100 / avg, true
	case "counterparty.is_new":
		if !isTransfer {
			return nil, false
		}
		_, has := e.Get("counterparty.first_seen")
		return !has, true
	case "counterparty.first_seen_days":
		if !isTransfer {
			return nil, false
		}
		fs := e.Str("counterparty.first_seen")
		if fs == "" {
			return nil, false
		}
		d, err := time.ParseInLocation("2006-01-02", fs, model.Dhaka)
		if err != nil {
			return nil, false
		}
		lt := e.TS.In(model.Dhaka)
		today := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, model.Dhaka)
		return int64(today.Sub(d).Hours() / 24), true
	case "counterparty.confirmed_fraud":
		if !isTransfer {
			return nil, false
		}
		return c.FraudPayees[e.Str("counterparty.account_id")], true
	case "counterparty.mins_since_beneficiary_add":
		if !isTransfer {
			return nil, false
		}
		cp := e.Str("counterparty.account_id")
		cust := e.Str("customer.id")
		for i := len(c.History) - 1; i >= 0; i-- {
			h := c.History[i]
			if h.Type == "BENEFICIARY_ADD" && h.Str("customer.id") == cust && h.Str("beneficiary.account_id") == cp {
				return int64(e.TS.Sub(h.TS) / time.Minute), true
			}
		}
		return nil, false
	}
	return nil, false
}
