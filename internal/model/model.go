// Package model holds the event and response types shared by every package.
package model

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Dhaka is the fixed Bangladesh time zone (UTC+06:00).
var Dhaka = time.FixedZone("Asia/Dhaka", 6*3600)

// Event is one validated request. Raw keeps every field (numbers as json.Number).
type Event struct {
	Raw       map[string]any
	Canon     string // canonical JSON of the payload without received_at
	SessionID string
	Seq       int64
	Type      string
	TS        time.Time
}

const (
	SessionStart   = "SESSION_START"
	SessionEnd     = "SESSION_END"
	RulesUpdate    = "RULES_UPDATE"
	AnalystVerdict = "ANALYST_VERDICT"
	Transfer       = "TRANSFER"
	MFSCashout     = "MFS_CASHOUT"
	CardTxn        = "CARD_TXN"
	BillPay        = "BILL_PAY"
	SalaryCredit   = "SALARY_CREDIT"
	RemittanceIn   = "REMITTANCE_IN"
)

// IsMoneyOut reports whether t takes money out of the customer's account.
func IsMoneyOut(t string) bool {
	return t == Transfer || t == MFSCashout || t == CardTxn || t == BillPay
}

// IsMoneyIn reports whether t brings money in.
func IsMoneyIn(t string) bool { return t == SalaryCredit || t == RemittanceIn }

// Get looks up a dotted path. Missing or null values report ok=false.
// json.Number values come back as int64 when integral, else float64.
func (e *Event) Get(path string) (any, bool) {
	return Lookup(e.Raw, path)
}

// Lookup walks a dotted path in a decoded JSON object.
func Lookup(m map[string]any, path string) (any, bool) {
	var cur any = m
	for _, p := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = obj[p]
		if !ok || cur == nil {
			return nil, false
		}
	}
	return Normalize(cur), true
}

// Normalize turns json.Number into int64 (or float64 when not integral).
func Normalize(v any) any {
	if n, ok := v.(json.Number); ok {
		if i, err := strconv.ParseInt(string(n), 10, 64); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return f
		}
	}
	return v
}

// Str returns a string field or "".
func (e *Event) Str(path string) string {
	v, _ := e.Get(path)
	s, _ := v.(string)
	return s
}

// Int returns an integer field or 0.
func (e *Event) Int(path string) int64 {
	v, _ := e.Get(path)
	i, _ := v.(int64)
	return i
}

// Action is a consequence attached to a response.
type Action struct {
	Type      string `json:"type"`
	AccountID string `json:"account_id"`
}

// Body is the JSON body of a 200 response.
type Body struct {
	Decision     string         `json:"decision"`
	ReasonCodes  []string       `json:"reason_codes"`
	MatchedRules []string       `json:"matched_rules"`
	Actions      []Action       `json:"actions"`
	BalanceAfter *int64         `json:"balance_after,omitempty"`
	Facts        map[string]any `json:"facts,omitempty"`
	Explanation  string         `json:"explanation,omitempty"`
}

// Result is a finished HTTP answer: status and exact body bytes.
type Result struct {
	Status int
	Body   []byte
}

// Ack is the plain answer to every non-money event.
func Ack() Result {
	return OK(Body{Decision: "ACK", ReasonCodes: []string{"NONE"}, MatchedRules: []string{}, Actions: []Action{}})
}

// OK encodes a 200 body. Nil slices are replaced with empty ones.
func OK(b Body) Result {
	if b.ReasonCodes == nil {
		b.ReasonCodes = []string{}
	}
	if b.MatchedRules == nil {
		b.MatchedRules = []string{}
	}
	if b.Actions == nil {
		b.Actions = []Action{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(b)
	return Result{Status: 200, Body: bytes.TrimSpace(buf.Bytes())}
}

// Err builds an error answer.
func Err(status int, code string) Result {
	return Result{Status: status, Body: []byte(`{"error":"` + code + `"}`)}
}
