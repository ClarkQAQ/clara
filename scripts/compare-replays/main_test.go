package main

import (
	"strings"
	"testing"
)

func TestPairedComparison(t *testing.T) {
	samples := `fixture_test.go:1: delegation_replay {"scenario":"a","strategy":"single","passed":true,"currency":"CNY","cost_micros":2,"cache_read_tokens":0}
{"scenario":"a","strategy":"workers","passed":true,"currency":"CNY","cost_micros":5}
{"scenario":"b","strategy":"single","passed":true,"currency":"CNY","cost_micros":4,"cache_read_tokens":0,"wrong_branch":1}
{"scenario":"b","strategy":"workers","passed":true,"currency":"CNY","cost_micros":8,"cache_read_tokens":4,"duplicate_effects":1}`
	results, err := compare(strings.NewReader(samples))
	if err != nil {
		t.Fatal(err)
	}
	a, b := results[0], results[1]
	if a.Passed != 1 || b.Passed != 1 || *a.PerPass != 6 || *b.PerPass != 13 || *a.Cache != 0 || b.Cache != nil {
		t.Fatalf("results: %+v", results)
	}
	for _, input := range []string{
		samples + "\nfixture: delegation_replay broken",
		strings.Replace(samples, `"wrong_branch":1`, `"wrong_branch":-1`, 1),
		samples + "\n" + samples,
		strings.Replace(samples, "CNY", "USD", 1),
		strings.Replace(samples, `"a"`, `"c"`, 1),
	} {
		if _, err := compare(strings.NewReader(input)); err == nil {
			t.Fatal("accepted incomparable samples")
		}
	}
}
