// Package rules holds the compiled rule language, its evaluator and the compiler.
package rules

import (
	"encoding/json"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Cond is one condition node of Rule Language 1.1.
type Cond struct {
	Fact  string `json:"fact,omitempty"`
	Op    string `json:"op,omitempty"`
	Value any    `json:"value,omitempty"`
	All   []Cond `json:"all,omitempty"`
	Any   []Cond `json:"any,omitempty"`
	Not   *Cond  `json:"not,omitempty"`
	kind  byte   // 'l' leaf, 'a' all, 'o' any, 'n' not
}

// Rule is a compiled rule plus its JSON fields.
type Rule struct {
	ID       string
	Priority int64
	Enabled  bool
	Broken   bool // could not be compiled: skipped
	Patched  bool // condition borrowed from the previous ruleset
	Text     string
	When     Cond
	Decision string
	Reason   string
	Freeze   bool
	Stop     bool
}

// Ruleset is a compiled ruleset. Rules are sorted in evaluation order.
type Ruleset struct {
	Version         string
	DefaultDecision string
	DefaultReason   string
	Rules           []Rule
}

// Lookup returns a fact's value; ok=false means missing.
type Lookup func(fact string) (any, bool)

// Outcome is the result of running a ruleset on one event.
type Outcome struct {
	Decision string
	Reasons  []string
	Matched  []string
	Freeze   bool // a matched DECLINE rule has freeze
	Facts    map[string]any
	Order    []string // fact names in first-read order
}

var severity = map[string]int{"APPROVE": 0, "HOLD": 1, "DECLINE": 2}

// Evaluate runs the ruleset. Combination: most severe matched decision wins;
// reason codes are the matched rules' reasons in evaluation order, de-duplicated,
// NONE dropped unless it is the only one. Default only when nothing matches.
func Evaluate(rs *Ruleset, look Lookup) Outcome {
	out := Outcome{Facts: map[string]any{}, Matched: []string{}}
	// facts: every fact read by any enabled rule, even if not reached.
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if !r.Enabled || r.Broken {
			continue
		}
		collectFacts(&r.When, func(f string) {
			if _, seen := out.Facts[f]; seen || !Reportable(f) {
				return
			}
			v, ok := look(f)
			if !ok {
				v = nil
			}
			out.Facts[f] = v
			out.Order = append(out.Order, f)
		})
	}
	best := -1
	var reasons []string
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if !r.Enabled || r.Broken || !eval(&r.When, look) {
			continue
		}
		out.Matched = append(out.Matched, r.ID)
		reasons = append(reasons, r.Reason)
		if s := severity[r.Decision]; s > best {
			best = s
			out.Decision = r.Decision
		}
		if r.Decision == "DECLINE" && r.Freeze {
			out.Freeze = true
		}
		if r.Stop {
			break
		}
	}
	if len(out.Matched) == 0 {
		out.Decision = rs.DefaultDecision
		out.Reasons = []string{rs.DefaultReason}
		return out
	}
	seen := map[string]bool{}
	for _, rc := range reasons {
		if rc == "NONE" || seen[rc] {
			continue
		}
		seen[rc] = true
		out.Reasons = append(out.Reasons, rc)
	}
	if len(out.Reasons) == 0 {
		out.Reasons = []string{"NONE"}
	}
	return out
}

// Reportable says whether a fact name belongs in the facts object.
func Reportable(f string) bool {
	if strings.HasPrefix(f, "event.") {
		return false
	}
	return IsKeyword(f)
}

func collectFacts(c *Cond, fn func(string)) {
	switch c.kind {
	case 'l':
		fn(c.Fact)
	case 'a':
		for i := range c.All {
			collectFacts(&c.All[i], fn)
		}
	case 'o':
		for i := range c.Any {
			collectFacts(&c.Any[i], fn)
		}
	case 'n':
		collectFacts(c.Not, fn)
	}
}

func eval(c *Cond, look Lookup) bool {
	switch c.kind {
	case 'a':
		for i := range c.All {
			if !eval(&c.All[i], look) {
				return false
			}
		}
		return true
	case 'o':
		for i := range c.Any {
			if eval(&c.Any[i], look) {
				return true
			}
		}
		return false
	case 'n':
		return !eval(c.Not, look)
	}
	v, ok := look(c.Fact)
	if ok && v == nil {
		ok = false
	}
	return leaf(c.Op, v, ok, c.Value)
}

func leaf(op string, v any, present bool, val any) bool {
	if op == "is_missing" {
		return !present
	}
	if !present {
		return false
	}
	switch op {
	case "eq":
		return same(v, val)
	case "neq":
		return sameType(v, val) && !same(v, val)
	case "gt", "gte", "lt", "lte":
		a, ok1 := v.(int64)
		b, ok2 := val.(int64)
		if !ok1 || !ok2 {
			return false
		}
		switch op {
		case "gt":
			return a > b
		case "gte":
			return a >= b
		case "lt":
			return a < b
		}
		return a <= b
	case "in", "not_in":
		arr, ok := val.([]any)
		if !ok {
			return false
		}
		found := false
		for _, e := range arr {
			if same(v, e) {
				found = true
				break
			}
		}
		if op == "in" {
			return found
		}
		return !found
	case "contains_any":
		s, ok := v.(string)
		arr, ok2 := val.([]any)
		if !ok || !ok2 {
			return false
		}
		hay := strings.ToLower(norm.NFC.String(s))
		for _, e := range arr {
			es, ok := e.(string)
			if !ok {
				continue
			}
			if strings.Contains(hay, strings.ToLower(norm.NFC.String(es))) {
				return true
			}
		}
		return false
	}
	return false
}

func sameType(a, b any) bool {
	switch a.(type) {
	case int64:
		_, ok := b.(int64)
		return ok
	case string:
		_, ok := b.(string)
		return ok
	case bool:
		_, ok := b.(bool)
		return ok
	case float64:
		_, ok := b.(float64)
		return ok
	}
	return false
}

func same(a, b any) bool {
	if !sameType(a, b) {
		return false
	}
	return a == b
}

// ParseCond turns decoded JSON (numbers as json.Number) into a Cond.
func ParseCond(v any) (Cond, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return Cond{}, false
	}
	if a, ok := m["all"]; ok {
		kids, ok := parseList(a)
		return Cond{All: kids, kind: 'a'}, ok
	}
	if a, ok := m["any"]; ok {
		kids, ok := parseList(a)
		return Cond{Any: kids, kind: 'o'}, ok
	}
	if n, ok := m["not"]; ok {
		kid, ok := ParseCond(n)
		return Cond{Not: &kid, kind: 'n'}, ok
	}
	f, ok1 := m["fact"].(string)
	op, ok2 := m["op"].(string)
	if !ok1 || !ok2 {
		return Cond{}, false
	}
	switch op {
	case "eq", "neq", "gt", "gte", "lt", "lte", "in", "not_in", "contains_any", "is_missing":
	default:
		return Cond{}, false
	}
	return Cond{Fact: f, Op: op, Value: normValue(m["value"]), kind: 'l'}, true
}

func parseList(v any) ([]Cond, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]Cond, 0, len(arr))
	for _, x := range arr {
		c, ok := ParseCond(x)
		if !ok {
			return nil, false
		}
		out = append(out, c)
	}
	return out, true
}

func normValue(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	case float64:
		if t == float64(int64(t)) {
			return int64(t)
		}
		return t
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = normValue(x)
		}
		return out
	}
	return v
}
