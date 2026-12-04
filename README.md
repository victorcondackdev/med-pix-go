# med-pix-go

[![CI](https://github.com/victorcondackdev/med-pix-go/actions/workflows/ci.yml/badge.svg)](https://github.com/victorcondackdev/med-pix-go/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/victorcondackdev/med-pix-go.svg)](https://pkg.go.dev/github.com/victorcondackdev/med-pix-go)

The Pix **Mecanismo Especial de Devolução (MED)** as code: a victim contests
a Pix, the money is **traced through the accounts it was spread to**, every
account that still holds part of it gets an infraction report and a block,
the holding institutions analyse, and what was blocked goes back — in parts,
when the first account was already empty and money shows up later.

The first MED only reached the account that received the Pix, and by the
time anyone complained that account was empty. MED 2.0 (Resolução BCB 493,
mandatory since February 2026) follows the money. This repository is a model
of that mechanism you can run, test against and break: a tracing algorithm
with two attribution rules, and a case engine with the deadlines as
configuration.

Standard library only. Go 1.22+.

```
trace/     the walk: who received, passed on and still holds the disputed money
med/       cases, infraction reports, blocks, decisions, refunds, expiry, audit trail
cmd/med/   demo and a CSV tracer with Graphviz output
```

## Quick start

```sh
go run ./cmd/med demo
```

A R$ 5.000,00 scam is spread over four mule accounts and a shop in ten
minutes; R$ 2.300,00 is cashed out. Three hours later the victim contests:

```
nível  conta               recebeu       repassou          retém
1      laranja1        R$ 5.000,00    R$ 4.500,00      R$ 500,00
2      laranja2        R$ 3.000,00    R$ 2.800,00      R$ 200,00
2      laranja3        R$ 1.500,00      R$ 400,00    R$ 1.100,00
3      laranja4        R$ 2.000,00    R$ 1.500,00      R$ 500,00
3      loja              R$ 400,00        R$ 0,00      R$ 400,00

alcançável R$ 2.700,00 · sacado R$ 2.300,00 · além do rastreio R$ 0,00 · voltou sozinho R$ 0,00
```

Three institutions accept, the shop proves a legitimate sale, one never
answers, and money that reaches the first mule account on day 20 is
collected:

```
notificação conta      nível     reclamado     bloqueado     devolvido  situação
MED-0001/1  laranja1   1       R$ 2.800,00       R$ 0,00   R$ 1.650,00  PARTIALLY_REFUNDED
MED-0001/2  laranja2   2         R$ 200,00       R$ 0,00     R$ 200,00  REFUNDED
MED-0001/3  laranja3   2       R$ 1.100,00       R$ 0,00   R$ 1.100,00  REFUNDED
MED-0001/4  laranja4   3         R$ 500,00       R$ 0,00       R$ 0,00  EXPIRED
MED-0001/5  loja       3         R$ 400,00       R$ 0,00       R$ 0,00  REJECTED

caso MED-0001 CLOSED: recuperado R$ 2.950,00 de R$ 5.000,00 (59%), saldo da vítima R$ 5.950,00
```

Trace your own movements and draw them:

```sh
go run ./cmd/med trace -csv testdata/golpe.csv -tx T0001
go run ./cmd/med trace -csv testdata/golpe.csv -tx T0001 -dot | dot -Tsvg > rastreio.svg
```

## Tracing

```go
r, err := trace.Trace(txs, "T0001", trace.Options{MaxLevels: 5})
// r.Holdings: per account, Received / Forwarded / Retained
// r.Retained + r.Dispersed + r.CashedOut + r.Returned == r.Origin.Amount, always
```

An account that receives disputed money usually has money of its own, so
"how much of this outgoing transfer is the victim's?" has no single answer.
Two rules are implemented:

| Policy | A transfer out of an account carries… | Use |
| --- | --- | --- |
| `TaintFirst` (default) | disputed money until the account has none left | follows the most money; what you want for blocking |
| `Proportional` | disputed and own money in the proportion of the balance | fairer to accounts with legitimate balances; needs the balances before the Pix |

Transfers past `MaxLevels` are counted as dispersed, withdrawals as cashed
out, and money that goes back to the victim by itself as returned. A
property test builds random transfer graphs and checks that every centavo
lands in exactly one of those.

## The case engine

```go
book := med.NewBook()            // stands in for the institutions' ledgers
eng := med.New(book, med.DefaultRules())

c, err := eng.Contest(txID, med.Fraud, now)   // trace + reports + blocks
err = eng.Decide(c.Reports[0].ID, true, "conta laranja", now)
events := eng.Tick(now)                        // deadlines, expiries, later collection
```

| Rule | Default | Meaning |
| --- | --- | --- |
| `ContestWindow` | 80 days | after it `Contest` returns `ErrWindow` |
| `AnalysisDeadline` | 7 days | missing it emits `SLA_BREACH` |
| `BlockMax` | 11 days | an undecided block expires and is released |
| `RefundWindow` | 90 days | accepted reports keep collecting money that reaches the account |
| `MaxLevels` | 5 | tracing depth for fraud; an operational failure only reaches the first receiver |
| `FirstReceiverOwesUnreachable` | true | what was cashed out or dispersed is claimed from the account that received the Pix |

What the engine guarantees, checked by a randomised test over scams,
decisions and later movements:

- the victim never gets back more than was taken;
- blocked money cannot be moved, and no block outlives its case;
- money is neither created nor lost — refunds are movements in the book;
- every case ends `CLOSED`.

Accounts with accepted reports are counted in `Markers()`, the signal an
institution would consult before accepting a Pix to that account.

## Scope

This is a model for study, simulation and tests. The defaults follow the
public description of the mechanism; they are not a transcription of the
Pix regulation or the DICT manual, and the collection rule for the first
receiver is a modelling choice. There is no DICT API, no messaging and no
persistence here — for the surrounding pieces see
[pix-in-a-box](https://github.com/victorcondackdev/pix-in-a-box) and
[pix-psp-simulator](https://github.com/victorcondackdev/pix-psp-simulator).

## License

MIT
