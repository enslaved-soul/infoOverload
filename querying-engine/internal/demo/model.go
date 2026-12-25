// Package demo builds the "Demo" project: a simulated product with realistic behaviour, so a fresh install (and
// the public demo) has something meaningful to explore.
//
// The simulation is deterministic. A user's profile comes from a random stream seeded by their index, and what
// they do on a given day from a stream seeded by (index, day). Generating any time window therefore always
// produces the same events with the same ids, which lets the demo be topped up repeatedly without duplicates.
package demo

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"
)

// Event is one generated event, in the shape of the events table.
type Event struct {
	ID, Type, Name                   string
	TS                               time.Time
	UserID, AnonID, SessionID        string
	Platform, AppVersion, OS, Device string
	Props                            string            // JSON
	Groups                           map[string]string // the groups the event counts toward, or nil
}

// Model describes the simulated product. Launch is the first day of activity; every user joins on or after it.
type Model struct {
	Launch      time.Time // midnight UTC
	NewPerDay   float64   // people seen for the first time per day, at launch
	Growth      float64   // relative daily growth of new visitors
	SignupRate  float64   // share of visitors who ever create an account
	CheckoutP   float64   // chance a signed-in session starts a checkout
	PurchaseP   float64   // chance a checkout ends in a purchase
	LookbackMax int       // users older than this many days are ignored (all but the most loyal have churned)
}

// DefaultModel is tuned for a small server: a few thousand events a day, with stickiness and retention in the
// range of a typical consumer app (see TestShape for the current numbers).
func DefaultModel(launch time.Time) Model {
	return Model{
		Launch:      launch.UTC().Truncate(24 * time.Hour),
		NewPerDay:   160,
		Growth:      0.006,
		SignupRate:  0.42,
		CheckoutP:   0.07,
		PurchaseP:   0.45,
		LookbackMax: 400,
	}
}

const day = 24 * time.Hour

func (m Model) dayIndex(t time.Time) int { return int(math.Floor(t.Sub(m.Launch).Hours() / 24)) }
func (m Model) dayStart(d int) time.Time { return m.Launch.Add(time.Duration(d) * day) }

func weekdayFactor(t time.Time) float64 {
	if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return 0.7
	}
	return 1
}

// newUsers is how many people first show up on day d.
func (m Model) newUsers(d int) int {
	return int(math.Round(m.NewPerDay * (1 + m.Growth*float64(d)) * weekdayFactor(m.dayStart(d))))
}

// cumulative returns the first user index of each day 0..n (cum[d] .. cum[d+1]-1 joined on day d).
func (m Model) cumulative(n int) []int {
	cum := make([]int, n+2)
	for d := 0; d <= n; d++ {
		cum[d+1] = cum[d] + m.newUsers(d)
	}
	return cum
}

// diurnal draws a time of day (seconds) with more activity in the daytime (UTC 06-20) than at night.
func diurnal(r *rand.Rand) float64 {
	for {
		s := r.Float64() * 86400
		h := s / 3600
		w := 0.2 + 0.8*math.Max(0, math.Sin((h-5)/16*math.Pi))
		if r.Float64() < w {
			return s
		}
	}
}

type profile struct {
	idx                       int
	joinDay                   int
	joinAt                    time.Time
	signs                     bool
	signupAt                  time.Time
	platform, os, device, ver string
	tau, base, floor          float64 // activity on day `age`: base*exp(-age/tau) + floor
	plan, country             string
	source                    touch  // where a web visitor first came from
	variant                   string // their arm of the "annual_discount" paywall test
	company                   string // the company account they belong to once signed up ("co_<n>"), or ""
}

// touch is where a web visit came from, as the web SDK reports it (utm tags and referring domain).
type touch struct{ source, medium, campaign, domain string }

// sources are first visits' origins, with weights.
var sources = []struct {
	t      touch
	weight float64
}{
	{touch{"", "", "", "google.com"}, 0.32},
	{touch{"", "", "", "direct"}, 0.24},
	{touch{"google", "cpc", "winter_sale", "google.com"}, 0.12},
	{touch{"newsletter", "email", "december_digest", "mail.google.com"}, 0.1},
	{touch{"", "", "", "news.ycombinator.com"}, 0.08},
	{touch{"twitter", "social", "launch_week", "t.co"}, 0.08},
	{touch{"", "", "", "producthunt.com"}, 0.06},
}

