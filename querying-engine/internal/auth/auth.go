// Package auth holds the building blocks of dashboard sign-in: password hashing (argon2id), random session and
// invite tokens (only their SHA-256 is stored), and the signed, stateless read-only tokens of the public demo.
//
//	viewer token: v.<project>.<exp>.<sig>   (HMAC-SHA256, bound to one project)
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// ---- passwords ----

// argon2id parameters: OWASP's minimum recommendation (19 MiB, 2 passes, 1 lane). About 25 ms per check here.
const (
	argonMemory  = 19 * 1024
	argonTime    = 2
	argonThreads = 1
	argonKeyLen  = 32
)

const MinPasswordLen = 10

// HashPassword returns a PHC-format argon2id hash: $argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// CheckPassword compares a password with a hash from HashPassword, in constant time.
func CheckPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || m > 1<<20 || t == 0 || t > 10 || p == 0 {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err1 := b64.DecodeString(parts[4])
	want, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// CheckPasswordPolicy enforces a minimum length (long passphrases beat complexity rules).
func CheckPasswordPolicy(password string) error {
	if len([]rune(password)) < MinPasswordLen {
		return fmt.Errorf("use at least %d characters", MinPasswordLen)
	}
	if len(password) > 256 {
		return errors.New("use at most 256 characters")
	}
	return nil
}

// DummyCheck spends about as long as a real password check, so a sign-in for an unknown email takes the same time.
func DummyCheck(password string) {
	argon2.IDKey([]byte(password), []byte("0123456789abcdef"), argonTime, argonMemory, argonThreads, argonKeyLen)
}

// ---- tokens ----

// NewToken returns a random token for a cookie or link, and the hash to store for it.
func NewToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token), nil
}

// HashToken is how tokens are stored and looked up.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewID returns a short random id with a prefix, e.g. u_3f9a1c2b7e.
func NewID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// SameSecret compares two secrets (e.g. the setup code) in constant time.
func SameSecret(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ---- demo viewer tokens ----

// Signer issues and checks the public demo's read-only tokens. They need no storage: any replica can check one.
type Signer struct{ secret []byte }

// NewSigner signs with secret (ADMIN_SECRET). Without one it uses a random key for this process: demo
// links then last until a restart and don't work across replicas. It is never derived from a password,
// because anyone can get a signed demo token and could then guess that password offline.
func NewSigner(secret string) *Signer {
	if secret == "" {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic(err)
		}
		return &Signer{secret: key}
	}
	return &Signer{secret: []byte(secret)}
}

// IssueViewer returns a read-only token bound to one project.
func (s *Signer) IssueViewer(project string, ttl time.Duration) string {
	msg := "v." + project + "." + strconv.FormatInt(time.Now().Add(ttl).Unix(), 10)
	return msg + "." + s.sign(msg)
}

// Viewer returns the project a valid, unexpired viewer token is bound to.
func (s *Signer) Viewer(token string) (string, bool) {
	rest, ok := strings.CutPrefix(token, "v.")
	if !ok {
		return "", false
	}
	i := strings.LastIndex(rest, ".")
	if i < 0 {
		return "", false
	}
	body, sig := rest[:i], rest[i+1:]
	if !hmac.Equal([]byte(sig), []byte(s.sign("v."+body))) {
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

func (s *Signer) sign(msg string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}
