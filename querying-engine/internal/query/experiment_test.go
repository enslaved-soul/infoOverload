package query

import (
	"math"
	"testing"
)

func within(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestExperimentStats(t *testing.T) {
	// 50/100 against 30/100: z = 0.2 / sqrt(0.4·0.6·0.02) ≈ 2.887, two-sided p ≈ 0.0039.
	if p := twoProportionP(50, 100, 30, 100); !within(p, 0.00389, 0.0001) {
		t.Errorf("p = %v", p)
	}
	if p := twoProportionP(5, 10, 5, 10); p != 1 {
		t.Errorf("identical rates: p = %v", p)
	}
	// Wilson 95% for 0/10 is 0 .. 0.2775; for 5/10 it is 0.2366 .. 0.7634.
	if lo, hi := wilson(0, 10); lo != 0 || !within(hi, 0.2775, 0.0005) {
		t.Errorf("wilson(0,10) = %v..%v", lo, hi)
	}
	if lo, hi := wilson(5, 10); !within(lo, 0.2366, 0.0005) || !within(hi, 0.7634, 0.0005) {
		t.Errorf("wilson(5,10) = %v..%v", lo, hi)
	}
}

func TestExperimentControl(t *testing.T) {
	res := &ExperimentResult{Variants: []ExperimentVariant{
		{Variant: "new_paywall", Exposed: 1000, Converted: 150},
		{Variant: "control", Exposed: 990, Converted: 100},
	}}
	scoreExperiment(res, "")
	// A variant named control is the control even when another arm is bigger; it is listed first.
	if res.Control != "control" || res.Variants[0].Variant != "control" {
		t.Fatalf("control = %q, order %v", res.Control, res.Variants)
	}
	v := res.Variants[1]
	if !v.Significant || res.Winner != "new_paywall" || v.Lift == nil || !within(*v.Lift, 0.15/(100.0/990)-1, 1e-9) {
		t.Errorf("new_paywall = %+v, winner %q", v, res.Winner)
	}
	// An explicit control wins; without a name match the biggest arm is used.
	res = &ExperimentResult{Variants: []ExperimentVariant{{Variant: "b", Exposed: 20}, {Variant: "a", Exposed: 10}}}
	scoreExperiment(res, "")
	if res.Control != "b" {
		t.Errorf("default control = %q, want the biggest", res.Control)
	}
	res = &ExperimentResult{Variants: []ExperimentVariant{{Variant: "b", Exposed: 20}, {Variant: "a", Exposed: 10}}}
	scoreExperiment(res, "a")
	if res.Control != "a" {
		t.Errorf("explicit control = %q", res.Control)
	}
}
