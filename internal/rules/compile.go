package rules

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/features"
	"github.com/Mashrafi-Elahi/night-watch/internal/llm"
)

//go:embed spec_excerpt.txt
var specExcerpt string

// IsKeyword reports whether f is a built-in fact or feature keyword.
func IsKeyword(f string) bool { return features.Known(f) }

// compiled is the cached meaning of one rule text.
type compiled struct {
	When     Cond
	Decision string
	Reason   string
	Freeze   bool
	Stop     bool
}

var (
	cacheMu sync.Mutex
	cache   = map[string]compiled{}
)

func hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// Header parses the JSON parts of a ruleset (version, default, rules) without compiling texts.
func Header(raw map[string]any) *Ruleset {
	rs := &Ruleset{}
	rs.Version, _ = raw["version"].(string)
	if d, ok := raw["default"].(map[string]any); ok {
		rs.DefaultDecision, _ = d["decision"].(string)
		rs.DefaultReason, _ = d["reason"].(string)
	}
	if rs.DefaultDecision == "" {
		rs.DefaultDecision = "APPROVE"
	}
	if rs.DefaultReason == "" {
		rs.DefaultReason = "NONE"
	}
	arr, _ := raw["rules"].([]any)
	for _, x := range arr {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		r := Rule{}
		r.ID, _ = m["id"].(string)
		if p, ok := m["priority"].(json.Number); ok {
			r.Priority, _ = p.Int64()
		}
		r.Enabled, _ = m["enabled"].(bool)
		r.Text, _ = m["text"].(string)
		rs.Rules = append(rs.Rules, r)
	}
	sort.SliceStable(rs.Rules, func(i, j int) bool {
		if rs.Rules[i].Priority != rs.Rules[j].Priority {
			return rs.Rules[i].Priority < rs.Rules[j].Priority
		}
		return rs.Rules[i].ID < rs.Rules[j].ID
	})
	return rs
}

// Compile turns a ruleset JSON object into a Ruleset. Only enabled rules are compiled.
// Rules that cannot be compiled are marked Broken (skipped) and reported in the error;
// the rest of the ruleset is still usable.
func Compile(raw map[string]any, deadline time.Time) (*Ruleset, error) {
	rs := Header(raw)
	var todo []int
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if !r.Enabled {
			continue
		}
		cacheMu.Lock()
		c, ok := cache[hash(r.Text)]
		cacheMu.Unlock()
		if ok {
			apply(r, c)
			continue
		}
		todo = append(todo, i)
	}
	var failed []string
	if len(todo) > 0 {
		key := ""
		for _, i := range todo {
			key += rs.Rules[i].ID + "\x00" + hash(rs.Rules[i].Text)
		}
		got := flight(key, func() map[string]compiled { return compileTexts(rs, todo, deadline) })
		for _, i := range todo {
			r := &rs.Rules[i]
			c, ok := got[r.ID]
			if !ok {
				r.Broken = true
				failed = append(failed, r.ID)
				continue
			}
			apply(r, c)
			cacheMu.Lock()
			cache[hash(r.Text)] = c
			cacheMu.Unlock()
		}
	}
	// Disabled rules are kept (skipped by Evaluate) but never compiled.
	if len(failed) > 0 {
		return rs, fmt.Errorf("could not compile rules %v", failed)
	}
	return rs, nil
}

var (
	flightMu sync.Mutex
	flights  = map[string]*flightCall{}
)

type flightCall struct {
	done chan struct{}
	res  map[string]compiled
}

// flight runs fn once for concurrent callers with the same key.
func flight(key string, fn func() map[string]compiled) map[string]compiled {
	flightMu.Lock()
	if c, ok := flights[key]; ok {
		flightMu.Unlock()
		<-c.done
		return c.res
	}
	c := &flightCall{done: make(chan struct{})}
	flights[key] = c
	flightMu.Unlock()
	c.res = fn()
	close(c.done)
	flightMu.Lock()
	delete(flights, key)
	flightMu.Unlock()
	return c.res
}

func apply(r *Rule, c compiled) {
	r.When, r.Decision, r.Reason, r.Freeze, r.Stop = c.When, c.Decision, c.Reason, c.Freeze, c.Stop
}

type llmRule struct {
	ID       string          `json:"id"`
	When     json.RawMessage `json:"when"`
	Decision string          `json:"decision"`
	Reason   string          `json:"reason"`
	Freeze   bool            `json:"freeze"`
	Stop     bool            `json:"stop"`
}

