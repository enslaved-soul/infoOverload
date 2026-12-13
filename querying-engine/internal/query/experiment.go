package query

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ExperimentSpec compares conversion between the variants of an A/B test. Each person counts once, in the
// variant of their first exposure; they converted if they did the conversion event at or after that exposure
// (within the window, when set).
type ExperimentSpec struct {
	Exposure   string   `json:"exposure_event"` // event that marks being in the test; "" = any event carrying the variant
	Variant    string   `json:"variant_by"`     // where the variant is: props.<key> or user.<key>
	Conversion string   `json:"conversion_event"`
	WindowDays int      `json:"window_days"` // 0 = until the end of the range
	Control    string   `json:"control"`     // variant to compare against; "" = one named "control", else the one with most people
	Filters    []Filter `json:"filters"`
}

type ExperimentVariant struct {
	Variant   string  `json:"variant"`
	Exposed   uint64  `json:"exposed"`
	Converted uint64  `json:"converted"`
	Rate      float64 `json:"rate"`
	// RateLow and RateHigh are the 95% confidence interval of the rate (Wilson score).
	RateLow  float64 `json:"rate_low"`
	RateHigh float64 `json:"rate_high"`
	// Against the control (nil for the control itself): relative lift of the rate and the two-sided p-value of
	// a two-proportion z-test.
	Lift        *float64 `json:"lift,omitempty"`
	PValue      *float64 `json:"p_value,omitempty"`
	Significant bool     `json:"significant"` // p < 0.05
}

type ExperimentResult struct {
	Control  string              `json:"control"`
	Variants []ExperimentVariant `json:"variants"`
	// Winner is the variant that beats the control significantly with the biggest lift ("" = none yet).
	Winner string `json:"winner"`
}

const maxVariants = 12

func (q *Q) Experiment(ctx context.Context, s ExperimentSpec, from, to time.Time) (*ExperimentResult, error) {
	if s.Variant == "" {
		return nil, invalid("choose the property that holds the variant")
	}
	if s.Conversion == "" {
		return nil, invalid("choose the conversion event")
	}
	if s.WindowDays < 0 || s.WindowDays > 90 {
		return nil, invalid("window_days must be 0 to 90")
	}
	varExpr, vargs, err := stringExpr(s.Variant)
	if err != nil {
		return nil, err
	}
	var events []string
	if s.Exposure != "" {
		events = []string{s.Exposure, s.Conversion}
	}
	src, sargs, err := q.source(ctx, srcOpts{from: from, to: to, events: events, filters: s.Filters, fields: []string{s.Variant}})
	if err != nil {
		return nil, err
	}
	exposed := "v != ''"
	var eargs []any
	if s.Exposure != "" {
		exposed = "event_name = ? AND v != ''"
		eargs = []any{s.Exposure}
	}
	window := uint64(math.MaxUint32)
	if s.WindowDays > 0 {
		window = uint64(s.WindowDays) * 86400
	}
	// Placeholders in order: the variant expression (inner select), then the source, then the outer select.
	sql := fmt.Sprintf(`
		SELECT variant, count() AS exposed,
		       countIf(arrayExists(t -> t >= t0 AND dateDiff('second', t0, t) <= ?, convs)) AS converted
		FROM (
			SELECT person, argMinIf(v, ts, isExp) AS variant, minIf(ts, isExp) AS t0,
			       groupArrayIf(1000)(ts, event_name = ?) AS convs
			FROM (SELECT person, ts, event_name, %s AS v, %s AS isExp FROM %s)
			GROUP BY person
			HAVING countIf(isExp) > 0
		)
		GROUP BY variant ORDER BY exposed DESC, variant LIMIT %d`, varExpr, exposed, src, maxVariants)
	args := append([]any{window, s.Conversion}, vargs...)
	args = append(append(args, eargs...), sargs...)
	rows, err := q.Conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := &ExperimentResult{Variants: []ExperimentVariant{}}
	for rows.Next() {
		var v ExperimentVariant
		if err := rows.Scan(&v.Variant, &v.Exposed, &v.Converted); err != nil {
			return nil, err
		}
		res.Variants = append(res.Variants, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	scoreExperiment(res, s.Control)
	return res, nil
}

// scoreExperiment fills rates, intervals and the comparison with the control. Variants are ordered control
// first, then by name.
func scoreExperiment(res *ExperimentResult, control string) {
	if len(res.Variants) == 0 {
		return
	}
	ci := -1
	for i, v := range res.Variants {
		if v.Variant == control {
			ci = i
		}
	}
	if ci < 0 && control == "" {
		for i, v := range res.Variants {
			if strings.EqualFold(v.Variant, "control") {
				ci = i
			}
		}
	}
	if ci < 0 {
		ci = 0 // most exposed (the query orders by size)
	}
	res.Control = res.Variants[ci].Variant
	for i := range res.Variants {
		v := &res.Variants[i]
		if v.Exposed > 0 {
			v.Rate = float64(v.Converted) / float64(v.Exposed)
		}
		v.RateLow, v.RateHigh = wilson(v.Converted, v.Exposed)
	}
	c := res.Variants[ci]
	best := 0.0
	for i := range res.Variants {
		if i == ci {
			continue
		}
		v := &res.Variants[i]
		if c.Rate > 0 {
			lift := v.Rate/c.Rate - 1
			v.Lift = &lift
		}
		p := twoProportionP(v.Converted, v.Exposed, c.Converted, c.Exposed)
		v.PValue = &p
		v.Significant = p < 0.05
		if v.Significant && v.Rate > c.Rate && v.Lift != nil && *v.Lift > best {
			best, res.Winner = *v.Lift, v.Variant
		}
	}
	sort.SliceStable(res.Variants, func(i, j int) bool {
		if (res.Variants[i].Variant == res.Control) != (res.Variants[j].Variant == res.Control) {
			return res.Variants[i].Variant == res.Control
		}
		return res.Variants[i].Variant < res.Variants[j].Variant
	})
}

// wilson is the 95% Wilson score interval for k successes out of n.
func wilson(k, n uint64) (float64, float64) {
	if n == 0 {
		return 0, 0
	}
	const z = 1.959964
	p, nf := float64(k)/float64(n), float64(n)
	den := 1 + z*z/nf
	mid := (p + z*z/(2*nf)) / den
	half := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf)) / den
	return math.Max(0, mid-half), math.Min(1, mid+half)
}

// twoProportionP is the two-sided p-value that rates k1/n1 and k2/n2 differ (pooled z-test).
func twoProportionP(k1, n1, k2, n2 uint64) float64 {
	if n1 == 0 || n2 == 0 {
		return 1
	}
	p1, p2 := float64(k1)/float64(n1), float64(k2)/float64(n2)
	pool := float64(k1+k2) / float64(n1+n2)
	se := math.Sqrt(pool * (1 - pool) * (1/float64(n1) + 1/float64(n2)))
	if se == 0 {
		return 1
	}
	z := math.Abs(p1-p2) / se
	return math.Erfc(z / math.Sqrt2)
}
