// Package med models the lifecycle of the Pix Mecanismo Especial de
// Devolução: a victim contests a Pix, the money is traced through the
// accounts it moved to, each account that still holds part of it gets an
// infraction report and a block, the holding institutions analyse, and what
// was blocked goes back to the victim — in parts, if the accounts were
// already empty and money shows up later.
//
// The deadlines and limits are in Rules. The defaults follow the public
// description of the mechanism and are meant to be adjusted; this package is
// a model for study and testing, not a normative reference.
package med

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/victorcondackdev/med-pix-go/trace"
)

const day = 24 * time.Hour

// Rules are the deadlines and limits of the mechanism.
type Rules struct {
	// ContestWindow is how long after the Pix the victim can contest it.
	ContestWindow time.Duration
	// AnalysisDeadline is how long a holding institution has to analyse a
	// report. Missing it is recorded as an SLA breach.
	AnalysisDeadline time.Duration
	// BlockMax is the longest a block can stand without a decision; after
	// it the report expires and the money is released.
	BlockMax time.Duration
	// RefundWindow is how long after the Pix an accepted report keeps
	// collecting money that reaches the account.
	RefundWindow time.Duration
	// MaxLevels is how many transfers deep fraud cases are traced.
	MaxLevels int
	// TraceWindow limits tracing to transfers this long after the Pix (0 = all).
	TraceWindow time.Duration
	// Policy is the attribution rule used when tracing.
	Policy trace.Policy
	// FirstReceiverOwesUnreachable adds the money the trace could not reach
	// (cashed out or moved past MaxLevels) to the claim against the account
	// that received the contested Pix, so that money reaching that account
	// later is collected too.
	FirstReceiverOwesUnreachable bool
}

// DefaultRules: 80 days to contest, 7 days to analyse, blocks of at most 11
// days, partial refunds up to 90 days after the Pix, tracing 5 levels deep.
func DefaultRules() Rules {
	return Rules{
		ContestWindow:    80 * day,
		AnalysisDeadline: 7 * day,
		BlockMax:         11 * day,
		RefundWindow:     90 * day,
		MaxLevels:        5,

		FirstReceiverOwesUnreachable: true,
	}
}

// Reason is why the Pix is contested.
type Reason string

// Reasons. Fraud covers scams, account takeover and coercion and is traced
// through the following accounts. An operational failure (a duplicated Pix,
// for instance) only reaches the account that received it.
const (
	Fraud              Reason = "FRAUD"
	OperationalFailure Reason = "OPERATIONAL_FAILURE"
)

// ReportStatus is the state of an infraction report.
type ReportStatus string

// Report states.
const (
	ReportOpen     ReportStatus = "OPEN"               // blocked, waiting for analysis
	ReportRefunded ReportStatus = "REFUNDED"           // accepted, claimed amount fully returned
	ReportPartial  ReportStatus = "PARTIALLY_REFUNDED" // accepted, still owes part of the claim
	ReportRejected ReportStatus = "REJECTED"           // analysed, block released
	ReportExpired  ReportStatus = "EXPIRED"            // never analysed, block released
)

// CaseStatus is the state of a case.
type CaseStatus string

// Case states.
const (
	CaseOpen   CaseStatus = "OPEN"
	CaseClosed CaseStatus = "CLOSED"
)

// Report is the infraction report against one account that holds disputed money.
type Report struct {
	ID         string
	CaseID     string
	Account    string
	Level      int   // 1 is the account that received the contested Pix
	Claimed    int64 // disputed money the account answers for
	Blocked    int64 // currently blocked
	Refunded   int64 // returned to the victim so far
	Status     ReportStatus
	OpenedAt   time.Time
	Deadline   time.Time // analysis deadline
	BlockUntil time.Time
	DecidedAt  time.Time
	Late       bool // analysis deadline missed
	Note       string
}

// Outstanding is what an accepted report still owes.
func (r Report) Outstanding() int64 {
	if r.Status == ReportPartial {
		return r.Claimed - r.Refunded
	}
	return 0
}

// Case is one contested Pix.
type Case struct {
	ID          string
	Tx          trace.Tx
	Reason      Reason
	Status      CaseStatus
	OpenedAt    time.Time
	RefundUntil time.Time
	ClosedAt    time.Time
	Trace       trace.Result
	Reports     []Report
}

// Recovered is the money already returned to the victim.
func (c Case) Recovered() int64 {
	var v int64
	for _, r := range c.Reports {
		v += r.Refunded
	}
	return v
}

// Blocked is the money blocked and waiting for a decision.
func (c Case) Blocked() int64 {
	var v int64
	for _, r := range c.Reports {
		v += r.Blocked
	}
	return v
}

