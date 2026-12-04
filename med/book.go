package med

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/victorcondackdev/med-pix-go/trace"
)

// Book is an in-memory set of accounts with balances, blocks and the list
// of movements between them. It stands in for the PSPs' core systems: the
// engine blocks, releases and refunds through it.
type Book struct {
	mu   sync.Mutex
	acc  map[string]*account
	txs  []trace.Tx
	next int
}

type account struct {
	opening, balance int64
	blocks           map[string]int64
}

// Book errors.
var (
	ErrNoAccount    = errors.New("med: unknown account")
	ErrInsufficient = errors.New("med: insufficient available balance")
)

// NewBook returns an empty book.
func NewBook() *Book { return &Book{acc: map[string]*account{}} }

// Open creates an account with an opening balance.
func (b *Book) Open(id string, balance int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acc[id] = &account{opening: balance, balance: balance, blocks: map[string]int64{}}
}

func (a *account) available() int64 {
	v := a.balance
	for _, x := range a.blocks {
		v -= x
	}
	return v
}

func (b *Book) record(kind trace.Kind, from, to string, amount int64, at time.Time) trace.Tx {
	b.next++
	t := trace.Tx{ID: fmt.Sprintf("T%04d", b.next), From: from, To: to, Amount: amount, At: at, Kind: kind}
	b.txs = append(b.txs, t)
	return t
}

// Pix moves available money between two accounts. Blocked money does not move.
func (b *Book) Pix(from, to string, amount int64, at time.Time) (trace.Tx, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, t := b.acc[from], b.acc[to]
	if f == nil || t == nil {
		return trace.Tx{}, ErrNoAccount
	}
	if amount <= 0 || f.available() < amount {
		return trace.Tx{}, ErrInsufficient
	}
	f.balance -= amount
	t.balance += amount
	return b.record(trace.Pix, from, to, amount, at), nil
}

// Withdraw takes available money out of the Pix perimeter.
func (b *Book) Withdraw(from string, amount int64, at time.Time) (trace.Tx, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.acc[from]
	if f == nil {
		return trace.Tx{}, ErrNoAccount
	}
	if amount <= 0 || f.available() < amount {
		return trace.Tx{}, ErrInsufficient
	}
	f.balance -= amount
	return b.record(trace.Withdrawal, from, "", amount, at), nil
}

// Balance is the account's total balance, blocked money included.
func (b *Book) Balance(id string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.acc[id]; a != nil {
		return a.balance
	}
	return 0
}

// Available is the balance the holder can move.
func (b *Book) Available(id string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.acc[id]; a != nil {
		return a.available()
	}
	return 0
}

// Blocked is the amount blocked in the account by MED reports.
func (b *Book) Blocked(id string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.acc[id]; a != nil {
		return a.balance - a.available()
	}
	return 0
}

// Txs returns the movements in the order they happened.
func (b *Book) Txs() []trace.Tx {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]trace.Tx(nil), b.txs...)
}

// Tx finds a movement.
func (b *Book) Tx(id string) (trace.Tx, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, t := range b.txs {
		if t.ID == id {
			return t, true
		}
	}
	return trace.Tx{}, false
}

// BalancesAt replays the movements strictly before the given one and returns
// every account's balance at that point.
func (b *Book) BalancesAt(txID string) map[string]int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]int64, len(b.acc))
	for id, a := range b.acc {
		out[id] = a.opening
	}
	txs := append([]trace.Tx(nil), b.txs...)
	sort.SliceStable(txs, func(i, j int) bool { return txs[i].At.Before(txs[j].At) })
	for _, t := range txs {
		if t.ID == txID {
			break
		}
		out[t.From] -= t.Amount
		if t.To != "" {
			out[t.To] += t.Amount
		}
	}
	return out
}

// block reserves up to amount of the available balance under key and
// returns how much was reserved.
func (b *Book) block(id, key string, amount int64) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.acc[id]
	if a == nil || amount <= 0 {
		return 0
	}
	if av := a.available(); av < amount {
		amount = av
	}
	if amount <= 0 {
		return 0
	}
	a.blocks[key] += amount
	return amount
}

// release drops the block under key and returns its amount.
func (b *Book) release(id, key string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.acc[id]
	if a == nil {
		return 0
	}
	v := a.blocks[key]
	delete(a.blocks, key)
	return v
}

// refund turns the block under key into a refund movement to the victim.
func (b *Book) refund(id, key, to string, at time.Time) (trace.Tx, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, v := b.acc[id], b.acc[to]
	if a == nil || v == nil || a.blocks[key] == 0 {
		return trace.Tx{}, 0
	}
	amount := a.blocks[key]
	delete(a.blocks, key)
	a.balance -= amount
	v.balance += amount
	return b.record(trace.Refund, id, to, amount, at), amount
}
