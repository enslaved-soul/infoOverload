package query

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrInvalid marks errors caused by a bad query spec (HTTP 400).
var ErrInvalid = errors.New("invalid query")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Filter restricts events by a column, an event property ("props.<key>"), or a property of the person
// ("user.<key>", the latest value they were given with identify()).
type Filter struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

var columnFields = map[string]bool{
	"event_name": true, "event_type": true, "platform": true, "app_version": true,
	"os_version": true, "device_model": true, "user_id": true, "session_id": true,
}

var propKeyRe = regexp.MustCompile(`^[A-Za-z0-9_\-. $]{1,64}$`)

// userField reports whether a field is a person property, which needs the person-properties join in source().
func userField(field string) bool { return strings.HasPrefix(field, "user.") }

var groupTypeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ValidGroupType reports whether s can be a group type (the SDKs' group(type, key)): [a-z][a-z0-9_]{0,31}.
func ValidGroupType(s string) bool { return groupTypeRe.MatchString(s) }

// groupField splits a group field: "group.<type>" is the key of the event's group of that type (which company),
// "group.<type>.<key>" one of that group's properties (the company's plan). ok is false for other fields.
func groupField(field string) (typ, key string, ok bool) {
	rest, found := strings.CutPrefix(field, "group.")
	if !found {
		return "", "", false
	}
	typ, key, _ = strings.Cut(rest, ".")
	return typ, key, true
}

// stringExpr returns a SQL expression yielding the field as a string, plus its bind args.
// Property keys are always bound as parameters, never interpolated.
func stringExpr(field string) (string, []any, error) {
	if columnFields[field] {
		return field, nil, nil
	}
	if typ, key, ok := groupField(field); ok {
		if !ValidGroupType(typ) || (key != "" && !propKeyRe.MatchString(key)) {
			return "", nil, invalid("unknown field %q", field)
		}
		if key == "" {
			return "groups[?]", []any{typ}, nil // "" when the event has no group of that type
		}
		return "gprops[?]", []any{key}, nil // joined by source() for the one group type the query reads
	}
	if key, ok := strings.CutPrefix(field, "user."); ok {
		if !propKeyRe.MatchString(key) {
			return "", nil, invalid("unknown field %q", field)
		}
		return "uprops[?]", []any{key}, nil // "" when the person never had it
	}
	key, ok := strings.CutPrefix(field, "props.")
	if !ok || !propKeyRe.MatchString(key) {
		return "", nil, invalid("unknown field %q", field)
	}
	// Strings come back unquoted; numbers and booleans come back as their raw JSON text.
	return "if(JSONType(props, ?) = 'String', JSONExtractString(props, ?), JSONExtractRaw(props, ?))",
		[]any{key, key, key}, nil
}

func numberExpr(field string) (string, []any, error) {
	if key, ok := strings.CutPrefix(field, "user."); ok && propKeyRe.MatchString(key) {
		return "toFloat64OrZero(uprops[?])", []any{key}, nil
	}
	if typ, key, ok := groupField(field); ok && ValidGroupType(typ) && propKeyRe.MatchString(key) {
		return "toFloat64OrZero(gprops[?])", []any{key}, nil
	}
	key, ok := strings.CutPrefix(field, "props.")
	if !ok || !propKeyRe.MatchString(key) {
		return "", nil, invalid("numeric comparison needs a props.<key> field, got %q", field)
	}
	return "JSONExtractFloat(props, ?)", []any{key}, nil
}

const (
	maxFilters = 10
	// maxCohortFilters: each cohort filter embeds that cohort's whole definition as a subquery.
	maxCohortFilters = 3
)

// whereClause turns filters into " AND ..." SQL with args in placeholder order.
func whereClause(filters []Filter) (string, []any, error) {
	if len(filters) > maxFilters {
		return "", nil, invalid("at most %d filters", maxFilters)
	}
	var sb strings.Builder
	var args []any
	for _, f := range filters {
		switch f.Op {
		case "eq", "neq", "contains", "not_contains", "set", "not_set":
			expr, a, err := stringExpr(f.Field)
			if err != nil {
				return "", nil, err
			}
			switch f.Op {
			case "eq":
				fmt.Fprintf(&sb, " AND %s = ?", expr)
				args = append(append(args, a...), f.Value)
			case "neq":
				fmt.Fprintf(&sb, " AND %s != ?", expr)
				args = append(append(args, a...), f.Value)
			case "contains":
				fmt.Fprintf(&sb, " AND positionCaseInsensitive(%s, ?) > 0", expr)
				args = append(append(args, a...), f.Value)
			case "not_contains":
				fmt.Fprintf(&sb, " AND positionCaseInsensitive(%s, ?) = 0", expr)
				args = append(append(args, a...), f.Value)
			case "set":
				fmt.Fprintf(&sb, " AND %s != ''", expr)
				args = append(args, a...)
			case "not_set":
				fmt.Fprintf(&sb, " AND %s = ''", expr)
				args = append(args, a...)
			}
		case "gt", "gte", "lt", "lte":
			expr, a, err := numberExpr(f.Field)
			if err != nil {
				return "", nil, err
			}
			n, perr := strconv.ParseFloat(f.Value, 64)
			if perr != nil {
				return "", nil, invalid("filter value %q is not a number", f.Value)
			}
			op := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[f.Op]
			fmt.Fprintf(&sb, " AND %s %s ?", expr, op)
			args = append(append(args, a...), n)
		default:
			return "", nil, invalid("unknown filter op %q", f.Op)
		}
	}
	return sb.String(), args, nil
}

// ---- time buckets ----

// bucketSQL is the start of the bucket holding ts, in the project's time zone, always as a DateTime (an instant),
// so it lines up with the buckets listed in Go.
func (q *Q) bucketSQL(granularity string) (string, error) { return q.bucketOf("ts", granularity) }

func (q *Q) bucketOf(expr, granularity string) (string, error) {
	z := q.tzSQL()
	switch granularity {
	case "", "day":
		return fmt.Sprintf("toStartOfDay(%s, %s)", expr, z), nil
	case "minute":
		return fmt.Sprintf("toStartOfMinute(%s, %s)", expr, z), nil
	case "hour":
		return fmt.Sprintf("toStartOfHour(%s, %s)", expr, z), nil
	case "week":
		return fmt.Sprintf("toDateTime(toStartOfWeek(%s, 1, %s), %s)", expr, z, z), nil // Monday
	case "month":
		return fmt.Sprintf("toDateTime(toStartOfMonth(%s, %s), %s)", expr, z, z), nil
	default:
		return "", invalid("granularity must be minute, hour, day, week or month")
	}
}

// dateSQL is the project-local calendar date of expr.
func (q *Q) dateSQL(expr string) string { return fmt.Sprintf("toDate(%s, %s)", expr, q.tzSQL()) }

func bucketStart(t time.Time, g string, loc *time.Location) time.Time {
	t = t.In(loc)
	switch g {
	case "minute":
		return t.Truncate(time.Minute)
	case "hour":
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
	case "week":
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
		return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
	default:
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
}

func bucketNext(t time.Time, g string) time.Time {
	switch g {
	case "minute":
		return t.Add(time.Minute)
	case "hour":
		return t.Add(time.Hour)
	case "week":
		return t.AddDate(0, 0, 7)
	case "month":
		return t.AddDate(0, 1, 0)
	default:
		return t.AddDate(0, 0, 1)
	}
}

// maxBuckets bounds the points per series: a day by the minute (1,440), two months by the hour, four years by the day.
const maxBuckets = 1500

// buckets lists every bucket start in [from, to) so charts have no gaps.
func (q *Q) buckets(from, to time.Time, g string) ([]time.Time, error) {
	var out []time.Time
	for t := bucketStart(from, g, q.loc()); t.Before(to); t = bucketNext(t, g) {
		out = append(out, t)
		if len(out) > maxBuckets {
			return nil, invalid("the range is too long to show by %s (at most %d points): pick a coarser interval", g, maxBuckets)
		}
	}
	return out, nil
}
