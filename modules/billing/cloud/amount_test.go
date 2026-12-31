package billing

import (
	"math"
	"testing"
)

func TestRequestAmount(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		input, cached, output         int64
		inputRate, cacheRate, outRate string
		want                          string
	}{
		{"separate prices", 250000, 200000, 100000, "2", "0.1", "3", "0.42"},
		{"unspecified cache price", 2, 1, 0, "0.00000001", "", "0", "0.00000000000002"},
		{"zero cache price", 2, 2, 0, "5", "0", "1", "0"},
		{"applicable maximum", math.MaxInt64, 0, 0, "100000000000", "", "0", "922337203685477580700000"},
		{"cached tokens exceed total input", 2, 3, 0, "1", "", "0", ""},
		{"invalid price", 1, 0, 0, "0.000000001", "", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RequestAmount(tc.input, tc.cached, tc.output, tc.inputRate, tc.cacheRate, tc.outRate)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("amount = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestAmountRoundTrip(t *testing.T) {
	for _, value := range []string{"0", "0.00000000000001", "720000004.42", "-0.00000000000001", "-999999999999999999999.12345678901234"} {
		units, err := ParseAmount(value)
		if err != nil || FormatAmount(units) != value {
			t.Fatalf("round trip %s = %v, %v", value, units, err)
		}
	}
}
