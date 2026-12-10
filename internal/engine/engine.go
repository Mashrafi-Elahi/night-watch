// Package engine owns the nights: one goroutine per session puts events in
// seq order (sequencer), keeps the ledger and runs the decision pipeline.
package engine

import (
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Mashrafi-Elahi/night-watch/internal/model"
	"github.com/Mashrafi-Elahi/night-watch/internal/rules"
)

// CompileBudget is how long a ruleset compile may take (inside the 8 s limit).
var CompileBudget = 6500 * time.Millisecond

// MaxGapWait caps how long an event can wait behind a missing seq.
var MaxGapWait = 5 * time.Second

// SalvageBudget is how long a slow compile keeps going in the background.
var SalvageBudget = 90 * time.Second

// Engine holds every session.
type Engine struct {
	mu       sync.Mutex
	sessions map[string]*Session
}

// New returns an empty engine.
func New() *Engine { return &Engine{sessions: map[string]*Session{}} }

// Submit runs one validated event and returns its answer.
func (e *Engine) Submit(ev *model.Event) model.Result {
	e.mu.Lock()
	s, ok := e.sessions[ev.SessionID]
	if !ok {
		if ev.Type != model.SessionStart {
			e.mu.Unlock()
			return model.Err(400, "UNKNOWN_SESSION")
		}
		s = newSession(ev)
		e.sessions[ev.SessionID] = s
		go s.loop()
	}
	e.mu.Unlock()

	if model.IsMoneyOut(ev.Type) || model.IsMoneyIn(ev.Type) {
		if !s.accounts[ev.Str("account_id")] {
			return model.Err(400, "UNKNOWN_ACCOUNT")
		}
		if ev.Type == model.Transfer && ev.Str("rail") == "INTERNAL" && !s.accounts[ev.Str("counterparty.account_id")] {
			return model.Err(400, "UNKNOWN_ACCOUNT")
		}
	}
	reply := make(chan model.Result, 1)
	s.inbox <- request{ev: ev, reply: reply}
	select {
	case r := <-reply:
		return r
	case <-time.After(7800 * time.Millisecond):
		return model.Err(503, "TIMEOUT")
	}
}

type request struct {
	ev    *model.Event
	reply chan model.Result
}

type compileDone struct {
	seq     int64
	rs      *rules.Ruleset
	err     error
	salvage map[string]rules.Rule // late results for the ruleset of seq
}

type parked struct {
	ev      *model.Event
	waiters []chan model.Result
	arrived time.Time
	ready   bool
	rs      *rules.Ruleset
	compErr error
}

type done struct {
	canon  string
	result model.Result
	ev     *model.Event
}

type hold struct {
	acct, receiver string
	amount         int64
	open           bool
}

// Session is one night. Only its own goroutine touches the fields below inbox.
type Session struct {
	accounts map[string]bool // immutable after creation
	inbox    chan request

	gap       time.Duration
	capacity  int64
	next      int64
	parked    map[int64]*parked
	done      map[int64]*done
	givenUp   map[int64]bool
	compileCh chan compileDone
	timer     *time.Timer

	balance     map[string]int64
	frozen      map[string]bool
	holds       map[int64]*hold
	capUsed     map[string]int64
	fraudPayees map[string]bool
	history     []*model.Event
	ruleset     *rules.Ruleset
	rulesetSeq  int64
	lastArrival time.Time
}

func (s *Session) applySalvage(cd compileDone) {
	if cd.seq != s.rulesetSeq {
		return
	}
	// Copy so evaluation never sees a half-updated slice.
	rs := *s.ruleset
	rs.Rules = append([]rules.Rule(nil), s.ruleset.Rules...)
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if nr, ok := cd.salvage[r.ID]; ok && (r.Broken || r.Patched) && r.Text == nr.Text {
			nr.Priority, nr.Enabled = r.Priority, r.Enabled
			*r = nr
		}
	}
	s.ruleset = &rs
	log.Printf("salvaged %d rules of seq %d", len(cd.salvage), cd.seq)
}

func newSession(start *model.Event) *Session {
	s := &Session{
		accounts: map[string]bool{}, inbox: make(chan request, 64),
		next: 1, parked: map[int64]*parked{}, done: map[int64]*done{}, givenUp: map[int64]bool{},
		compileCh: make(chan compileDone, 8),
		balance:   map[string]int64{}, frozen: map[string]bool{}, holds: map[int64]*hold{},
		capUsed: map[string]int64{}, fraudPayees: map[string]bool{},
		ruleset: &rules.Ruleset{DefaultDecision: "APPROVE", DefaultReason: "NONE"},
	}
	cfg, _ := start.Raw["config"].(map[string]any)
	if g, ok := cfg["gap_timeout_ms"].(json.Number); ok {
		ms, _ := g.Int64()
		s.gap = time.Duration(ms) * time.Millisecond
	}
	if s.gap <= 0 {
		s.gap = 1500 * time.Millisecond
	}
	if c, ok := cfg["hold_capacity_per_hour"].(json.Number); ok {
		s.capacity, _ = c.Int64()
	}
	accts, _ := cfg["accounts"].([]any)
	for _, a := range accts {
		m, _ := a.(map[string]any)
		id, _ := m["account_id"].(string)
		bal, _ := m["balance"].(json.Number)
		b, _ := bal.Int64()
		s.accounts[id] = true
		s.balance[id] = b
	}
	return s
}

