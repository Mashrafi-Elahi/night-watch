package rules

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Lexicon is the no-LLM fallback, used only when every model and key failed.
// It understands a flat "A and B and C" condition with at most one
// "either X or Y" group, built from a few common phrases. Anything it cannot
// read completely reports ok=false: we would rather skip a rule than run half of it.
func Lexicon(text string) (compiled, bool) {
	o := Outcome1(text)
	if o.Decision == "" || o.Reason == "" || !o.StopKnown {
		return compiled{}, false
	}
	t := plain(text)
	if strings.Contains(t, "not the case") || strings.Contains(t, "one of") || strings.Contains(t, "contains any") ||
		strings.Contains(t, "missing") || strings.Count(t, "either") > 1 || quotedRe.MatchString(text) {
		return compiled{}, false
	}
	t = regexp.MustCompile(`\([^)]*\)`).ReplaceAllString(t, " ")
	t = regexp.MustCompile(`(a |)transfers?,? (an |)mfs cash-outs?,? (a |)card payments?,? or (a |)bill payments?`).ReplaceAllString(t, "out4")
	t = regexp.MustCompile(`outgoing payments?`).ReplaceAllString(t, "out4")
	t = strings.NewReplacer(" or more", " ormore", " or less", " orless").Replace(t)

	// either-group span
	eStart, eEnd := -1, -1
	if i := strings.Index(t, "either"); i >= 0 {
		eStart = i
		rest := t[i:]
		end := len(rest)
		for _, sep := range []string{", then", ". ", " then "} {
			if j := strings.Index(rest, sep); j >= 0 && j < end {
				end = j
			}
		}
		eEnd = i + end
	}

	splitRe := regexp.MustCompile(`,|;|:|\. | and | or | either | both | then `)
	var all, anyG []Cond
	pos := 0
	bounds := splitRe.FindAllStringIndex(t, -1)
	bounds = append(bounds, []int{len(t), len(t)})
	for _, b := range bounds {
		clause := strings.TrimSpace(t[pos:b[0]])
		start := pos
		pos = b[1]
		if clause == "" || outcomeClause(clause) {
			continue
		}
		leaf, ok := lexLeaf(clause)
		if !ok {
			return compiled{}, false
		}
		if eStart >= 0 && start >= eStart && start < eEnd {
			anyG = append(anyG, leaf)
		} else {
			all = append(all, leaf)
		}
	}
	if len(anyG) == 1 || (eStart >= 0 && len(anyG) == 0) {
		return compiled{}, false
	}
	if len(anyG) > 1 {
		all = append(all, Cond{Any: anyG, kind: 'o'})
	}
	var when Cond
	switch len(all) {
	case 0:
		return compiled{}, false
	case 1:
		when = all[0]
	default:
		when = Cond{All: all, kind: 'a'}
	}
	c := compiled{When: when, Decision: o.Decision, Reason: o.Reason, Freeze: o.Freeze && o.Decision == "DECLINE", Stop: o.Stop}
	if len(Verify(text, &c.When)) > 0 {
		return compiled{}, false
	}
	return c, true
}

var fillerRe = regexp.MustCompile(`^(if|when|and|on top of|both of those|three things come together|four things come together|two things come together|once that matches|all of these|any one of these|this one|it|then|of those|on top of both of those)$`)

func outcomeClause(c string) bool {
	c = strings.TrimPrefix(c, "if ")
	c = strings.TrimPrefix(c, "when ")
	if fillerRe.MatchString(c) || strings.HasPrefix(c, "on top of") || strings.HasSuffix(c, "come together") {
		return true
	}
	for _, w := range []string{"approve it", "hold it", "decline it", "freeze the account", "further rules", "keep checking",
		"account takeover", "mule activity", "social engineering", "card testing", "dormant reactivation", "no fraud reason", "once that matches"} {
		if strings.Contains(c, w) {
			return true
		}
	}
	return false
}

var (
	boundWordRe = regexp.MustCompile(`(at least|no more than|more than|less than)\s+(-?\d+)`)
	boundTailRe = regexp.MustCompile(`(-?\d+)(?:\s+[a-z-]+){0,3}?\s+(ormore|orless)`)
	windowRe2   = regexp.MustCompile(`in the (\d+) minutes before`)
)

func bound(c string, skip string) (string, int64, bool) {
	if m := boundWordRe.FindStringSubmatch(c); m != nil && m[2] != skip {
		v, _ := strconv.ParseInt(m[2], 10, 64)
		return map[string]string{"at least": "gte", "no more than": "lte", "more than": "gt", "less than": "lt"}[m[1]], v, true
	}
	if m := boundTailRe.FindStringSubmatch(c); m != nil && m[1] != skip {
		v, _ := strconv.ParseInt(m[1], 10, 64)
		if m[2] == "ormore" {
			return "gte", v, true
		}
		return "lte", v, true
	}
	return "", 0, false
}

func leafOf(fact, op string, v any) Cond { return Cond{Fact: fact, Op: op, Value: v, kind: 'l'} }

func lexLeaf(c string) (Cond, bool) {
	win := ""
	if m := windowRe2.FindStringSubmatch(c); m != nil {
		win = m[1]
	}
	switch {
	case strings.Contains(c, "sim") && strings.Contains(c, "swap") && strings.Contains(c, "minutes ago"):
		if op, v, ok := bound(c, ""); ok {
			return leafOf("f.mins_since_sim_swap", op, v), true
		}
	case strings.Contains(c, "fail") && strings.Contains(c, "log") && win != "":
		op, v, ok := bound(c, win)
		if !ok {
			break
		}
		fact := "f.failed_logins_" + win + "m"
		if win == "25" {
			fact = "f.failed_25m"
		}
		return leafOf(fact, op, v), true
	case strings.Contains(c, "out4") && win != "" && !strings.Contains(c, "taka") && !strings.Contains(c, "sum") && !strings.Contains(c, "total"):
		op, v, ok := bound(c, win)
		if !ok {
			break
		}
		fact := "f.out_count_" + win + "m"
		if win == "60" {
			fact = "f.out_cnt_60m"
		}
		return leafOf(fact, op, v), true
	case strings.Contains(c, "never paid") && !strings.Contains(c, "beneficiary"):
		return leafOf("counterparty.is_new", "eq", true), true
	case strings.Contains(c, "amount") && !strings.Contains(c, "average") && !strings.Contains(c, "monthly") && !strings.Contains(c, "minutes") && !strings.Contains(c, "percent"):
		if op, v, ok := bound(c, ""); ok {
			return leafOf("event.amount", op, v), true
		}
	}
	_ = fmt.Sprint
	return Cond{}, false
}
