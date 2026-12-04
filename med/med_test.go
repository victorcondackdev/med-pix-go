package med

import (
	"errors"
	"math/rand"
	"testing"
	"time"

	"github.com/victorcondackdev/med-pix-go/trace"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return t0.Add(d) }

// scam: the victim sends 5.000,00 to m1, who spreads it.
func scam(t *testing.T) (*Book, *Engine, string) {
	t.Helper()
	b := NewBook()
	b.Open("victim", 8000_00)
	b.Open("m1", 150_00)
	for _, a := range []string{"m2", "m3", "m4", "shop", "other"} {
		b.Open(a, 0)
	}
	b.acc["other"].balance, b.acc["other"].opening = 5000_00, 5000_00
	must := func(_ trace.Tx, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	origin, err := b.Pix("victim", "m1", 5000_00, at(0))
	if err != nil {
		t.Fatal(err)
	}
	must(b.Pix("m1", "m2", 3000_00, at(2*time.Minute)))
	must(b.Pix("m1", "m3", 1500_00, at(3*time.Minute)))
	must(b.Pix("m2", "m4", 2000_00, at(5*time.Minute)))
	must(b.Withdraw("m2", 800_00, at(6*time.Minute)))
	must(b.Pix("m3", "shop", 400_00, at(8*time.Minute)))
	must(b.Withdraw("m4", 1500_00, at(10*time.Minute)))
	return b, New(b, DefaultRules()), origin.ID
}

func report(t *testing.T, c Case, acc string) Report {
	t.Helper()
	for _, r := range c.Reports {
		if r.Account == acc {
			return r
		}
	}
	t.Fatalf("no report for %s", acc)
	return Report{}
}

func TestFullLifecycle(t *testing.T) {
	b, e, id := scam(t)
	c, err := e.Contest(id, Fraud, at(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Reports) != 5 || c.Unreachable() != 2300_00 {
		t.Fatalf("reports %d, unreachable %d", len(c.Reports), c.Unreachable())
	}
	// m1 answers for what it holds (500) plus what could not be reached (2300),
	// but only has 650 to block.
	m1 := report(t, c, "m1")
	if m1.Claimed != 2800_00 || m1.Blocked != 650_00 || m1.Level != 1 {
		t.Fatalf("m1: %+v", m1)
	}
	if got := report(t, c, "m4"); got.Claimed != 500_00 || got.Level != 3 {
		t.Fatalf("m4: %+v", got)
	}
	if c.Blocked() != 650_00+200_00+1100_00+500_00+400_00 {
		t.Fatalf("blocked %d", c.Blocked())
	}

	// blocked money cannot leave
	if _, err := b.Pix("m3", "m2", 1, at(4*time.Hour)); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("blocked money moved: %v", err)
	}

	day1 := at(24 * time.Hour)
	for _, acc := range []string{"m1", "m2", "m3"} {
		if err := e.Decide(report(t, c, acc).ID, true, "conta laranja", day1); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Decide(report(t, c, "shop").ID, false, "venda legítima", day1); err != nil {
		t.Fatal(err)
	}
	if b.Available("shop") != 400_00 {
		t.Fatal("shop not released")
	}
	c, _ = e.Case(c.ID)
	if c.Recovered() != 650_00+200_00+1100_00 || report(t, c, "m1").Status != ReportPartial || report(t, c, "m2").Status != ReportRefunded {
		t.Fatalf("after decisions: recovered %d, %+v", c.Recovered(), c.Reports)
	}
	if b.Balance("victim") != 3000_00+1950_00 {
		t.Fatalf("victim balance %d", b.Balance("victim"))
	}

	// m4's institution never answers: SLA breach at 7 days, release at 11
	ev := e.Tick(at(8 * day))
	if len(ev) != 1 || ev[0].Kind != SLABreach || ev[0].Account != "m4" {
		t.Fatalf("events: %+v", ev)
	}
	e.Tick(at(12 * day))
	c, _ = e.Case(c.ID)
	if r := report(t, c, "m4"); r.Status != ReportExpired || !r.Late || b.Available("m4") != 500_00 {
		t.Fatalf("m4: %+v", r)
	}
	if err := e.Decide(report(t, c, "m4").ID, true, "", at(13*day)); !errors.Is(err, ErrDecided) {
		t.Fatalf("decide after expiry: %v", err)
	}

	// money reaches m1 later: collected up to the claim
	if _, err := b.Pix("other", "m1", 1000_00, at(20*day)); err != nil {
		t.Fatal(err)
	}
	e.Tick(at(20*day + time.Hour))
	c, _ = e.Case(c.ID)
	if r := report(t, c, "m1"); r.Refunded != 1650_00 || r.Outstanding() != 1150_00 || c.Status != CaseOpen {
		t.Fatalf("m1 after sweep: %+v", r)
	}

	// after the refund window nothing more is collected and the case closes
	if _, err := b.Pix("other", "m1", 3000_00, at(95*day)); err != nil {
		t.Fatal(err)
	}
	e.Tick(at(96 * day))
	c, _ = e.Case(c.ID)
	if c.Status != CaseClosed || c.Recovered() != 2950_00 || b.Available("m1") != 3000_00 {
		t.Fatalf("end: %s recovered %d", c.Status, c.Recovered())
	}
	if m := e.Markers(); m["m1"] != 1 || m["shop"] != 0 || e.MarkedAccounts()[0] != "m1" {
		t.Fatalf("markers: %v", m)
	}
	last := e.Events()[len(e.Events())-1]
	if last.Kind != CaseClose || last.Amount != 2950_00 {
		t.Fatalf("last event: %+v", last)
	}
}

func TestOperationalFailureOnlyReachesFirstReceiver(t *testing.T) {
	b, e, id := scam(t)
	c, err := e.Contest(id, OperationalFailure, at(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Reports) != 1 || c.Reports[0].Account != "m1" || c.Reports[0].Claimed != 5000_00 || c.Reports[0].Blocked != 650_00 {
		t.Fatalf("%+v", c.Reports)
	}
	if b.Blocked("m2") != 0 {
		t.Fatal("m2 blocked")
	}
}

func TestContestErrors(t *testing.T) {
	b, e, id := scam(t)
	if _, err := e.Contest("T9999", Fraud, at(0)); !errors.Is(err, ErrTxNotFound) {
		t.Fatal(err)
	}
	if _, err := e.Contest(id, Fraud, at(81*day)); !errors.Is(err, ErrWindow) {
		t.Fatal(err)
	}
	w := b.Txs()[4]
	if _, err := e.Contest(w.ID, Fraud, at(time.Hour)); !errors.Is(err, ErrNotPix) {
		t.Fatal(err)
	}
	if _, err := e.Contest(id, Fraud, at(80*day)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Contest(id, Fraud, at(80*day)); !errors.Is(err, ErrDuplicate) {
		t.Fatal(err)
	}
	if err := e.Decide("nope", true, "", at(80*day)); !errors.Is(err, ErrNoReport) {
		t.Fatal(err)
	}
	if _, err := e.Case("nope"); !errors.Is(err, ErrNoCase) {
		t.Fatal(err)
	}
}

func TestEverythingRecoveredClosesAtOnce(t *testing.T) {
	b := NewBook()
	b.Open("v", 1000)
	b.Open("m", 0)
	o, _ := b.Pix("v", "m", 1000, at(0))
	e := New(b, DefaultRules())
	c, _ := e.Contest(o.ID, Fraud, at(time.Minute))
	if err := e.Decide(c.Reports[0].ID, true, "", at(time.Hour)); err != nil {
		t.Fatal(err)
	}
	c, _ = e.Case(c.ID)
	if c.Status != CaseClosed || b.Balance("v") != 1000 || b.Balance("m") != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestProportionalPolicyUsesBalancesBeforeThePix(t *testing.T) {
	b := NewBook()
	b.Open("v", 1000)
	b.Open("m", 3000)
	b.Open("n", 0)
	o, _ := b.Pix("v", "m", 1000, at(0))
	b.Pix("m", "n", 600, at(time.Minute))
	r := DefaultRules()
	r.Policy = trace.Proportional
	r.FirstReceiverOwesUnreachable = false
	c, _ := New(b, r).Contest(o.ID, Fraud, at(time.Hour))
	if report(t, c, "n").Claimed != 150 || report(t, c, "m").Claimed != 850 {
		t.Fatalf("%+v", c.Reports)
	}
}

// Random scams with random decisions: the victim never gets back more than
// was taken, no account goes negative and money is neither created nor lost.
func TestInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	names := []string{"v", "a", "b", "c", "d", "e"}
	for round := 0; round < 300; round++ {
		b := NewBook()
		var total int64
		for _, n := range names {
			bal := int64(rng.Intn(5000))
			if n == "v" {
				bal = 100000
			}
			b.Open(n, bal)
			total += bal
		}
		amount := int64(1 + rng.Intn(90000))
		o, _ := b.Pix("v", "a", amount, at(0))
		var out int64
		move := func(min int) {
			from, to := names[1+rng.Intn(5)], names[1+rng.Intn(5)]
			v := int64(1 + rng.Intn(40000))
			if rng.Intn(5) == 0 {
				if _, err := b.Withdraw(from, v, at(time.Duration(min)*time.Minute)); err == nil {
					out += v
				}
			} else if from != to {
				b.Pix(from, to, v, at(time.Duration(min)*time.Minute))
			}
		}
		for i := 0; i < rng.Intn(25); i++ {
			move(i + 1)
		}
		e := New(b, DefaultRules())
		c, err := e.Contest(o.ID, Fraud, at(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range c.Reports {
			if rng.Intn(4) > 0 {
				e.Decide(r.ID, rng.Intn(3) > 0, "", at(time.Duration(1+rng.Intn(15))*day))
			}
		}
		for i := 0; i < 20; i++ {
			move(60*24*20 + i)
		}
		e.Tick(at(30 * day))
		e.Tick(at(100 * day))
		c, _ = e.Case(c.ID)
		if c.Recovered() > amount {
			t.Fatalf("round %d: recovered %d of %d", round, c.Recovered(), amount)
		}
		if c.Status != CaseClosed || c.Blocked() != 0 {
			t.Fatalf("round %d: %s blocked %d", round, c.Status, c.Blocked())
		}
		var sum int64
		for _, n := range names {
			if b.Available(n) < 0 || b.Blocked(n) != 0 {
				t.Fatalf("round %d: %s available %d blocked %d", round, n, b.Available(n), b.Blocked(n))
			}
			sum += b.Balance(n)
		}
		if sum+out != total {
			t.Fatalf("round %d: money changed: %d + %d != %d", round, sum, out, total)
		}
		if b.Balance("v") != 100000-amount+c.Recovered() {
			t.Fatalf("round %d: victim balance", round)
		}
	}
}
