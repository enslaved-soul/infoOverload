// Package auth implements the single-admin login used by the dashboard.
// Tokens are stateless (expiry + HMAC) so any query replica can verify them.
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