// props is the JSON fragment the web SDK adds to a visit's events: this visit's source and the first one's.
func (t touch) props(first touch) string {
	var b []byte
	add := func(k, v string) {
		if v == "" {
			return
		}
		if len(b) > 0 {
			b = append(b, ',')
		}
		b = fmt.Appendf(b, "%q:%q", k, v)
	}
	add("utm_source", t.source)
	add("utm_medium", t.medium)
	add("utm_campaign", t.campaign)
	add("referring_domain", t.domain)
	add("initial_utm_source", first.source)
	add("initial_utm_medium", first.medium)
	add("initial_utm_campaign", first.campaign)
	add("initial_referring_domain", first.domain)
	return string(b)
}

var (
	platforms = []struct {
		name, os, device string
		weight           float64
	}{
		{"web", "macOS 15", "Desktop", 0.5}, {"ios", "iOS 18", "iPhone 15", 0.28}, {"android", "Android 15", "Pixel 8", 0.22},
	}
	versions = []string{"2.3.0", "2.4.0", "2.4.1", "2.5.0"}
	plans    = []struct {
		name   string
		weight float64
	}{{"free", 0.6}, {"pro", 0.3}, {"team", 0.08}, {"enterprise", 0.02}}
	countries = []struct {
		name   string
		weight float64
	}{{"India", 0.3}, {"United States", 0.25}, {"Germany", 0.1}, {"United Kingdom", 0.1}, {"Brazil", 0.08}, {"Japan", 0.07}, {"Canada", 0.05}, {"Australia", 0.05}}
	paths   = []string{"/", "/pricing", "/docs", "/blog", "/changelog", "/integrations"}
	screens = []string{"Home", "Search", "Library", "Profile", "Settings", "Notifications"}
	buttons = []string{"share", "save", "export", "invite", "filter", "help"}
)

func (m Model) profile(idx, joinDay int) profile {
	r := rand.New(rand.NewPCG(uint64(idx), 0x9e3779b97f4a7c15))
	p := profile{idx: idx, joinDay: joinDay}
	p.joinAt = m.dayStart(joinDay).Add(time.Duration(diurnal(r)) * time.Second)

	x := r.Float64()
	for _, pl := range platforms {
		if x -= pl.weight; x <= 0 {
			p.platform, p.os, p.device = pl.name, pl.os, pl.device
			break
		}
	}
	if p.platform == "" {
		p.platform, p.os, p.device = platforms[0].name, platforms[0].os, platforms[0].device
	}
	p.ver = versions[r.IntN(len(versions))]

	if p.signs = r.Float64() < m.SignupRate; p.signs {
		// Most people sign up in their first visit or day; a long tail takes up to a week.
		delay := math.Min(r.ExpFloat64()*0.9, 7) * float64(day)
		p.signupAt = p.joinAt.Add(time.Duration(delay)).Add(2 * time.Minute).Truncate(time.Millisecond) // as stored
	}
	// Engagement: most people drift away within a couple of weeks; about 1 in 11 become regulars.
	p.tau = math.Exp(math.Log(3.5) + 0.8*r.NormFloat64())
	p.base = 0.35 + 0.35*r.Float64()
	if r.Float64() < 0.09 {
		p.floor = 0.2 + 0.25*r.Float64()
	} else {
		p.floor = 0.004
	}
	x = r.Float64()
	for _, pl := range plans {
		if x -= pl.weight; x <= 0 {
			p.plan = pl.name
			break
		}
	}
	if p.plan == "" {
		p.plan = "free"
	}
	// Drawn last, so adding it left every earlier draw (and therefore the rest of the simulation) unchanged.
	p.country = countries[0].name
	x = r.Float64()
	for _, c := range countries {
		if x -= c.weight; x <= 0 {
			p.country = c.name
			break
		}
	}
	// Sources and the test arm came later still, from their own random stream, for the same reason.
	a := rand.New(rand.NewPCG(uint64(idx), 0x51ed270b8a6f3c21))
	p.source = sources[0].t
	x = a.Float64()
	for _, src := range sources {
		if x -= src.weight; x <= 0 {
			p.source = src.t
			break
		}
	}
	p.variant = "control"
	if idx%2 == 1 {
		p.variant = "annual_discount"
	}
	// Company accounts came last, from their own stream again. Team and enterprise users all belong to one, and
	// some pro users. About ten companies start each week, and their people join that same week.
	c := rand.New(rand.NewPCG(uint64(idx), 0x2545f4914f6cdd1d))
	if p.signs && (p.plan == "team" || p.plan == "enterprise" || (p.plan == "pro" && c.Float64() < 0.3)) {
		p.company = fmt.Sprintf("co_%d", joinDay/7*10+c.IntN(10))
	}
	return p
}

