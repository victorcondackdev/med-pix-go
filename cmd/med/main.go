// Command med demonstrates the Pix Mecanismo Especial de Devolução.
//
//	med demo                                  a scam, traced, blocked and partly refunded
//	med trace -csv movements.csv -tx T0001    trace a contested Pix from a CSV of movements
//	med trace -csv movements.csv -tx T0001 -dot | dot -Tsvg > trace.svg
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/victorcondackdev/med-pix-go/med"
	"github.com/victorcondackdev/med-pix-go/trace"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "med:", err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: med demo | med trace -csv FILE -tx ID [-levels N] [-proportional] [-dot]")
	}
	switch args[0] {
	case "demo":
		return demo(w)
	case "trace":
		return traceCmd(args[1:], w)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func traceCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	file := fs.String("csv", "", "CSV of movements: id,from,to,amount,at (empty 'to' is a withdrawal)")
	id := fs.String("tx", "", "id of the contested Pix")
	levels := fs.Int("levels", 5, "how many transfers deep to trace")
	prop := fs.Bool("proportional", false, "attribute proportionally instead of disputed-money-first")
	dot := fs.Bool("dot", false, "print a Graphviz digraph")
	if err := fs.Parse(args); err != nil {
		return err
	}
	f, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer f.Close()
	txs, err := readCSV(f)
	if err != nil {
		return err
	}
	o := trace.Options{MaxLevels: *levels}
	if *prop {
		o.Policy = trace.Proportional
	}
	r, err := trace.Trace(txs, *id, o)
	if err != nil {
		return err
	}
	if *dot {
		_, err = io.WriteString(w, r.DOT())
		return err
	}
	printTrace(w, r)
	return nil
}

func readCSV(r io.Reader) ([]trace.Tx, error) {
	rows, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	var out []trace.Tx
	for i, row := range rows {
		if i == 0 && len(row) > 0 && row[0] == "id" {
			continue
		}
		if len(row) != 5 {
			return nil, fmt.Errorf("line %d: want 5 columns", i+1)
		}
		amount, err := parseBRL(row[3])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		at, err := time.Parse(time.RFC3339, row[4])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		k := trace.Pix
		if row[2] == "" {
			k = trace.Withdrawal
		}
		out = append(out, trace.Tx{ID: row[0], From: row[1], To: row[2], Amount: amount, At: at, Kind: k})
	}
	return out, nil
}

// parseBRL reads "1234.56" as centavos.
func parseBRL(s string) (int64, error) {
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 2 {
		return 0, fmt.Errorf("amount %q has more than two decimals", s)
	}
	frac += strings.Repeat("0", 2-len(frac))
	v, err := strconv.ParseInt(whole+frac, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("bad amount %q", s)
	}
	return v, nil
}

func printTrace(w io.Writer, r trace.Result) {
	fmt.Fprintf(w, "Pix contestado %s: %s -> %s, %s\n\n", r.Origin.ID, r.Origin.From, r.Origin.To, trace.BRL(r.Origin.Amount))
	fmt.Fprintf(w, "%-6s %-12s %14s %14s %14s\n", "nível", "conta", "recebeu", "repassou", "retém")
	for _, h := range r.Holdings {
		fmt.Fprintf(w, "%-6d %-12s %14s %14s %14s\n", h.Level, h.Account, trace.BRL(h.Received), trace.BRL(h.Forwarded), trace.BRL(h.Retained))
	}
	fmt.Fprintf(w, "\nalcançável %s · sacado %s · além do rastreio %s · voltou sozinho %s\n",
		trace.BRL(r.Retained), trace.BRL(r.CashedOut), trace.BRL(r.Dispersed), trace.BRL(r.Returned))
}