// Unreachable is the part of the Pix the trace could not reach: cashed out
// or moved past the traced levels.
func (c Case) Unreachable() int64 { return c.Trace.CashedOut + c.Trace.Dispersed }

// EventKind names what happened.
type EventKind string

// Event kinds.
const (
	Contested    EventKind = "CONTESTED"
	ReportOpened EventKind = "REPORT_OPENED"
	Accepted     EventKind = "ACCEPTED"
	Rejected     EventKind = "REJECTED"
	Refunded     EventKind = "REFUNDED"
	SLABreach    EventKind = "SLA_BREACH"
	Expired      EventKind = "EXPIRED"
	Released     EventKind = "RELEASED"
	CaseClose    EventKind = "CASE_CLOSED"
)

// Event is an entry of the audit trail.
type Event struct {
	At       time.Time
	Kind     EventKind
	CaseID   string
	ReportID string
	Account  string
	Amount   int64
}

// Engine errors.
var (
	ErrTxNotFound = errors.New("med: transaction not found")
	ErrNotPix     = errors.New("med: only a Pix between accounts can be contested")
	ErrWindow     = errors.New("med: contest window has passed")
	ErrDuplicate  = errors.New("med: transaction already contested")
	ErrNoCase     = errors.New("med: unknown case")
	ErrNoReport   = errors.New("med: unknown report")
	ErrDecided    = errors.New("med: report is no longer open")
)

type caseState struct {
	Case
	reports []*Report
}

// Engine runs MED cases over a Book.
type Engine struct {
	mu      sync.Mutex
	book    *Book
	rules   Rules
	cases   map[string]*caseState
	order   []string
	byTx    map[string]string
	events  []Event
	markers map[string]int
}

// New returns an engine over the book.
func New(book *Book, rules Rules) *Engine {
	return &Engine{book: book, rules: rules, cases: map[string]*caseState{}, byTx: map[string]string{}, markers: map[string]int{}}
}

func (e *Engine) emit(at time.Time, k EventKind, c *caseState, r *Report, amount int64) {
	ev := Event{At: at, Kind: k, CaseID: c.ID, Amount: amount}
	if r != nil {
		ev.ReportID, ev.Account = r.ID, r.Account
	}
	e.events = append(e.events, ev)
}

// Contest opens a case for the Pix: traces the money, opens a report against
// every account that still holds part of it and blocks what is available.
func (e *Engine) Contest(txID string, reason Reason, at time.Time) (Case, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	tx, ok := e.book.Tx(txID)
	if !ok {
		return Case{}, ErrTxNotFound
	}
	if tx.Kind != trace.Pix {
		return Case{}, ErrNotPix
	}
	if _, dup := e.byTx[txID]; dup {
		return Case{}, ErrDuplicate
	}
	if at.After(tx.At.Add(e.rules.ContestWindow)) {
		return Case{}, ErrWindow
	}
	opt := trace.Options{MaxLevels: e.rules.MaxLevels, Window: e.rules.TraceWindow, Until: at, Policy: e.rules.Policy}
	if reason == OperationalFailure {
		opt.MaxLevels = 1
	}
	if opt.Policy == trace.Proportional {
		opt.Balances = e.book.BalancesAt(txID)
	}
	res, err := trace.Trace(e.book.Txs(), txID, opt)
	if err != nil {
		return Case{}, err
	}
	c := &caseState{Case: Case{
		ID: fmt.Sprintf("MED-%04d", len(e.order)+1), Tx: tx, Reason: reason, Status: CaseOpen,
		OpenedAt: at, RefundUntil: tx.At.Add(e.rules.RefundWindow), Trace: res,
	}}
	e.cases[c.ID], e.byTx[txID] = c, c.ID
	e.order = append(e.order, c.ID)
	e.emit(at, Contested, c, nil, tx.Amount)
	for _, h := range res.Holdings {
		claim := h.Retained
		if h.Account == tx.To && e.rules.FirstReceiverOwesUnreachable {
			claim += res.CashedOut + res.Dispersed
		}
		if claim == 0 {
			continue
		}
		r := &Report{
			ID: fmt.Sprintf("%s/%d", c.ID, len(c.reports)+1), CaseID: c.ID, Account: h.Account, Level: h.Level,
			Claimed: claim, Status: ReportOpen, OpenedAt: at,
			Deadline: at.Add(e.rules.AnalysisDeadline), BlockUntil: at.Add(e.rules.BlockMax),
		}
		r.Blocked = e.book.block(h.Account, r.ID, claim)
		c.reports = append(c.reports, r)
		e.emit(at, ReportOpened, c, r, r.Blocked)
	}
	e.closeIfDone(c, at)
	return c.snapshot(), nil
}

