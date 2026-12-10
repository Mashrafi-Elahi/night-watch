// Package validate decodes a /decide body and checks the envelope and the
// fields of its type. Session and account checks happen later, in the engine.
package validate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/model"
)

// Error codes (all HTTP 400).
const (
	Malformed   = "MALFORMED_JSON"
	Missing     = "MISSING_FIELD"
	Invalid     = "INVALID_FIELD"
	UnknownType = "UNKNOWN_TYPE"
)

type kind int

const (
	kStr kind = iota
	kInt
	kPosInt
	kNonNegInt
	kBool
	kTS
	kObj
	kArr
)

type field struct {
	name string
	k    kind
	enum []string
}

var (
	segments  = []string{"STUDENT", "SALARIED", "BUSINESS", "ELDERLY", "EXPAT_FAMILY", "GENERAL"}
	ageBands  = []string{"18-25", "26-35", "36-45", "46-59", "60+"}
	rails     = []string{"NPSB", "BEFTN", "RTGS", "INTERNAL"}
	entry     = []string{"ONLINE", "POS"}
	verdicts  = []string{"FRAUD", "LEGIT"}
	decisions = []string{"APPROVE", "HOLD", "DECLINE"}
)

var customerFields = []field{
	{"id", kStr, nil}, {"segment", kStr, segments}, {"age_band", kStr, ageBands},
	{"account_age_days", kNonNegInt, nil}, {"last_active_days", kNonNegInt, nil},
	{"avg_monthly_out", kNonNegInt, nil}, {"home_geo", kStr, nil},
}

var typeFields = map[string][]field{
	model.AnalystVerdict: {{"ref_seq", kInt, nil}, {"verdict", kStr, verdicts}},
	"BENEFICIARY_ADD":    {{"customer", kObj, nil}, {"beneficiary", kObj, nil}},
	model.BillPay:        {{"customer", kObj, nil}, {"account_id", kStr, nil}, {"amount", kPosInt, nil}, {"biller_category", kStr, nil}},
	model.CardTxn: {{"customer", kObj, nil}, {"account_id", kStr, nil}, {"amount", kPosInt, nil}, {"card_id", kStr, nil},
		{"merchant", kObj, nil}, {"entry_mode", kStr, entry}},
	"DEVICE_CHANGE":    {{"customer", kObj, nil}, {"old_device_id", kStr, nil}, {"new_device_id", kStr, nil}},
	"LOGIN":            {{"customer", kObj, nil}, {"device_id", kStr, nil}, {"geo", kStr, nil}, {"success", kBool, nil}},
	model.MFSCashout:   {{"customer", kObj, nil}, {"account_id", kStr, nil}, {"amount", kPosInt, nil}, {"agent_id", kStr, nil}, {"geo", kStr, nil}},
	"PASSWORD_RESET":   {{"customer", kObj, nil}, {"device_id", kStr, nil}, {"method", kStr, nil}},
	model.RemittanceIn: {{"customer", kObj, nil}, {"account_id", kStr, nil}, {"amount", kPosInt, nil}, {"source_country", kStr, nil}},
	model.RulesUpdate:  {{"rules", kObj, nil}},
	model.SalaryCredit: {{"customer", kObj, nil}, {"account_id", kStr, nil}, {"amount", kPosInt, nil}, {"source", kStr, nil}},
	model.SessionEnd:   {},
	model.SessionStart: {{"config", kObj, nil}},
	"SIM_SWAP":         {{"customer", kObj, nil}},
	model.Transfer: {{"customer", kObj, nil}, {"account_id", kStr, nil}, {"amount", kPosInt, nil}, {"rail", kStr, rails},
		{"device_id", kStr, nil}, {"geo", kStr, nil}, {"counterparty", kObj, nil}},
}

var tsRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}([+-]\d{2}:\d{2}|Z)$`)
var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

type vErr string

func (e vErr) Error() string { return string(e) }

// Parse decodes and validates a request body. On failure it returns the 400 code.
func Parse(body []byte) (*model.Event, string) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, Malformed
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, Malformed
	}
	raw, ok := v.(map[string]any)
	if !ok {
		return nil, Malformed
	}
	ev, err := check(raw)
	if err != nil {
		return nil, err.Error()
	}
	return ev, ""
}

func check(raw map[string]any) (*model.Event, error) {
	// Envelope.
	for _, f := range []field{{"session_id", kStr, nil}, {"seq", kPosInt, nil}, {"type", kStr, nil}, {"ts", kTS, nil}, {"received_at", kTS, nil}} {
		if err := checkField(raw, f); err != nil {
			return nil, err
		}
	}
	typ := raw["type"].(string)
	fields, ok := typeFields[typ]
	if !ok {
		return nil, vErr(UnknownType)
	}
	for _, f := range fields {
		if err := checkField(raw, f); err != nil {
			return nil, err
		}
	}
	if err := checkBlocks(raw, typ); err != nil {
		return nil, err
	}
	seq, _ := strconv.ParseInt(string(raw["seq"].(json.Number)), 10, 64)
	ts, _ := time.Parse(time.RFC3339, raw["ts"].(string))
	return &model.Event{
		Raw: raw, Canon: canon(raw), SessionID: raw["session_id"].(string),
		Seq: seq, Type: typ, TS: ts,
	}, nil
}

func checkBlocks(raw map[string]any, typ string) error {
	if c, ok := raw["customer"].(map[string]any); ok {
		for _, f := range customerFields {
			if err := checkField(c, f); err != nil {
				return err
			}
		}
	}
	switch typ {
	case model.Transfer:
		cp := raw["counterparty"].(map[string]any)
		for _, f := range []field{{"account_id", kStr, nil}, {"bank", kStr, nil}, {"name", kStr, nil}} {
			if err := checkField(cp, f); err != nil {
				return err
			}
		}
		fs, present := cp["first_seen"]
		if !present {
			return vErr(Missing)
		}
		if fs != nil {
			s, ok := fs.(string)
			if !ok || !dateRe.MatchString(s) {
				return vErr(Invalid)
			}
			if _, err := time.Parse("2006-01-02", s); err != nil {
				return vErr(Invalid)
			}
		}
		if err := optionalString(raw, "memo"); err != nil {
			return err
		}
	case model.MFSCashout:
		if err := optionalString(raw, "memo"); err != nil {
			return err
		}
	case model.CardTxn:
		m := raw["merchant"].(map[string]any)
		for _, f := range []field{{"id", kStr, nil}, {"category", kStr, nil}, {"country", kStr, nil}} {
			if err := checkField(m, f); err != nil {
				return err
			}
		}
	case "BENEFICIARY_ADD":
		b := raw["beneficiary"].(map[string]any)
		for _, f := range []field{{"account_id", kStr, nil}, {"bank", kStr, nil}, {"name", kStr, nil}} {
			if err := checkField(b, f); err != nil {
				return err
			}
		}
	case model.SessionStart:
		cfg := raw["config"].(map[string]any)
		for _, f := range []field{{"night_start", kTS, nil}, {"night_end", kTS, nil}, {"hold_capacity_per_hour", kNonNegInt, nil},
			{"gap_timeout_ms", kPosInt, nil}, {"accounts", kArr, nil}, {"rules", kObj, nil}} {
			if err := checkField(cfg, f); err != nil {
				return err
			}
		}
		for _, a := range cfg["accounts"].([]any) {
			am, ok := a.(map[string]any)
			if !ok {
				return vErr(Invalid)
			}
			for _, f := range []field{{"account_id", kStr, nil}, {"customer_id", kStr, nil}, {"balance", kInt, nil}} {
				if err := checkField(am, f); err != nil {
					return err
				}
			}
		}
		return checkRuleset(cfg["rules"].(map[string]any))
	case model.RulesUpdate:
		return checkRuleset(raw["rules"].(map[string]any))
	}
	return nil
}

func checkRuleset(rs map[string]any) error {
	if err := checkField(rs, field{"default", kObj, nil}); err != nil {
		return err
	}
	if err := checkField(rs, field{"rules", kArr, nil}); err != nil {
		return err
	}
	d := rs["default"].(map[string]any)
	if err := checkField(d, field{"decision", kStr, decisions}); err != nil {
		return err
	}
	if err := checkField(d, field{"reason", kStr, nil}); err != nil {
		return err
	}
	for _, r := range rs["rules"].([]any) {
		rm, ok := r.(map[string]any)
		if !ok {
			return vErr(Invalid)
		}
		for _, f := range []field{{"id", kStr, nil}, {"priority", kInt, nil}, {"enabled", kBool, nil}, {"text", kStr, nil}} {
			if err := checkField(rm, f); err != nil {
				return err
			}
		}
	}
	return nil
}

func optionalString(m map[string]any, name string) error {
	v, ok := m[name]
	if !ok || v == nil {
		return nil
	}
	if _, ok := v.(string); !ok {
		return vErr(Invalid)
	}
	return nil
}

func checkField(m map[string]any, f field) error {
	v, ok := m[f.name]
	if !ok || v == nil {
		return vErr(Missing)
	}
	switch f.k {
	case kStr:
		s, ok := v.(string)
		if !ok {
			return vErr(Invalid)
		}
		if f.enum != nil && !contains(f.enum, s) {
			return vErr(Invalid)
		}
	case kInt, kPosInt, kNonNegInt:
		n, ok := v.(json.Number)
		if !ok {
			return vErr(Invalid)
		}
		i, err := strconv.ParseInt(string(n), 10, 64)
		if err != nil {
			return vErr(Invalid)
		}
		if f.k == kPosInt && i <= 0 || f.k == kNonNegInt && i < 0 {
			return vErr(Invalid)
		}
	case kBool:
		if _, ok := v.(bool); !ok {
			return vErr(Invalid)
		}
	case kTS:
		s, ok := v.(string)
		if !ok || !tsRe.MatchString(s) {
			return vErr(Invalid)
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return vErr(Invalid)
		}
	case kObj:
		if _, ok := v.(map[string]any); !ok {
			return vErr(Invalid)
		}
	case kArr:
		if _, ok := v.([]any); !ok {
			return vErr(Invalid)
		}
	}
	return nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// canon is the payload as sorted-key JSON without received_at, used to spot duplicates.
func canon(raw map[string]any) string {
	cp := make(map[string]any, len(raw))
	for k, v := range raw {
		if k != "received_at" {
			cp[k] = v
		}
	}
	b, _ := json.Marshal(cp)
	return string(b)
}