var (
	companyWords = []string{"Amber", "Basalt", "Cedar", "Delta", "Ember", "Fjord", "Granite", "Harbor", "Indigo", "Juniper",
		"Kestrel", "Lumen", "Meridian", "Nimbus", "Orchard", "Pioneer", "Quartz", "Ridge", "Summit", "Tidal"}
	companyKinds = []string{"Labs", "Systems", "Health", "Logistics", "Studio", "Analytics", "Foods", "Robotics"}
	industries   = []string{"SaaS", "Healthcare", "Logistics", "Media", "Retail", "Fintech", "Education", "Manufacturing"}
)

// companyTraits is what the app passes to group("company", key, traits): the same for every member.
func companyTraits(key string) string {
	var n int
	fmt.Sscanf(key, "co_%d", &n)
	r := rand.New(rand.NewPCG(uint64(n), 0x7f4a7c159e3779b9))
	plan := "team"
	if r.Float64() < 0.3 {
		plan = "enterprise"
	}
	name := companyWords[r.IntN(len(companyWords))] + " " + companyKinds[r.IntN(len(companyKinds))]
	employees := 10 + r.IntN(190)
	if plan == "enterprise" {
		employees = 500 + r.IntN(4500)
	}
	return fmt.Sprintf(`{"name":%q,"plan":%q,"industry":%q,"employees":%d}`, name, plan, industries[r.IntN(len(industries))], employees)
}

// Generate emits, in no particular order, every event with from < ts <= to.
func (m Model) Generate(from, to time.Time, emit func(Event)) {
	if !to.After(from) {
		return
	}
	first, last := max(m.dayIndex(from), 0), m.dayIndex(to)
	if last < 0 {
		return
	}
	cum := m.cumulative(last)
	for d := first; d <= last; d++ {
		lo := max(d-m.LookbackMax, 0)
		for jd := lo; jd <= d; jd++ {
			for idx := cum[jd]; idx < cum[jd+1]; idx++ {
				p := m.profile(idx, jd)
				m.userDay(p, d, from, to, emit)
			}
		}
	}
}

type out struct {
	p        profile
	extra    string // JSON fragment added to this visit's events (its source), or ""
	from, to time.Time
	emit     func(Event)
	seq      int
	day      int
}

func (o *out) add(ts time.Time, typ, name, session string, props string) {
	o.seq++
	// As ClickHouse stores it. The live demo continues after the newest stored time, so an event kept finer than
	// that would be emitted again by the next top-up.
	ts = ts.Truncate(time.Millisecond)
	if !ts.After(o.from) || ts.After(o.to) {
		return // outside the requested window; ids stay stable because seq still advances
	}
	user := ""
	var groups map[string]string
	if o.p.signs && !ts.Before(o.p.signupAt) {
		user = fmt.Sprintf("user_%d", o.p.idx)
		if o.p.company != "" {
			groups = map[string]string{"company": o.p.company}
		}
	}
	if o.extra != "" && typ != "identify" && typ != "group" {
		if props == "{}" || props == "" {
			props = "{" + o.extra + "}"
		} else {
			props = props[:len(props)-1] + "," + o.extra + "}"
		}
	}
	o.emit(Event{
		ID: fmt.Sprintf("demo-%d-%d-%d", o.p.idx, o.day, o.seq), Type: typ, Name: name, TS: ts,
		UserID: user, AnonID: fmt.Sprintf("anon_%d", o.p.idx), SessionID: session,
		Platform: o.p.platform, AppVersion: o.p.ver, OS: o.p.os, Device: o.p.device, Props: props, Groups: groups,
	})
}

