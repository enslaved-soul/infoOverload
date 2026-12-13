// Package alerts checks saved metrics on a schedule and calls a webhook (Slack-compatible) when one starts or
// stops breaching its condition.
package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// Definition is what an alert measures and when it fires.
type Definition struct {
	Event   string         `json:"event"`   // "" = any event
	Measure string         `json:"measure"` // total | unique_users
	Filters []query.Filter `json:"filters"`
	Window  string         `json:"window"` // hour | day: the period measured, checked once each closes
	// Condition: above / below compare with Threshold as a number; drops / rises compare with the usual value
	// (the same hour, or day, over the previous 7 days) and Threshold is a percentage.
	Condition string  `json:"condition"`
	Threshold float64 `json:"threshold"`
}

// Grace is how long after a window closes it is measured, so late-arriving events (offline SDK queues,
// worker batching) are counted.
const Grace = 5 * time.Minute

func (d *Definition) Validate() error {
	if d.Measure == "" {
		d.Measure = "total"
	}
	if d.Measure != "total" && d.Measure != "unique_users" {
		return fmt.Errorf("measure must be total or unique_users")
	}
	if d.Window != "hour" && d.Window != "day" {
		return fmt.Errorf("window must be hour or day")
	}
	switch d.Condition {
	case "above", "below":
		if d.Threshold < 0 || math.IsNaN(d.Threshold) || math.IsInf(d.Threshold, 0) {
			return fmt.Errorf("threshold must be a number of at least 0")
		}
	case "drops", "rises":
		if d.Threshold <= 0 || d.Threshold > 1000 {
			return fmt.Errorf("threshold must be a percentage between 0 and 1000")
		}
	default:
		return fmt.Errorf("condition must be above, below, drops or rises")
	}
	if len(d.Filters) > 10 {
		return fmt.Errorf("at most 10 filters")
	}
	return nil
}

func (d Definition) step() time.Duration {
	if d.Window == "hour" {
		return time.Hour
	}
	return 24 * time.Hour
}

// Window returns the last closed window at now (allowing for Grace) and when the next one can be checked.
// Days and hours are the project's (loc): a daily alert looks at yesterday from its midnight.
func (d Definition) window(now time.Time, loc *time.Location) (start, end, next time.Time) {
	if loc == nil {
		loc = time.UTC
	}
	t := now.Add(-Grace).In(loc)
	if d.Window == "hour" {
		end = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
		return end.Add(-time.Hour), end, end.Add(time.Hour).Add(Grace)
	}
	end = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	return end.AddDate(0, 0, -1), end, end.AddDate(0, 0, 1).Add(Grace)
}

// Check is one evaluation.
type Check struct {
	Start, End time.Time
	Value      float64
	Baseline   *float64 // the usual value (drops / rises)
	Breached   bool
	Next       time.Time
}

// Evaluate measures the last closed window and decides whether the condition holds.
func Evaluate(ctx context.Context, q *query.Q, d Definition, now time.Time) (*Check, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	start, end, next := d.window(now, q.Loc)
	// The window plus the 7 days before it, in windows: the last point is the value; for hourly alerts the
	// same hour on each earlier day is the baseline (traffic has a daily rhythm), for daily ones every day.
	from := start.AddDate(0, 0, -7)
	res, err := q.Trends(ctx, query.TrendsSpec{
		Series:      []query.Metric{{Event: d.Event, Measure: d.Measure}},
		Filters:     d.Filters,
		Granularity: d.Window,
	}, from, end)
	if err != nil {
		return nil, err
	}
	c := &Check{Start: start, End: end, Next: next}
	var points []query.Point
	if len(res.Series) > 0 {
		points = res.Series[0].Points
	}
	if len(points) > 0 {
		c.Value = points[len(points)-1].Value
	}
	if d.Condition == "drops" || d.Condition == "rises" {
		every := 1
		if d.Window == "hour" {
			every = 24
		}
		var sum float64
		var n int
		for i := len(points) - 1 - every; i >= 0; i -= every {
			sum += points[i].Value
			n++
		}
		if n > 0 {
			b := sum / float64(n)
			c.Baseline = &b
		}
	}
	c.Breached = breached(d, c.Value, c.Baseline)
	return c, nil
}

func breached(d Definition, value float64, baseline *float64) bool {
	switch d.Condition {
	case "above":
		return value > d.Threshold
	case "below":
		return value < d.Threshold
	case "drops":
		return baseline != nil && *baseline > 0 && value <= *baseline*(1-d.Threshold/100)
	case "rises":
		return baseline != nil && *baseline > 0 && value >= *baseline*(1+d.Threshold/100)
	}
	return false
}

// Describe is the human sentence for the condition, e.g. "signup events drop 30% below usual (per day)".
func (d Definition) Describe() string {
	what := "events"
	if d.Event != "" {
		what = d.Event + " events"
	}
	if d.Measure == "unique_users" {
		what = "people doing " + strings.TrimSuffix(what, " events")
		if d.Event == "" {
			what = "active people"
		}
	}
	per := "per " + d.Window
	switch d.Condition {
	case "above":
		return fmt.Sprintf("%s go above %s %s", what, num(d.Threshold), per)
	case "below":
		return fmt.Sprintf("%s go below %s %s", what, num(d.Threshold), per)
	case "drops":
		return fmt.Sprintf("%s drop %s%% below usual (%s)", what, num(d.Threshold), per)
	default:
		return fmt.Sprintf("%s rise %s%% above usual (%s)", what, num(d.Threshold), per)
	}
}

func num(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%.2f", f)
}

// Parse reads a stored definition.
func Parse(raw json.RawMessage) (Definition, error) {
	var d Definition
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, err
	}
	return d, d.Validate()
}
