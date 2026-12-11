// Package auth implements the single-admin login used by the dashboard, plus read-only viewer tokens for the public demo.
// Tokens are stateless (expiry + HMAC) so any query replica can verify them.
//
//	admin:  <exp>.<sig>
//	viewer: v.<project>.<exp>.<sig>   (bound to one project, can never be mistaken for an admin token)
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

type Admin struct {
	password string
	secret   []byte
}

// New derives the signing secret from the admin password unless secret is set.
func New(password, secret string) *Admin {
	if secret == "" {
		sum := sha256.Sum256([]byte("infooverload-admin-token:" + password))
		return &Admin{password: password, secret: sum[:]}
	}
	return &Admin{password: password, secret: []byte(secret)}
}

func (a *Admin) CheckPassword(p string) bool {
	return subtle.ConstantTimeCompare([]byte(p), []byte(a.password)) == 1
}

func (a *Admin) Issue(ttl time.Duration) string {
	exp := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	return exp + "." + a.sign(exp)
}

// IssueViewer returns a read-only token bound to one project.
func (a *Admin) IssueViewer(project string, ttl time.Duration) string {
	msg := "v." + project + "." + strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	return msg + "." + a.sign(msg)
}

// Viewer returns the project a valid, unexpired viewer token is bound to.
func (a *Admin) Viewer(token string) (string, bool) {
	rest, ok := strings.CutPrefix(token, "v.")
	if !ok {
		return "", false
	}
	i := strings.LastIndex(rest, ".")
	if i < 0 {
		return "", false
	}
	body, sig := rest[:i], rest[i+1:]
	if !hmac.Equal([]byte(sig), []byte(a.sign("v."+body))) {
		return "", false
	}
	j := strings.LastIndex(body, ".")
	if j <= 0 {
		return "", false
	}
	project, exp := body[:j], body[j+1:]
	ts, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() >= ts {
		return "", false
	}
	return project, true
}

// Verify reports whether token is a valid admin token. Viewer tokens never pass.
func (a *Admin) Verify(token string) bool {
	exp, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	if !hmac.Equal([]byte(sig), []byte(a.sign(exp))) {
		return false
	}
	ts, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && time.Now().Unix() < ts
}

func (a *Admin) sign(msg string) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}
