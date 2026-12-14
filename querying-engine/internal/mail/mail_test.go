package mail

import (
	"io"
	"mime"
	"mime/multipart"
	netmail "net/mail"
	"strings"
	"testing"
	"time"
)

func TestBuildMultipartAndHeaders(t *testing.T) {
	from, _ := netmail.ParseAddress("infoOverload <analytics@example.com>")
	raw, err := Build(from, Message{
		To: "ada@example.com", Subject: "Ünïcode subject\r\nBcc: evil@example.com",
		Text: "Hello Ada,\nline two with a long line " + strings.Repeat("x", 120), HTML: "<p>Hello <b>Ada</b></p>",
	}, time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := netmail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Error("a line break in the subject must not create a header")
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if !strings.HasPrefix(subject, "Ünïcode subject") {
		t.Errorf("subject = %q", subject)
	}
	if msg.Header.Get("To") != "ada@example.com" || msg.Header.Get("Message-Id") == "" || msg.Header.Get("Auto-Submitted") != "auto-generated" {
		t.Errorf("headers = %v", msg.Header)
	}
	_, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	r := multipart.NewReader(msg.Body, params["boundary"])
	var parts []string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(p) // the multipart reader decodes quoted-printable
		parts = append(parts, p.Header.Get("Content-Type")+"|"+string(body))
	}
	if len(parts) != 2 || !strings.Contains(parts[0], "text/plain") || !strings.Contains(parts[0], "Hello Ada,\r\nline two") ||
		!strings.Contains(parts[1], "<p>Hello <b>Ada</b></p>") {
		t.Errorf("parts = %q", parts)
	}
}

func TestValidAddressAndConfig(t *testing.T) {
	for s, ok := range map[string]bool{"ada@example.com": true, "Ada <ada@example.com>": false, "no-at": false, "a@b.co\r\nBcc: x@y": false, "": false} {
		if ValidAddress(s) != ok {
			t.Errorf("ValidAddress(%q) != %v", s, ok)
		}
	}
	if err := (Config{Host: "smtp.example.com", Port: 587, From: "a@example.com", TLS: "starttls"}).Validate(); err != nil {
		t.Error(err)
	}
	if err := (Config{Host: "smtp.example.com", Port: 587, From: "a@example.com", TLS: "ssl"}).Validate(); err == nil {
		t.Error("SMTP_TLS=ssl should be refused")
	}
	if (Config{}).Enabled() {
		t.Error("an empty config is not enabled")
	}
}