// compileTexts asks the LLM for the listed rules, verifies, retries once with feedback.
func compileTexts(rs *Ruleset, idx []int, deadline time.Time) map[string]compiled {
	out := map[string]compiled{}
	pending := idx
	feedback := map[string]string{}
	for attempt := 0; attempt < 2 && len(pending) > 0; attempt++ {
		left := time.Until(deadline)
		if left < 1500*time.Millisecond {
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), left-300*time.Millisecond)
		res, err := askFn(ctx, rs, pending, feedback)
		cancel()
		if err != nil {
			log.Printf("compile attempt %d: %v", attempt, err)
			continue
		}
		var next []int
		for _, i := range pending {
			r := &rs.Rules[i]
			lr, ok := res[r.ID]
			if !ok {
				next = append(next, i)
				continue
			}
			c, problems := build(r.Text, lr)
			if c == nil {
				next = append(next, i)
				feedback[r.ID] = strings.Join(problems, "; ")
				continue
			}
			if len(problems) > 0 && attempt == 0 {
				// keep as fallback but retry once
				out[r.ID] = *c
				feedback[r.ID] = strings.Join(problems, "; ")
				next = append(next, i)
				continue
			}
			out[r.ID] = *c
		}
		pending = next
	}
	// Lexicon fallback for anything still missing.
	for _, i := range pending {
		r := &rs.Rules[i]
		if _, ok := out[r.ID]; ok {
			continue
		}
		if c, ok := Lexicon(r.Text); ok {
			out[r.ID] = c
		}
	}
	return out
}

// askFn is the LLM call; tests replace it.
var askFn = askChunks

// askChunks splits the rules into chunks of 3 and asks for them in parallel.
func askChunks(ctx context.Context, rs *Ruleset, idx []int, feedback map[string]string) (map[string]llmRule, error) {
	const size = 8
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[string]llmRule{}
	var lastErr error
	for start := 0; start < len(idx); start += size {
		end := start + size
		if end > len(idx) {
			end = len(idx)
		}
		wg.Add(1)
		go func(part []int) {
			defer wg.Done()
			res, err := askLLM(ctx, rs, part, feedback)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				lastErr = err
				return
			}
			for k, v := range res {
				out[k] = v
			}
		}(idx[start:end])
	}
	wg.Wait()
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out, nil
}

func askLLM(ctx context.Context, rs *Ruleset, idx []int, feedback map[string]string) (map[string]llmRule, error) {
	type item struct {
		ID       string `json:"id"`
		Text     string `json:"text"`
		Feedback string `json:"previous_attempt_problems,omitempty"`
	}
	var items []item
	for _, i := range idx {
		r := rs.Rules[i]
		items = append(items, item{r.ID, r.Text, feedback[r.ID]})
	}
	b, _ := json.MarshalIndent(items, "", " ")
	txt, err := llm.JSON(ctx, systemPrompt, "Compile these rules. Answer with {\"rules\":[...]} only.\n"+string(b))
	if err != nil {
		return nil, err
	}
	var resp struct {
		Rules []llmRule `json:"rules"`
	}
	if err := json.Unmarshal([]byte(txt), &resp); err != nil {
		return nil, err
	}
	m := map[string]llmRule{}
	for _, r := range resp.Rules {
		m[r.ID] = r
	}
	return m, nil
}

// build parses the LLM tree, overrides the outcome with the deterministic reading,
// and verifies. Returns nil if unusable; problems lists verifier complaints.
func build(text string, lr llmRule) (*compiled, []string) {
	dec := json.NewDecoder(bytes.NewReader(lr.When))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, []string{"when is not JSON"}
	}
	when, ok := ParseCond(v)
	if !ok {
		return nil, []string{"when is not a valid condition tree"}
	}
	c := &compiled{When: when, Decision: lr.Decision, Reason: lr.Reason, Freeze: lr.Freeze, Stop: lr.Stop}
	o := Outcome1(text)
	if o.Decision != "" {
		c.Decision = o.Decision
	}
	if o.Reason != "" {
		c.Reason = o.Reason
	}
	c.Freeze = o.Freeze
	if o.StopKnown {
		c.Stop = o.Stop
	}
	if severity[c.Decision] == 0 && c.Decision != "APPROVE" {
		return nil, []string{"bad decision"}
	}
	if c.Decision != "DECLINE" {
		c.Freeze = false
	}
	return c, Verify(text, &c.When)
}

// ---- deterministic outcome ----

