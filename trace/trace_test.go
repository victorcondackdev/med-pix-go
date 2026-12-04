package trace

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func tx(id, from, to string, amount int64, min int) Tx {
	k := Pix
	if to == "" {
		k = Withdrawal
	}
	return Tx{ID: id, From: from, To: to, Amount: amount, At: t0.Add(time.Duration(min) * time.Minute), Kind: k}
}

func holding(t *testing.T, r Result, acc string) Holding {
	t.Helper()
	for _, h := range r.Holdings {
		if h.Account == acc {
			return h
		}
	}
	t.Fatalf("no holding for %s", acc)
	return Holding{}
}

func TestSplitAndCashOut(t *testing.T) {
	txs := []Tx{
		tx("0", "x", "m1", 100_00, -5), // before the dispute: ignored
		tx("A", "victim", "m1", 5000_00, 0),
		tx("B", "m1", "m2", 3000_00, 2),
		tx("C", "m1", "m3", 1500_00, 3),
		tx("D", "m2", "m4", 2000_00, 5),
		tx("E", "m2", "", 800_00, 6),
		tx("F", "m4", "", 1500_00, 10),
	}
	r, err := Trace(txs, "A", Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"m1": 500_00, "m2": 200_00, "m3": 1500_00, "m4": 500_00}
	for acc, v := range want {
		if got := holding(t, r, acc).Retained; got != v {
			t.Errorf("%s retains %d, want %d", acc, got, v)
		}
	}
	if r.Retained != 2700_00 || r.CashedOut != 2300_00 || r.Dispersed != 0 {
		t.Errorf("totals: %+v", r)
	}
	if l := holding(t, r, "m4").Level; l != 3 {
		t.Errorf("m4 level %d", l)
	}
	if len(r.Hops) != 5 {
		t.Errorf("hops: %d", len(r.Hops))
	}
}

func TestMaxLevels(t *testing.T) {
	txs := []Tx{tx("A", "v", "a1", 100, 0)}
	for i, pair := range [][2]string{{"a1", "a2"}, {"a2", "a3"}, {"a3", "a4"}, {"a4", "a5"}, {"a5", "a6"}, {"a6", "a7"}} {
		txs = append(txs, tx("h"+pair[1], pair[0], pair[1], 100, i+1))
	}
	r, _ := Trace(txs, "A", Options{})
	if r.Dispersed != 100 || r.Retained != 0 {
		t.Fatalf("default 5 levels: %+v", r)
	}
	if last := r.Hops[len(r.Hops)-1]; last.Outcome != Beyond || last.Level != 6 || last.Tx.To != "a6" {
		t.Fatalf("last hop: %+v", last)
	}
	// the transfer a6 -> a7 is outside the perimeter and not a hop
	if len(r.Hops) != 5 {
		t.Fatalf("hops: %d", len(r.Hops))
	}
	r, _ = Trace(txs, "A", Options{MaxLevels: 1})
	if r.Dispersed != 100 || len(r.Holdings) != 1 {
		t.Fatalf("1 level: %+v", r)
	}
	r, _ = Trace(txs, "A", Options{MaxLevels: 10})
	if holding(t, r, "a7").Retained != 100 {
		t.Fatalf("10 levels: %+v", r)
	}
}

func TestTaintFirstVersusProportional(t *testing.T) {
	txs := []Tx{
		tx("A", "v", "m", 1000, 0),
		tx("B", "m", "n", 600, 1),
	}
	r, _ := Trace(txs, "A", Options{})
	if holding(t, r, "n").Retained != 600 {
		t.Fatalf("taint first: %+v", r.Holdings)
	}
	// m already had 3000 of its own: 600 out of 4000 carries a quarter of the taint
	r, _ = Trace(txs, "A", Options{Policy: Proportional, Balances: map[string]int64{"m": 3000}})
	if holding(t, r, "n").Retained != 150 || holding(t, r, "m").Retained != 850 {
		t.Fatalf("proportional: %+v", r.Holdings)
	}
}

