package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// Notifier posts alert messages. Webhook URLs are typed in by people, and the request is made from inside the
// server's network, so by default only public HTTPS addresses are allowed: no loopback, private, link-local
// (cloud metadata at 169.254.169.254), carrier-grade NAT or multicast addresses, checked on the IP actually
// dialled (so a hostname that resolves to an internal address is refused too), and no redirects.
type Notifier struct {
	// AllowPrivate permits plain HTTP and internal addresses (ALERT_WEBHOOK_ALLOW_PRIVATE=1, for a webhook
	// receiver on your own network).
	AllowPrivate bool
	client       *http.Client
}

func NewNotifier(allowPrivate bool) *Notifier {
	n := &Notifier{AllowPrivate: allowPrivate}
	n.client = GuardedClient(allowPrivate, 10*time.Second)
	n.client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("webhook redirects are not followed") }
	return n
}

var errBlocked = errors.New("webhook address is not public")

// GuardedClient is an HTTP client for addresses people type in: unless allowPrivate, it refuses to connect to
// anything but public internet addresses (checked on the IP actually dialled, so DNS can't point it inward),
// uses no proxy and follows no redirects. timeout 0 leaves the deadline to the request's context.
func GuardedClient(allowPrivate bool, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: dialControl(allowPrivate)}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil, // a proxy would dial for us and skip the address check
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 3 * time.Minute,
			MaxIdleConns:          8,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects are not followed") },
	}
}

// dialControl refuses connections to non-public IPs (unless allowPrivate).
func dialControl(allowPrivate bool) func(string, string, syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return errBlocked
		}
		if !PublicAddr(ap.Addr()) {
			return fmt.Errorf("%w (%s)", errBlocked, ap.Addr())
		}
		return nil
	}
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PublicAddr reports whether an IP is a normal internet address.
func PublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() &&
		!cgnat.Contains(a) && !(a.Is4() && a.As4()[0] == 0)
}

// CheckURL validates a webhook URL before it is saved.
func (n *Notifier) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || len(raw) > 2000 {
		return errors.New("enter a full webhook URL, e.g. https://hooks.slack.com/services/…")
	}
	if u.User != nil {
		return errors.New("put credentials in the URL path or query, not before the host")
	}
	if u.Scheme != "https" && !(n.AllowPrivate && u.Scheme == "http") {
		return errors.New("webhook URLs must use https")
	}
	if !n.AllowPrivate {
		if a, err := netip.ParseAddr(u.Hostname()); err == nil && !PublicAddr(a) {
			return errBlocked
		}
		if h := u.Hostname(); h == "localhost" || len(h) > 6 && h[len(h)-6:] == ".local" || len(h) > 9 && h[len(h)-9:] == ".internal" {
			return errBlocked
		}
	}
	return nil
}

// Message is what an alert sends. `text` makes it a Slack (and Mattermost, Google Chat) message as is; the
// `alert` object is there for anything else reading the webhook.
type Message struct {
	Text  string  `json:"text"`
	Alert Payload `json:"alert"`
}

type Payload struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Project   string    `json:"project"`
	State     string    `json:"state"` // firing | resolved | test
	Condition string    `json:"condition"`
	Value     float64   `json:"value"`
	Baseline  *float64  `json:"baseline,omitempty"`
	Threshold float64   `json:"threshold"`
	From      time.Time `json:"window_start"`
	To        time.Time `json:"window_end"`
	URL       string    `json:"url,omitempty"`
}

// Send posts a message; any 2xx answer is success.
func (n *Notifier) Send(ctx context.Context, webhook string, m Message) error {
	return n.SendJSON(ctx, webhook, m)
}

// SendJSON posts any JSON body (digests use their own shape) with the same address checks.
func (n *Notifier) SendJSON(ctx context.Context, webhook string, m any) error {
	if err := n.CheckURL(webhook); err != nil {
		return err
	}
	body, _ := json.Marshal(m)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "infoOverload-alerts/1")
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("webhook answered %s", resp.Status)
	}
	return nil
}
