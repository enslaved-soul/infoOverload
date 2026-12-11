package query

import (
	"errors"
	"testing"
)

func TestFormulaEvaluates(t *testing.T) {
	v := []float64{200, 50, 4}
	for in, want := range map[string]float64{
		"B / A * 100":   25,
		"(A + B) / C":   62.5,
		"a - b - c":     146, // left-associative, case-insensitive
		"-A + 2 * B":    -100,
		"A / (B - 50)":  0, // division by zero is cleaned to 0
		"  C*C  ":       16,
		"1.5 * (C + 2)": 9,
	} {
		f, err := parseFormula(in, 3)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if got := clean(f.eval(v)); got != want {
			t.Errorf("%q = %v, want %v", in, got, want)
		}
	}
}

func TestFormulaRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "A +", "D", "A ** B", "(A", "A)", "sleep(5)", "A; DROP TABLE events", "1..2"} {
		if _, err := parseFormula(in, 3); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: want ErrInvalid, got %v", in, err)
		}
	}
}