func TestCleanMoneyAfterTaintIsNotTraced(t *testing.T) {
	txs := []Tx{
		tx("A", "v", "m", 1000, 0),
		tx("B", "m", "n", 1000, 1),
		tx("C", "boss", "m", 500, 2), // salary arrives
		tx("D", "m", "shop", 500, 3), // and is spent: not disputed money
	}
	r, _ := Trace(txs, "A", Options{})
	for _, h := range r.Holdings {
		if h.Account == "shop" {
			t.Fatal("shop should not be reached")
		}
	}
	if r.Retained != 1000 {
		t.Fatalf("%+v", r)
	}
}

func TestReturnedWindowAndRefunds(t *testing.T) {
	txs := []Tx{
		tx("A", "v", "m", 1000, 0),
		tx("B", "m", "v", 300, 1),
		{ID: "R", From: "m", To: "v", Amount: 100, At: t0.Add(2 * time.Minute), Kind: Refund},
		tx("C", "m", "n", 200, 90),
	}
	r, _ := Trace(txs, "A", Options{Window: time.Hour})
	if r.Returned != 300 || r.Retained != 700 {
		t.Fatalf("%+v", r)
	}
	r, _ = Trace(txs, "A", Options{Until: t0.Add(30 * time.Second)})
	if r.Retained != 1000 || len(r.Hops) != 0 {
		t.Fatalf("until: %+v", r)
	}
}

func TestErrors(t *testing.T) {
	txs := []Tx{tx("W", "a", "", 10, 0)}
	if _, err := Trace(txs, "nope", Options{}); err != ErrNotFound {
		t.Fatal(err)
	}
	if _, err := Trace(txs, "W", Options{}); err != ErrNotPix {
		t.Fatal(err)
	}
}

// Whatever the graph, every centavo of the disputed Pix is accounted for.
func TestConservation(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	accounts := []string{"v", "a", "b", "c", "d", "e", "f", "g"}
	for round := 0; round < 400; round++ {
		txs := []Tx{tx("A", "v", "a", int64(1+rng.Intn(100000)), 0)}
		for i := 0; i < 1+rng.Intn(40); i++ {
			from := accounts[rng.Intn(len(accounts))]
			to := accounts[rng.Intn(len(accounts))]
			if rng.Intn(6) == 0 {
				to = ""
			}
			if from == to {
				continue
			}
			txs = append(txs, tx("x", from, to, int64(1+rng.Intn(60000)), 1+rng.Intn(30)))
		}
		for _, o := range []Options{{}, {MaxLevels: 2}, {Policy: Proportional, Balances: map[string]int64{"a": 5000, "b": 100}}} {
			r, err := Trace(txs, "A", o)
			if err != nil {
				t.Fatal(err)
			}
			if sum := r.Retained + r.Dispersed + r.CashedOut + r.Returned; sum != r.Origin.Amount {
				t.Fatalf("round %d: %d != %d", round, sum, r.Origin.Amount)
			}
			var hold int64
			for _, h := range r.Holdings {
				if h.Retained < 0 || h.Received-h.Forwarded != h.Retained {
					t.Fatalf("round %d: bad holding %+v", round, h)
				}
				hold += h.Retained
			}
			if hold != r.Retained {
				t.Fatalf("round %d: holdings %d != retained %d", round, hold, r.Retained)
			}
		}
	}
}

func TestDOTAndBRL(t *testing.T) {
	r, _ := Trace([]Tx{tx("A", "v", "m", 123456, 0), tx("B", "m", "", 456, 1)}, "A", Options{})
	dot := r.DOT()
	for _, want := range []string{`"v" -> "m"`, "R$ 1.234,56", `"m" -> "saque"`, "retém R$ 1.230,00"} {
		if !strings.Contains(dot, want) {
			t.Errorf("DOT lacks %q:\n%s", want, dot)
		}
	}
	for c, want := range map[int64]string{0: "R$ 0,00", 5: "R$ 0,05", 100000000: "R$ 1.000.000,00", -1050: "-R$ 10,50"} {
		if got := BRL(c); got != want {
			t.Errorf("BRL(%d) = %q", c, got)
		}
	}
}
