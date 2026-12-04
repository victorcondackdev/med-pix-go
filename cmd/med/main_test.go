package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestDemoMatchesGolden(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"demo"}, &out); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/demo.golden")
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != string(want) {
		t.Fatalf("demo output changed; regenerate with: go run ./cmd/med demo > cmd/med/testdata/demo.golden\n%s", out.String())
	}
}

func TestTraceFromCSV(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"trace", "-csv", "../../testdata/golpe.csv", "-tx", "T0001"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "alcançável R$ 2.700,00 · sacado R$ 2.300,00") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := run([]string{"trace", "-csv", "../../testdata/golpe.csv", "-tx", "T0001", "-dot"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "digraph med {") || !strings.Contains(out.String(), `"laranja2" -> "saque"`) {
		t.Fatal(out.String())
	}
}

func TestErrors(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"nope"}, {"trace", "-csv", "missing.csv", "-tx", "x"}, {"trace", "-csv", "../../testdata/golpe.csv", "-tx", "T9"}} {
		if err := run(args, &out); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	if _, err := parseBRL("1.234"); err == nil {
		t.Error("three decimals accepted")
	}
	if v, _ := parseBRL("12.5"); v != 1250 {
		t.Errorf("12.5 = %d", v)
	}
	if _, err := readCSV(strings.NewReader("a,b\n")); err == nil {
		t.Error("short row accepted")
	}
}