// Decide records the holding institution's analysis of a report. Accepting
// returns the blocked money to the victim at once; if the block did not
// cover the claim the report keeps collecting what reaches the account
// until the refund window ends. Rejecting releases the block.
func (e *Engine) Decide(reportID string, accept bool, note string, at time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tick(at)
	c, r := e.find(reportID)
	if r == nil {
		return ErrNoReport
	}
	if r.Status != ReportOpen {
		return ErrDecided
	}
	r.DecidedAt, r.Note = at, note
	if !accept {
		r.Status = ReportRejected
		e.emit(at, Rejected, c, r, 0)
		if v := e.book.release(r.Account, r.ID); v > 0 {
			e.emit(at, Released, c, r, v)
		}
		r.Blocked = 0
		e.closeIfDone(c, at)
		return nil
	}
	e.markers[r.Account]++
	e.emit(at, Accepted, c, r, r.Claimed)
	r.Status = ReportPartial
	e.collect(c, r, at)
	e.closeIfDone(c, at)
	return nil
}

// collect refunds what is blocked, then blocks and refunds whatever else is
// available, up to the claim.
func (e *Engine) collect(c *caseState, r *Report, at time.Time) {
	if owed := r.Claimed - r.Refunded - r.Blocked; owed > 0 && !at.After(c.RefundUntil) {
		r.Blocked += e.book.block(r.Account, r.ID, owed)
	}
	if _, v := e.book.refund(r.Account, r.ID, c.Tx.From, at); v > 0 {
		r.Refunded += v
		e.emit(at, Refunded, c, r, v)
	}
	r.Blocked = 0
	if r.Refunded >= r.Claimed {
		r.Status = ReportRefunded
	}
}

// Tick advances the cases to now: flags late analyses, expires blocks that
// outlived BlockMax, collects money that reached accounts with accepted
// reports and closes finished cases. It returns the events it produced.
func (e *Engine) Tick(now time.Time) []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.events)
	e.tick(now)
	return append([]Event(nil), e.events[n:]...)
}

func (e *Engine) tick(now time.Time) {
	for _, id := range e.order {
		c := e.cases[id]
		if c.Status == CaseClosed {
			continue
		}
		for _, r := range c.reports {
			switch r.Status {
			case ReportOpen:
				if !r.Late && now.After(r.Deadline) {
					r.Late = true
					e.emit(r.Deadline, SLABreach, c, r, 0)
				}
				if !now.Before(r.BlockUntil) {
					r.Status = ReportExpired
					e.emit(r.BlockUntil, Expired, c, r, 0)
					if v := e.book.release(r.Account, r.ID); v > 0 {
						e.emit(r.BlockUntil, Released, c, r, v)
					}
					r.Blocked = 0
				}
			case ReportPartial:
				e.collect(c, r, now)
			}
		}
		e.closeIfDone(c, now)
	}
}

func (e *Engine) closeIfDone(c *caseState, at time.Time) {
	if c.Status == CaseClosed {
		return
	}
	for _, r := range c.reports {
		if r.Status == ReportOpen || (r.Status == ReportPartial && !at.After(c.RefundUntil)) {
			return
		}
	}
	c.Status, c.ClosedAt = CaseClosed, at
	e.emit(at, CaseClose, c, nil, c.snapshot().Recovered())
}

func (e *Engine) find(reportID string) (*caseState, *Report) {
	for _, c := range e.cases {
		for _, r := range c.reports {
			if r.ID == reportID {
				return c, r
			}
		}
	}
	return nil, nil
}

func (c *caseState) snapshot() Case {
	out := c.Case
	out.Reports = make([]Report, len(c.reports))
	for i, r := range c.reports {
		out.Reports[i] = *r
	}
	return out
}

// Case returns a snapshot of a case.
func (e *Engine) Case(id string) (Case, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.cases[id]
	if c == nil {
		return Case{}, ErrNoCase
	}
	return c.snapshot(), nil
}

// Cases returns snapshots of every case in the order they were opened.
func (e *Engine) Cases() []Case {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Case, 0, len(e.order))
	for _, id := range e.order {
		out = append(out, e.cases[id].snapshot())
	}
	return out
}

// Events returns the audit trail.
func (e *Engine) Events() []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Event(nil), e.events...)
}

// Markers returns, per account, how many reports were accepted against it —
// the signal other institutions consult before accepting a Pix to it.
func (e *Engine) Markers() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]int, len(e.markers))
	for k, v := range e.markers {
		out[k] = v
	}
	return out
}

// MarkedAccounts lists the accounts with accepted reports, most first.
func (e *Engine) MarkedAccounts() []string {
	m := e.Markers()
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if m[out[i]] != m[out[j]] {
			return m[out[i]] > m[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}
