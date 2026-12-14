package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every tool schema must be strict-compatible: all properties required, no extra fields, nested objects too.
func TestAskToolSchemasAreStrict(t *testing.T) {
	seen := map[string]bool{}
	var check func(path string, s map[string]any)
	check = func(path string, s map[string]any) {
		switch s["type"] {
		case "object":
			props, _ := s["properties"].(map[string]any)
			req, _ := s["required"].([]string)
			if s["additionalProperties"] != false {
				t.Errorf("%s: additionalProperties must be false", path)
			}
			if len(req) != len(props) {
				t.Errorf("%s: %d properties but %d required", path, len(props), len(req))
			}
			for _, k := range req {
				p, ok := props[k].(map[string]any)
				if !ok {
					t.Errorf("%s: required %q has no schema", path, k)
					continue
				}
				check(path+"."+k, p)
			}
		case "array":
			check(path+"[]", s["items"].(map[string]any))
		}
	}
	for _, tool := range askTools() {
		if seen[tool.Name] {
			t.Errorf("duplicate tool %s", tool.Name)
		}
		seen[tool.Name] = true
		check(tool.Name, tool.Schema)
	}
	for _, name := range reportTools {
		if !seen[name] {
			t.Errorf("report tool %s has no schema", name)
		}
	}
}

// Report tool input becomes the same saved report the dashboard stores, and the server can run it.
func TestSavedFromTool(t *testing.T) {
	cases := []struct {
		tool, input, wantType string
		check                 func(t *testing.T, q queryRequest, r savedReport)
	}{
		{"trends", `{"title":"Sign-ups","range":"7d","metrics":[{"event":"signup","measure":"unique_users","property":"","filters":[]}],
			"formula":"","filters":[{"field":"platform","op":"eq","value":"web"}],"group_by":"props.plan","granularity":"day","compare":true,"ranking":true}`,
			"trends", func(t *testing.T, q queryRequest, r savedReport) {
				if len(q.Series) != 1 || q.Series[0].Event != "signup" || !q.Compare || !q.Leaderboard || q.GroupBy != "props.plan" || len(q.Filters) != 1 {
					t.Errorf("query = %+v", q)
				}
			}},
		// A provider without strict tools may leave fields out: defaults fill them.
		{"funnel", `{"steps":["signup","purchase"]}`, "funnel", func(t *testing.T, q queryRequest, r savedReport) {
			if q.WindowSeconds != 7*86400 || r.Range != "30d" || len(q.Steps) != 2 {
				t.Errorf("query = %+v, range %q", q, r.Range)
			}
		}},
		{"retention", `{"title":"Weekly","range":"90d","start_event":"","return_event":"","period":"week","periods":0,"mode":"","filters":[]}`,
			"retention", func(t *testing.T, q queryRequest, r savedReport) {
				if q.Periods != 8 || q.Mode != "first_time" || q.Period != "week" {
					t.Errorf("query = %+v", q)
				}
			}},
		{"active_users", `{"title":"Actives","range":"30d","events":[],"filters":[],"compare":true}`, "active", nil},
		{"flows", `{"title":"After sign-up","range":"7d","event":"signup","direction":"","depth":9,"within":"","filters":[]}`,
			"flows", func(t *testing.T, q queryRequest, r savedReport) {
				if q.Depth != 3 || q.Direction != "after" || q.Within != "session" {
					t.Errorf("query = %+v", q)
				}
			}},
		{"experiment", `{"title":"Paywall","range":"30d","exposure_event":"paywall_view","variant_by":"props.variant","conversion_event":"purchase","window_days":7,"control":"","filters":[]}`,
			"experiment", func(t *testing.T, q queryRequest, r savedReport) {
				if q.WindowDays != 7 || q.VariantBy != "props.variant" {
					t.Errorf("query = %+v", q)
				}
			}},
	}
	for _, c := range cases {
		rep, title, _, err := savedFromTool(c.tool, json.RawMessage(c.input))
		if err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		if title == "" {
			t.Errorf("%s: no title", c.tool)
		}
		raw, _ := json.Marshal(rep)
		q, r, err := reportRequest(raw)
		if err != nil || q.Type != c.wantType {
			t.Fatalf("%s: reportRequest = %+v, %v", c.tool, q, err)
		}
		if _, _, err := resolveRange(r.Range, time.Now(), time.UTC); err != nil {
			t.Errorf("%s: range %q: %v", c.tool, r.Range, err)
		}
		if c.check != nil {
			c.check(t, q, r)
		}
	}
	for tool, input := range map[string]string{
		"trends": `{"metrics":[]}`,
		"funnel": `{"steps":["only one"]}`,
		"flows":  `{"event":""}`,
	} {
		if _, _, _, err := savedFromTool(tool, json.RawMessage(input)); err == nil {
			t.Errorf("%s %s: want an error", tool, input)
		}
	}
	if _, _, events, _ := savedFromTool("funnel", json.RawMessage(`{"steps":["a","b","c"]}`)); !slices.Equal(events, []string{"a", "b", "c"}) {
		t.Errorf("events = %v", events)
	}
}

func TestCompactResult(t *testing.T) {
	points := make([]map[string]any, 400)
	for i := range points {
		points[i] = map[string]any{"bucket": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.RFC3339), "value": 1.0 / 3}
	}
	c := compactResult(map[string]any{"series": []any{map[string]any{"name": "signup", "total": 12345.0, "points": points}}})
	b, _ := json.Marshal(c)
	if len(b) > askResultMaxJSON {
		t.Errorf("compacted result is %d bytes", len(b))
	}
	s := string(b)
	if !strings.Contains(s, "more items") || !strings.Contains(s, `"total":12345`) || !strings.Contains(s, "0.3333") || strings.Contains(s, "0.33333") {
		t.Errorf("compacted = %.300s", s)
	}
}
