// Package trace follows the money of a disputed Pix through the transfers
// that came after it.
//
// The first version of the Mecanismo Especial de Devolução (MED) could only
// reach the account that received the disputed Pix; by the time the victim
// complained the money had usually moved on. MED 2.0 follows it through the
// next accounts. This package is that walk: given the transfers that
// happened and the disputed one, it says how much of the disputed amount
// each account received, passed on and still holds, and how much left the
// reachable perimeter.
//
// Money is an int64 number of centavos.
package trace

import (
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strings"
	"time"
)

// Kind is the kind of a movement.
type Kind string

// Movement kinds.
const (
	Pix        Kind = "pix"        // account to account
	Withdrawal Kind = "withdrawal" // money leaving the Pix perimeter (cash, card, boleto)
	Refund     Kind = "refund"     // a MED refund; never carries taint
)

// Tx is one movement. To is empty for withdrawals.
type Tx struct {
	ID     string
	From   string
	To     string
	Amount int64
	At     time.Time
	Kind   Kind
}

// Policy decides how much of an outgoing transfer is disputed money when the
// account also holds money of its own.
type Policy int

// Policies.
const (
	// TaintFirst assumes disputed money leaves first: a transfer carries
	// disputed money until the account has none left. It is the reading
	// that follows the most money, and the default.
	TaintFirst Policy = iota
	// Proportional splits each transfer in the proportion of disputed to
	// total balance. It needs Options.Balances.
	Proportional
)

// Options configures Trace.
type Options struct {
	// MaxLevels is how many transfers deep the walk goes, the disputed Pix
	// being level 1. Zero means 5.
	MaxLevels int
	// Window limits the walk to transfers up to this long after the
	// disputed Pix. Zero means no limit.
	Window time.Duration
	// Until, if set, ignores transfers after this instant.
	Until time.Time
	// Policy is the attribution rule.
	Policy Policy
	// Balances is each account's own balance right before the disputed Pix
	// (Proportional only; missing accounts start at zero).
	Balances map[string]int64
}

// Outcome is what happened to the disputed money carried by a hop.
type Outcome string

// Outcomes.
const (
	Followed  Outcome = "followed"   // reached an account inside the perimeter
	Beyond    Outcome = "beyond"     // moved past MaxLevels
	CashedOut Outcome = "cashed_out" // left as a withdrawal
	Returned  Outcome = "returned"   // went back to the victim
)

// Hop is a transfer after the disputed Pix that carried disputed money.
type Hop struct {
	Tx      Tx
	Level   int   // the disputed Pix is 1; a transfer out of its receiver is 2
	Tainted int64 // disputed money carried
	Outcome Outcome
}

// Holding is the position of one account in the walk.
type Holding struct {
	Account   string
	Level     int   // level of the first transfer that brought disputed money
	Received  int64 // disputed money that came in
	Forwarded int64 // disputed money that went out
	Retained  int64 // Received - Forwarded: what a block can still reach
}

// Result is the walk. Retained + Dispersed + CashedOut + Returned always
// equals Origin.Amount.
type Result struct {
	Origin    Tx
	Hops      []Hop
	Holdings  []Holding // by level, then account
	Retained  int64     // still in reachable accounts
	Dispersed int64     // moved past MaxLevels
	CashedOut int64     // left as withdrawals
	Returned  int64     // went back to the victim by itself
}

// Errors.
var (
	ErrNotFound = errors.New("trace: disputed transaction not found")
	ErrNotPix   = errors.New("trace: disputed transaction is not a Pix between accounts")
)

type state struct {
	level               int
	tainted, clean      int64
	received, forwarded int64
	touched             bool
}