// OutcomeWords is the deterministic reading of a rule's outcome.
type OutcomeWords struct {
	Decision  string
	Reason    string
	Freeze    bool
	Stop      bool
	StopKnown bool
}

var (
	quotedRe   = regexp.MustCompile(`"[^"]*"|“[^”]*”`)
	decisionRe = regexp.MustCompile(`\b(approve|hold|decline)\b`)
	reasons    = []struct{ phrase, code string }{
		{"account takeover", "ACCOUNT_TAKEOVER"}, {"mule activity", "MULE_ACTIVITY"},
		{"social engineering scam", "SOCIAL_ENGINEERING_SCAM"}, {"card testing", "CARD_TESTING"},
		{"dormant reactivation", "DORMANT_REACTIVATION"}, {"no fraud reason", "NONE"},
	}
)

func plain(text string) string {
	t := quotedRe.ReplaceAllString(text, " ")
	t = strings.NewReplacer("’", "'", "‘", "'").Replace(t)
	return strings.ToLower(t)
}

// Outcome1 reads decision, reason, freeze and stop from the fixed outcome words.
func Outcome1(text string) OutcomeWords {
	t := plain(text)
	var o OutcomeWords
	ds := map[string]bool{}
	for _, m := range decisionRe.FindAllString(t, -1) {
		ds[m] = true
	}
	if len(ds) == 1 {
		for d := range ds {
			o.Decision = strings.ToUpper(d)
		}
	}
	found := ""
	n := 0
	for _, r := range reasons {
		if strings.Contains(t, r.phrase) {
			found = r.code
			n++
		}
	}
	if n == 1 {
		o.Reason = found
	}
	o.Freeze = strings.Contains(t, "freeze the account") || regexp.MustCompile(`\bfreez(e|ing)\b`).MatchString(t)
	if strings.Contains(t, "further rules") {
		o.Stop, o.StopKnown = true, true
	} else if strings.Contains(t, "keep checking") {
		o.Stop, o.StopKnown = false, true
	}
	return o
}

// ---- verifier ----

var (
	numRe    = regexp.MustCompile(`\d+`)
	windowRe = regexp.MustCompile(`_(\d+)m(_inc)?$`)
	fixedNum = map[string][]string{"f.dev_big_60m": {"10000"}, "f.small_card_10m": {"100"}}
)

// Verify checks that numbers and quoted strings in the text match the tree.
func Verify(text string, when *Cond) []string {
	var problems []string
	treeNums := map[string]bool{}
	consumed := map[string]bool{}
	treeStrs := map[string]bool{}
	var walk func(c *Cond)
	addVal := func(v any) {
		switch t := v.(type) {
		case int64:
			if t < 0 {
				t = -t
			}
			treeNums[fmt.Sprint(t)] = true
		case string:
			treeStrs[t] = true
			for _, d := range numRe.FindAllString(t, -1) {
				consumed[d] = true
			}
		}
	}
	walk = func(c *Cond) {
		switch c.kind {
		case 'a':
			for i := range c.All {
				walk(&c.All[i])
			}
		case 'o':
			for i := range c.Any {
				walk(&c.Any[i])
			}
		case 'n':
			walk(c.Not)
		case 'l':
			if m := windowRe.FindStringSubmatch(c.Fact); m != nil {
				consumed[m[1]] = true
			}
			for _, n := range fixedNum[c.Fact] {
				consumed[n] = true
			}
			if !IsKeyword(c.Fact) && !strings.HasPrefix(c.Fact, "event.") && !strings.HasPrefix(c.Fact, "undefined.") {
				problems = append(problems, fmt.Sprintf("fact %q is not a keyword of the table (use undefined.<name> only if the text names something the table does not define)", c.Fact))
			}
			if c.Op == "is_missing" {
				return
			}
			if arr, ok := c.Value.([]any); ok {
				for _, e := range arr {
					addVal(e)
				}
			} else {
				addVal(c.Value)
			}
		}
	}
	walk(when)
	// quoted strings in text must be values in the tree
	for _, q := range quotedRe.FindAllString(text, -1) {
		s := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(q, "“"), "\""), "\"")
		s = strings.TrimSuffix(s, "”")
		if !treeStrs[s] {
			problems = append(problems, fmt.Sprintf("quoted value %q from the text is not a string value in the tree", s))
		}
		for _, d := range numRe.FindAllString(s, -1) {
			consumed[d] = true
		}
	}
	textNums := map[string]bool{}
	for _, d := range numRe.FindAllString(quotedRe.ReplaceAllString(text, " "), -1) {
		textNums[d] = true
	}
	for n := range treeNums {
		if !textNums[n] && !consumed[n] {
			problems = append(problems, fmt.Sprintf("number %s is in the tree but not in the text", n))
		}
	}
	for n := range textNums {
		if !treeNums[n] && !consumed[n] {
			problems = append(problems, fmt.Sprintf("number %s from the text is not used in the tree (as a value or a feature window)", n))
		}
	}
	sort.Strings(problems)
	return problems
}