// safeProcess turns a panic into a 500 for this event and keeps the night alive.
func (s *Session) safeProcess(p *parked) (res model.Result) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("process panic seq %d: %v", p.ev.Seq, r)
			res = model.Err(500, "INTERNAL")
		}
	}()
	return s.process(p)
}

func (s *Session) loop() {
	s.timer = time.NewTimer(time.Hour)
	s.timer.Stop()
	for {
		select {
		case req := <-s.inbox:
			s.arrive(req)
		case cd := <-s.compileCh:
			if cd.salvage != nil {
				s.applySalvage(cd)
				break
			}
			if p, ok := s.parked[cd.seq]; ok {
				p.ready, p.rs, p.compErr = true, cd.rs, cd.err
			}
		case <-s.timer.C:
		}
		s.advance()
	}
}

func (s *Session) arrive(req request) {
	ev := req.ev
	if d, ok := s.done[ev.Seq]; ok {
		if d.canon == ev.Canon {
			req.reply <- d.result
		} else {
			req.reply <- model.Err(409, "PAYLOAD_MISMATCH")
		}
		return
	}
	if s.givenUp[ev.Seq] || ev.Seq < s.next {
		req.reply <- model.Err(409, "STALE_SEQ")
		return
	}
	if p, ok := s.parked[ev.Seq]; ok {
		if p.ev.Canon == ev.Canon {
			p.waiters = append(p.waiters, req.reply)
		} else {
			req.reply <- model.Err(409, "PAYLOAD_MISMATCH")
		}
		return
	}
	p := &parked{ev: ev, waiters: []chan model.Result{req.reply}, arrived: time.Now(), ready: true}
	var raw map[string]any
	switch ev.Type {
	case model.SessionStart:
		cfg, _ := ev.Raw["config"].(map[string]any)
		raw, _ = cfg["rules"].(map[string]any)
	case model.RulesUpdate:
		raw, _ = ev.Raw["rules"].(map[string]any)
	}
	if raw != nil {
		p.ready = false
		seq := ev.Seq
		deadline := time.Now().Add(CompileBudget)
		// Events that already wait behind this ruleset must still be answered
		// within 8 s, so the compile gets less time when they arrived earlier.
		for q, w := range s.parked {
			if q > ev.Seq {
				if hard := w.arrived.Add(7200 * time.Millisecond); hard.Before(deadline) {
					deadline = hard
				}
			}
		}
		go func() {
			var rs *rules.Ruleset
			var err error
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("compile panic: %v", r)
						rs, err = rules.Header(raw), fmt.Errorf("panic: %v", r)
					}
				}()
				rs, err = rules.Compile(raw, deadline)
			}()
			var pend []rules.Pending
			if err != nil {
				pend = rules.BrokenRules(rs)
			}
			s.compileCh <- compileDone{seq: seq, rs: rs, err: err}
			if len(pend) > 0 {
				// Keep trying in the background; patch the live ruleset if it is still this one.
				got := rules.Salvage(pend, SalvageBudget)
				if len(got) > 0 {
					s.compileCh <- compileDone{seq: seq, salvage: got}
				}
			}
		}()
	}
	s.parked[ev.Seq] = p
	s.lastArrival = p.arrived
}

// advance processes everything that is ready in order and gives up gaps whose time ran out.
func (s *Session) advance() {
	for {
		if p, ok := s.parked[s.next]; ok {
			if !p.ready {
				break // waiting for its compile
			}
			delete(s.parked, s.next)
			res := s.safeProcess(p)
			s.done[p.ev.Seq] = &done{canon: p.ev.Canon, result: res, ev: p.ev}
			for _, w := range p.waiters {
				w <- res
			}
			s.next++
			continue
		}
		if len(s.parked) == 0 {
			break
		}
		earliest := time.Time{}
		for _, p := range s.parked {
			if earliest.IsZero() || p.arrived.Before(earliest) {
				earliest = p.arrived
			}
		}
		// The missing seq is given up gap_timeout_ms after the latest arrival
		// (events of one burst can be spread out by the network), but never
		// later than MaxGapWait after the first event started waiting.
		deadline := s.lastArrival.Add(s.gap)
		if hard := earliest.Add(MaxGapWait); hard.Before(deadline) {
			deadline = hard
		}
		wait := time.Until(deadline)
		if wait > 0 {
			s.timer.Reset(wait)
			return
		}
		s.givenUp[s.next] = true
		s.next++
	}
	s.timer.Stop()
}