// Trace walks the transfers after the one with id originID.
func Trace(txs []Tx, originID string, o Options) (Result, error) {
	if o.MaxLevels <= 0 {
		o.MaxLevels = 5
	}
	sorted := make([]Tx, len(txs))
	copy(sorted, txs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })
	at := -1
	for i, t := range sorted {
		if t.ID == originID {
			at = i
			break
		}
	}
	if at < 0 {
		return Result{}, ErrNotFound
	}
	origin := sorted[at]
	if (origin.Kind != Pix && origin.Kind != "") || origin.To == "" || origin.From == "" || origin.Amount <= 0 {
		return Result{}, ErrNotPix
	}

	acc := map[string]*state{}
	get := func(id string) *state {
		s := acc[id]
		if s == nil {
			s = &state{clean: o.Balances[id]}
			acc[id] = s
		}
		return s
	}
	res := Result{Origin: origin}
	first := get(origin.To)
	first.level, first.tainted, first.received, first.touched = 1, origin.Amount, origin.Amount, true

	for _, t := range sorted[at+1:] {
		if o.Window > 0 && t.At.After(origin.At.Add(o.Window)) {
			break
		}
		if !o.Until.IsZero() && t.At.After(o.Until) {
			break
		}
		if t.Kind == Refund || t.Amount <= 0 {
			continue
		}
		from := get(t.From)
		moved := int64(0)
		if from.tainted > 0 {
			moved = share(o.Policy, t.Amount, from.tainted, from.clean)
		}
		from.tainted -= moved
		from.forwarded += moved
		if from.clean -= t.Amount - moved; from.clean < 0 {
			from.clean = 0 // money we never saw come in
		}
		if t.To == "" || t.Kind == Withdrawal {
			if moved > 0 {
				res.CashedOut += moved
				res.Hops = append(res.Hops, Hop{t, from.level + 1, moved, CashedOut})
			}
			continue
		}
		to := get(t.To)
		to.clean += t.Amount - moved
		if moved == 0 {
			continue
		}
		hop := Hop{Tx: t, Level: from.level + 1, Tainted: moved}
		switch {
		case t.To == origin.From:
			hop.Outcome = Returned
			res.Returned += moved
		case hop.Level > o.MaxLevels:
			hop.Outcome = Beyond
			res.Dispersed += moved
		default:
			hop.Outcome = Followed
			to.tainted += moved
			to.received += moved
			if !to.touched {
				to.touched, to.level = true, hop.Level
			} else if hop.Level < to.level {
				to.level = hop.Level
			}
		}
		res.Hops = append(res.Hops, hop)
	}

	for id, s := range acc {
		if !s.touched {
			continue
		}
		res.Holdings = append(res.Holdings, Holding{id, s.level, s.received, s.forwarded, s.tainted})
		res.Retained += s.tainted
	}
	sort.Slice(res.Holdings, func(i, j int) bool {
		a, b := res.Holdings[i], res.Holdings[j]
		if a.Level != b.Level {
			return a.Level < b.Level
		}
		return a.Account < b.Account
	})
	return res, nil
}

// share is the disputed part of an outgoing amount.
func share(p Policy, amount, tainted, clean int64) int64 {
	if p == Proportional && clean > 0 {
		total := tainted + clean
		if amount >= total {
			return tainted
		}
		hi, lo := bits.Mul64(uint64(amount), uint64(tainted))
		q, _ := bits.Div64(hi, lo, uint64(total))
		return int64(q)
	}
	if amount < tainted {
		return amount
	}
	return tainted
}

// DOT renders the walk as a Graphviz digraph: accounts as nodes labelled
// with what they still hold, hops as edges labelled with the disputed money
// they carried.
func (r Result) DOT() string {
	var b strings.Builder
	b.WriteString("digraph med {\n  rankdir=LR;\n  node [shape=box, fontname=\"Helvetica\"];\n  edge [fontname=\"Helvetica\"];\n")
	fmt.Fprintf(&b, "  %q [label=%s, style=filled, fillcolor=\"#dfe9f5\"];\n", r.Origin.From, label(r.Origin.From+"\\nvítima"))
	for _, h := range r.Holdings {
		fill := "#ffffff"
		if h.Retained > 0 {
			fill = "#f6dfd6"
		}
		fmt.Fprintf(&b, "  %q [label=%s, style=filled, fillcolor=%q];\n", h.Account,
			label(fmt.Sprintf("%s\\nnível %d · retém %s", h.Account, h.Level, BRL(h.Retained))), fill)
	}
	fmt.Fprintf(&b, "  %q -> %q [label=%q, penwidth=2];\n", r.Origin.From, r.Origin.To, BRL(r.Origin.Amount))
	sinks := map[string]bool{}
	for _, h := range r.Hops {
		to := h.Tx.To
		switch h.Outcome {
		case CashedOut:
			to = "saque"
		case Beyond:
			to = "além do nível " + fmt.Sprint(h.Level-1)
		}
		if h.Outcome == CashedOut || h.Outcome == Beyond {
			if !sinks[to] {
				sinks[to] = true
				fmt.Fprintf(&b, "  %q [shape=plaintext];\n", to)
			}
		}
		style := ""
		if h.Outcome != Followed {
			style = ", style=dashed"
		}
		fmt.Fprintf(&b, "  %q -> %q [label=%q%s];\n", h.Tx.From, to, BRL(h.Tainted), style)
	}
	b.WriteString("}\n")
	return b.String()
}

// label quotes a node label keeping "\n" as Graphviz's line break.
func label(s string) string { return strings.ReplaceAll(fmt.Sprintf("%q", s), `\\n`, `\n`) }

// BRL formats centavos as "R$ 1.234,56".
func BRL(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	whole := fmt.Sprint(c / 100)
	var b strings.Builder
	for i, d := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(d)
	}
	return fmt.Sprintf("%sR$ %s,%02d", sign, b.String(), c%100)
}