// userDay simulates one person on one day.
func (m Model) userDay(p profile, d int, from, to time.Time, emit func(Event)) {
	age := d - p.joinDay
	r := rand.New(rand.NewPCG(uint64(p.idx), uint64(d)<<1|1))
	dayStart := m.dayStart(d)
	signupToday := p.signs && m.dayIndex(p.signupAt) == d
	// The day someone signs up they are active by definition; on other days, activity fades with account age.
	roll := r.Float64()
	if age > 0 && !signupToday && roll >= (p.base*math.Exp(-float64(age)/p.tau)+p.floor)*weekdayFactor(dayStart) {
		return
	}
	o := &out{p: p, from: from, to: to, emit: emit, day: d}

	// Session start times for the day; the join day starts with the first visit.
	n := 1
	if x := r.Float64(); x < 0.12 {
		n = 3
	} else if x < 0.4 {
		n = 2
	}
	starts := make([]time.Time, 0, n+1)
	for i := 0; i < n; i++ {
		t := dayStart.Add(time.Duration(diurnal(r)) * time.Second)
		if age == 0 && t.Before(p.joinAt) {
			t = p.joinAt.Add(time.Duration(r.IntN(3600)) * time.Second)
		}
		starts = append(starts, t)
	}
	if age == 0 {
		starts[0] = p.joinAt
	}

	for i, start := range starts {
		m.session(o, r, start, fmt.Sprintf("s_%d_%d_%d", p.idx, d, i))
	}
	if signupToday {
		// Sign-up is its own short visit: the sign-up page, then the account is created (and identify() runs).
		s := fmt.Sprintf("s_%d_%d_signup", p.idx, d)
		page, pageType := "page_view", "page"
		props := `{"path":"/signup"}`
		if p.platform != "web" {
			page, pageType, props = "screen_view", "screen", `{"screen_name":"Signup"}`
		} else {
			o.extra = touch{}.props(p.source) // reached from within the site: only the first-visit source
			defer func() { o.extra = "" }()
		}
		o.add(p.signupAt.Add(-time.Duration(60+r.IntN(180))*time.Second), pageType, page, s, props)
		method := []string{"email", "google", "apple"}[r.IntN(3)]
		o.add(p.signupAt, "track", "signup", s, fmt.Sprintf(`{"plan":%q,"method":%q}`, p.plan, method))
		// What the app passes to identify(userId, traits): the keys are the app's choice.
		o.add(p.signupAt.Add(time.Second), "identify", "identify", s,
			fmt.Sprintf(`{"plan":%q,"country":%q,"signup_method":%q}`, p.plan, p.country, method))
		if p.company != "" {
			// Then group("company", key, traits): every member's app sends the company's traits.
			o.add(p.signupAt.Add(2*time.Second), "group", "$group", s, companyTraits(p.company))
		}
	}
}

// session simulates one visit: an opening event, some browsing, and (for signed-in people) maybe a checkout.
func (m Model) session(o *out, r *rand.Rand, t time.Time, id string) {
	p := o.p
	if p.platform == "web" {
		// The first visit comes from the person's source; later ones mostly come back directly.
		visit := p.source
		if !t.Equal(p.joinAt) {
			a := rand.New(rand.NewPCG(uint64(p.idx), uint64(t.UnixNano())))
			if a.Float64() < 0.55 {
				visit = touch{domain: "direct"}
			}
		}
		o.extra = visit.props(p.source)
		defer func() { o.extra = "" }()
	}
	if p.platform == "web" {
		o.add(t, "page", "page_view", id, fmt.Sprintf(`{"path":%q}`, paths[r.IntN(len(paths))]))
	} else {
		o.add(t, "track", "app_opened", id, fmt.Sprintf(`{"from_background":%t}`, r.Float64() < 0.6))
	}
	for k := 2 + r.IntN(6); k > 0; k-- {
		t = t.Add(time.Duration(20+r.IntN(150)) * time.Second)
		switch x := r.Float64(); {
		case x < 0.42:
			if p.platform == "web" {
				o.add(t, "page", "page_view", id, fmt.Sprintf(`{"path":%q}`, paths[r.IntN(len(paths))]))
			} else {
				o.add(t, "screen", "screen_view", id, fmt.Sprintf(`{"screen_name":%q}`, screens[r.IntN(len(screens))]))
			}
		case x < 0.82:
			o.add(t, "track", "button_clicked", id, fmt.Sprintf(`{"button":%q}`, buttons[r.IntN(len(buttons))]))
		default:
			o.add(t, "track", "search", id, fmt.Sprintf(`{"query_length":%d,"results":%d}`, 1+r.IntN(30), r.IntN(120)))
		}
	}
	// Only signed-in people can check out. Paid plans buy more often.
	if !p.signs || t.Before(p.signupAt) {
		return
	}
	pCheckout := m.CheckoutP
	if p.plan != "free" {
		pCheckout *= 1.8
	}
	if r.Float64() >= pCheckout {
		return
	}
	items := 1 + r.IntN(5)
	value := math.Round((8+r.Float64()*140)*float64(items)*100) / 100
	t = t.Add(time.Duration(30+r.IntN(240)) * time.Second)
	// An A/B test on the paywall: half see an annual-plan discount, which converts about 30% better.
	o.add(t.Add(-5*time.Second), "track", "paywall_view", id, fmt.Sprintf(`{"experiment":"annual_discount","variant":%q}`, p.variant))
	o.add(t, "track", "checkout_started", id, fmt.Sprintf(`{"items":%d,"value":%.2f}`, items, value))
	purchaseP := m.PurchaseP
	if p.variant == "annual_discount" {
		purchaseP = math.Min(1, purchaseP*1.3)
	}
	if r.Float64() < purchaseP {
		t = t.Add(time.Duration(60+r.IntN(540)) * time.Second)
		currency := []string{"USD", "EUR", "INR"}[r.IntN(3)]
		o.add(t, "track", "purchase", id, fmt.Sprintf(`{"amount":%.2f,"currency":%q,"plan":%q}`, value, currency, p.plan))
	}
}
