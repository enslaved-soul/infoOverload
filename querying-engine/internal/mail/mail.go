// Package mail sends email over SMTP: invites, password resets, alerts and digests. Messages are queued in
// Postgres (meta.EnqueueEmail) and sent by a background loop, so a slow or briefly unreachable mail server never
// holds up a request, and failures are retried.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Config is the SMTP server (SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD, SMTP_FROM, SMTP_TLS).
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string // "infoOverload <analytics@example.com>" or a bare address
	// TLS: "starttls" (port 587, the default), "tls" (implicit TLS, port 465) or "none" (a local relay or test
	// server only: the password would travel in the clear).
	TLS string
}

// Enabled reports whether email is configured.
func (c Config) Enabled() bool { return c.Host != "" && c.From != "" }

// Validate checks the configuration at start-up.
func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	if _, err := mail.ParseAddress(c.From); err != nil {
		return fmt.Errorf("SMTP_FROM: %v", err)
	}
	if c.Port <= 0 || c.Port > 65535 {
		return errors.New("SMTP_PORT must be a port number")
	}
	switch c.TLS {
	case "starttls", "tls", "none":
	default:
		return errors.New("SMTP_TLS must be starttls, tls or none")
	}
	return nil
}

// Message is one email to one recipient. Text is required; HTML is optional (sent as an alternative).
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// ValidAddress reports whether s is a single plain email address (no display name), as recipients are stored.
func ValidAddress(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254 && !strings.ContainsAny(s, "\r\n")
}

// Send delivers one message. The context bounds the whole exchange.
func Send(ctx context.Context, c Config, m Message) error {
	if !c.Enabled() {
		return errors.New("email is not configured (SMTP_HOST, SMTP_FROM)")
	}
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return fmt.Errorf("SMTP_FROM: %w", err)
	}
	if !ValidAddress(m.To) {
		return fmt.Errorf("invalid recipient %q", m.To)
	}
	body, err := Build(from, m, time.Now())
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(30 * time.Second)
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if c.TLS == "tls" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", addr, err)
	}
	_ = conn.SetDeadline(deadline)
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("SMTP greeting: %w", err)
	}
	defer client.Close()
	if err := client.Hello("localhost"); err != nil {
		return err
	}
	if c.TLS == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("the mail server doesn't offer STARTTLS (set SMTP_TLS=tls for port 465, or none for a local relay)")
		}
		if err := client.StartTLS(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if c.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("the mail server doesn't accept a login, but SMTP_USERNAME is set")
		}
		// PlainAuth refuses to send the password without TLS, except to localhost.
		if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return fmt.Errorf("SMTP login: %w", err)
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return fmt.Errorf("MAIL FROM: %w", err)
	}
	if err := client.Rcpt(m.To); err != nil {
		return fmt.Errorf("RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("DATA: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("sending: %w", err)
	}
	return client.Quit()
}

// Build renders the message: headers (encoded, no line breaks from user input) and a quoted-printable text body,
// with an HTML alternative when there is one.
func Build(from *mail.Address, m Message, now time.Time) ([]byte, error) {
	clean := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	var b bytes.Buffer
	host := "infooverload"
	if at := strings.LastIndex(from.Address, "@"); at >= 0 {
		host = from.Address[at+1:]
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", clean(m.To))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", clean(m.Subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", hex.EncodeToString(id), host)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Auto-Submitted: auto-generated\r\n")
	if m.HTML == "" {
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		return b.Bytes(), writeQP(&b, m.Text)
	}
	boundary := "io-" + base64.RawURLEncoding.EncodeToString(id)
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
	for _, part := range []struct{ typ, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", boundary, part.typ)
		if err := writeQP(&b, part.body); err != nil {
			return nil, err
		}
		b.WriteString("\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
}

func writeQP(b *bytes.Buffer, s string) error {
	w := quotedprintable.NewWriter(b)
	if _, err := w.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n"))); err != nil {
		return err
	}
	return w.Close()
}