func demo(w io.Writer) error {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	const day = 24 * time.Hour
	b := med.NewBook()
	b.Open("vitima", 8000_00)
	b.Open("laranja1", 150_00)
	b.Open("terceiro", 5000_00)
	for _, a := range []string{"laranja2", "laranja3", "laranja4", "loja"} {
		b.Open(a, 0)
	}
	var err error
	step := func(_ trace.Tx, e error) {
		if err == nil {
			err = e
		}
	}
	origin, e0 := b.Pix("vitima", "laranja1", 5000_00, at(0))
	step(origin, e0)
	step(b.Pix("laranja1", "laranja2", 3000_00, at(2*time.Minute)))
	step(b.Pix("laranja1", "laranja3", 1500_00, at(3*time.Minute)))
	step(b.Pix("laranja2", "laranja4", 2000_00, at(5*time.Minute)))
	step(b.Withdraw("laranja2", 800_00, at(6*time.Minute)))
	step(b.Pix("laranja3", "loja", 400_00, at(8*time.Minute)))
	step(b.Withdraw("laranja4", 1500_00, at(10*time.Minute)))
	if err != nil {
		return err
	}

	eng := med.New(b, med.DefaultRules())
	fmt.Fprintln(w, "== 10:00 golpe: a vítima manda R$ 5.000,00; em dez minutos o dinheiro está espalhado ==")
	c, err := eng.Contest(origin.ID, med.Fraud, at(3*time.Hour))
	if err != nil {
		return err
	}
	fmt.Fprintln(w, "\n== 13:00 contestação: rastreio ==")
	printTrace(w, c.Trace)
	fmt.Fprintln(w, "\n== notificações de infração e bloqueios ==")
	printReports(w, c)

	id := map[string]string{}
	for _, r := range c.Reports {
		id[r.Account] = r.ID
	}
	for _, a := range []string{"laranja1", "laranja2", "laranja3"} {
		if err := eng.Decide(id[a], true, "conta laranja", at(day)); err != nil {
			return err
		}
	}
	if err := eng.Decide(id["loja"], false, "venda legítima, nota fiscal emitida", at(day)); err != nil {
		return err
	}
	c, _ = eng.Case(c.ID)
	fmt.Fprintln(w, "\n== dia 1: três instituições aceitam, a loja comprova a venda ==")
	printReports(w, c)

	eng.Tick(at(12 * day))
	step(b.Pix("terceiro", "laranja1", 1000_00, at(20*day)))
	eng.Tick(at(20*day + time.Hour))
	eng.Tick(at(91 * day))
	if err != nil {
		return err
	}
	c, _ = eng.Case(c.ID)
	fmt.Fprintln(w, "\n== dia 91: a instituição da laranja4 nunca respondeu; R$ 1.000,00 caíram na laranja1 no dia 20 ==")
	printReports(w, c)

	fmt.Fprintln(w, "\n== trilha de auditoria ==")
	for _, ev := range eng.Events() {
		fmt.Fprintf(w, "%s  %-13s %-10s %s\n", ev.At.Format("02/01 15:04"), ev.Kind, ev.Account, trace.BRL(ev.Amount))
	}
	fmt.Fprintf(w, "\ncaso %s %s: recuperado %s de %s (%d%%), saldo da vítima %s\n", c.ID, c.Status,
		trace.BRL(c.Recovered()), trace.BRL(c.Tx.Amount), c.Recovered()*100/c.Tx.Amount, trace.BRL(b.Balance("vitima")))
	fmt.Fprintf(w, "contas marcadas: %s\n", strings.Join(eng.MarkedAccounts(), ", "))
	return nil
}

func printReports(w io.Writer, c med.Case) {
	fmt.Fprintf(w, "%-11s %-10s %-5s %13s %13s %13s  %s\n", "notificação", "conta", "nível", "reclamado", "bloqueado", "devolvido", "situação")
	for _, r := range c.Reports {
		fmt.Fprintf(w, "%-11s %-10s %-5d %13s %13s %13s  %s\n", r.ID, r.Account, r.Level,
			trace.BRL(r.Claimed), trace.BRL(r.Blocked), trace.BRL(r.Refunded), r.Status)
	}
}
