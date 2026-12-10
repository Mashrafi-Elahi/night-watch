package engine

import (
	"fmt"
	"log"
	"strings"

	"github.com/Mashrafi-Elahi/night-watch/internal/features"
	"github.com/Mashrafi-Elahi/night-watch/internal/model"
	"github.com/Mashrafi-Elahi/night-watch/internal/rules"
)

// process runs one event in its turn and returns the stored answer.
func (s *Session) process(p *parked) model.Result {
	ev := p.ev
	switch {
	case ev.Type == model.SessionStart || ev.Type == model.RulesUpdate:
		s.history = append(s.history, ev)
		// A rule that could not be compiled is skipped rather than failing the
		// whole ruleset (422); on RULES_UPDATE it reuses the previous rule with
		// the same id. The expected answer is always the ACK.
		if p.compErr != nil {
			rules.Refill(p.rs) // a background salvage may have finished meanwhile
		}
		if p.compErr != nil && ev.Type == model.RulesUpdate {
			if still := rules.Patch(p.rs, s.ruleset); len(still) > 0 {
				log.Printf("session %s seq %d: rules skipped %v", ev.SessionID, ev.Seq, still)
			}
		} else if p.compErr != nil {
			log.Printf("session %s seq %d: %v", ev.SessionID, ev.Seq, p.compErr)
		}
		s.ruleset = p.rs
		s.rulesetSeq = ev.Seq
		return model.Ack()
	case ev.Type == model.AnalystVerdict:
		s.verdict(ev)
		s.history = append(s.history, ev)
		return model.Ack()
	case model.IsMoneyIn(ev.Type):
		acct := ev.Str("account_id")
		s.balance[acct] += ev.Int("amount")
		s.history = append(s.history, ev)
		bal := s.balance[acct]
		return model.OK(model.Body{Decision: "APPROVE", ReasonCodes: []string{"NONE"}, BalanceAfter: &bal,
			Explanation: fmt.Sprintf("APPROVE: money in, %d credited to %s.", ev.Int("amount"), acct)})
	case model.IsMoneyOut(ev.Type):
		res := s.moneyOut(ev)
		s.history = append(s.history, ev)
		return res
	}
	s.history = append(s.history, ev)
	return model.Ack()
}

func (s *Session) moneyOut(ev *model.Event) model.Result {
	acct := ev.Str("account_id")
	amt := ev.Int("amount")
	avail := s.balance[acct]
	if s.frozen[acct] {
		return model.OK(model.Body{Decision: "DECLINE", ReasonCodes: []string{"ACCOUNT_FROZEN"}, BalanceAfter: &avail,
			Explanation: fmt.Sprintf("DECLINE: account %s is frozen.", acct)})
	}
	if avail < amt {
		return model.OK(model.Body{Decision: "DECLINE", ReasonCodes: []string{"INSUFFICIENT_FUNDS"}, BalanceAfter: &avail,
			Explanation: fmt.Sprintf("DECLINE: available balance %d is lower than amount %d.", avail, amt)})
	}

	ctx := &features.Ctx{Ev: ev, History: s.history, BalanceBefore: avail, FraudPayees: s.fraudPayees}
	look := func(f string) (any, bool) {
		if strings.HasPrefix(f, "event.") {
			return ev.Get(strings.TrimPrefix(f, "event."))
		}
		return ctx.Value(f)
	}
	out := rules.Evaluate(s.ruleset, look)
	decision, reasons := out.Decision, out.Reasons

	// Step 5: hold capacity per Dhaka clock hour.
	capNote := ""
	if decision == "HOLD" {
		hour := ev.TS.In(model.Dhaka).Format("2006-01-02T15")
		if s.capUsed[hour] >= s.capacity {
			decision, reasons = "APPROVE", []string{"HOLD_CAPACITY_EXCEEDED"}
			capNote = " Hold capacity for this hour used up, approved instead."
		} else {
			s.capUsed[hour]++
		}
	}
	// Step 6: freeze.
	actions := []model.Action{}
	if decision == "DECLINE" && out.Freeze {
		actions = append(actions, model.Action{Type: "FREEZE", AccountID: acct})
		s.frozen[acct] = true
	}
	// Step 7: apply.
	receiver := ""
	if ev.Type == model.Transfer && ev.Str("rail") == "INTERNAL" {
		receiver = ev.Str("counterparty.account_id")
	}
	switch decision {
	case "APPROVE":
		s.balance[acct] -= amt
		if receiver != "" {
			s.balance[receiver] += amt
		}
	case "HOLD":
		s.balance[acct] -= amt
		s.holds[ev.Seq] = &hold{acct: acct, receiver: receiver, amount: amt, open: true}
	}
	bal := s.balance[acct]
	return model.OK(model.Body{
		Decision: decision, ReasonCodes: reasons, MatchedRules: out.Matched, Actions: actions,
		BalanceAfter: &bal, Facts: out.Facts, Explanation: explain(decision, reasons, out) + capNote,
	})
}

func explain(decision string, reasons []string, out rules.Outcome) string {
	var b strings.Builder
	if len(out.Matched) == 0 {
		fmt.Fprintf(&b, "%s by default (%s)", decision, strings.Join(reasons, ","))
	} else {
		fmt.Fprintf(&b, "%s by %s (%s)", decision, strings.Join(out.Matched, ","), strings.Join(reasons, ","))
	}
	if len(out.Order) > 0 {
		parts := make([]string, 0, len(out.Order))
		for _, f := range out.Order {
			v := out.Facts[f]
			if v == nil {
				parts = append(parts, f+"=null")
			} else {
				parts = append(parts, fmt.Sprintf("%s=%v", f, v))
			}
		}
		fmt.Fprintf(&b, "; facts: %s", strings.Join(parts, ", "))
	}
	b.WriteString(".")
	return b.String()
}

// verdict applies an analyst verdict to an earlier event.
func (s *Session) verdict(ev *model.Event) {
	ref := ev.Int("ref_seq")
	v := ev.Str("verdict")
	d, ok := s.done[ref]
	if !ok {
		return
	}
	if v == "FRAUD" && d.ev.Type == model.Transfer {
		s.fraudPayees[d.ev.Str("counterparty.account_id")] = true
	}
	h, ok := s.holds[ref]
	if !ok || !h.open {
		return
	}
	h.open = false
	if v == "FRAUD" {
		s.balance[h.acct] += h.amount
	} else if v == "LEGIT" && h.receiver != "" {
		s.balance[h.receiver] += h.amount
	}
}