// ErrNoRules is returned when nothing could compile a rule.
var ErrNoRules = errors.New("compile failed")

// Seed puts a known compiled rule in the cache (tests and warm-up).
func Seed(text, whenJSON, decision, reason string, freeze, stop bool) error {
	dec := json.NewDecoder(strings.NewReader(whenJSON))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	w, ok := ParseCond(v)
	if !ok {
		return errors.New("bad condition")
	}
	cacheMu.Lock()
	cache[hash(text)] = compiled{When: w, Decision: decision, Reason: reason, Freeze: freeze, Stop: stop}
	cacheMu.Unlock()
	return nil
}

// Patch fills broken rules from a previous ruleset's rule with the same id:
// its condition, with the outcome read from the new text. Returns ids still broken.
func Patch(rs, prev *Ruleset) []string {
	var still []string
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if !r.Broken {
			continue
		}
		done := false
		if prev != nil {
			for _, p := range prev.Rules {
				if p.ID == r.ID && p.Enabled && !p.Broken {
					o := Outcome1(r.Text)
					r.When, r.Decision, r.Reason, r.Freeze, r.Stop = p.When, p.Decision, p.Reason, p.Freeze, p.Stop
					if o.Decision != "" {
						r.Decision = o.Decision
					}
					if o.Reason != "" {
						r.Reason = o.Reason
					}
					r.Freeze = o.Freeze && r.Decision == "DECLINE"
					if o.StopKnown {
						r.Stop = o.Stop
					}
					r.Broken, r.Patched, done = false, true, true
					break
				}
			}
		}
		if !done {
			still = append(still, r.ID)
		}
	}
	return still
}

// Pending is a rule that still needs compiling after the deadline.
type Pending struct{ ID, Text string }

// BrokenRules lists the rules of rs that are broken or patched from an older ruleset.
func BrokenRules(rs *Ruleset) []Pending {
	var out []Pending
	for _, r := range rs.Rules {
		if r.Enabled && (r.Broken || r.Patched) {
			out = append(out, Pending{r.ID, r.Text})
		}
	}
	return out
}

// Salvage keeps compiling rules in the background for up to d and returns the
// rules it managed, keyed by id. It checks the cache first (another night may
// have compiled the same text) and waits 5-10 s between failed rounds so
// per-minute quota windows can reset. Results are cached.
func Salvage(ps []Pending, d time.Duration) map[string]Rule {
	out := map[string]Rule{}
	end := time.Now().Add(d)
	for round := 0; len(ps) > 0 && time.Now().Before(end); round++ {
		var left []Pending
		for _, p := range ps {
			if c, ok := cached(p.Text); ok {
				r := Rule{ID: p.ID, Text: p.Text, Enabled: true}
				apply(&r, c)
				out[p.ID] = r
			} else {
				left = append(left, p)
			}
		}
		ps = left
		if len(ps) == 0 {
			break
		}
		if round > 0 {
			time.Sleep(SalvagePause + time.Duration(rand.Int63n(int64(SalvagePause))))
		}
		rs := &Ruleset{}
		var idx []int
		for i, p := range ps {
			rs.Rules = append(rs.Rules, Rule{ID: p.ID, Text: p.Text, Enabled: true})
			idx = append(idx, i)
		}
		got := compileTexts(rs, idx, time.Now().Add(7*time.Second))
		for _, p := range ps {
			if c, ok := got[p.ID]; ok {
				cacheMu.Lock()
				cache[hash(p.Text)] = c
				cacheMu.Unlock()
			}
		}
	}
	return out
}

// SalvagePause is the base wait between failed background rounds.
var SalvagePause = 5 * time.Second

func cached(text string) (compiled, bool) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	c, ok := cache[hash(text)]
	return c, ok
}

// Refill replaces broken or patched rules with cached compiles of their text.
func Refill(rs *Ruleset) {
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if !r.Enabled || !(r.Broken || r.Patched) {
			continue
		}
		if c, ok := cached(r.Text); ok {
			apply(r, c)
			r.Broken, r.Patched = false, false
		}
	}
}
