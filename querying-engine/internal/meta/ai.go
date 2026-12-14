package meta

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AI connections: the provider accounts (and their API keys) that answer plain-language questions. Keys are
// encrypted at rest with AES-256-GCM and never leave the server: the dashboard only ever sees a hint.

// ErrNoSecret means the server has no secret to encrypt keys with (SECRETS_KEY / ADMIN_SECRET unset).
var ErrNoSecret = errors.New("the server has no secret to encrypt API keys with: set SECRETS_KEY (or ADMIN_SECRET) and restart")

// ErrKeyUnreadable means a stored key can't be decrypted, usually because the secret changed since it was saved.
var ErrKeyUnreadable = errors.New("the stored API key can't be decrypted (the server's SECRETS_KEY or ADMIN_SECRET changed); enter the key again")

// WithSecret sets the secret API keys are encrypted with. Any string works; it is stretched with SHA-256.
func (s *Store) WithSecret(secret string) *Store {
	if secret != "" {
		k := sha256.Sum256([]byte("infooverload/ai-keys/v1:" + secret))
		s.secret = k[:]
	}
	return s
}

func (s *Store) seal(plain string) ([]byte, error) {
	if s.secret == nil {
		return nil, ErrNoSecret
	}
	block, err := aes.NewCipher(s.secret)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, []byte(plain), nil), nil
}

func (s *Store) open(sealed []byte) (string, error) {
	if s.secret == nil {
		return "", ErrNoSecret
	}
	block, err := aes.NewCipher(s.secret)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(sealed) < gcm.NonceSize() {
		return "", ErrKeyUnreadable
	}
	plain, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
	if err != nil {
		return "", ErrKeyUnreadable
	}
	return string(plain), nil
}

// KeyHint is how a key is shown: its first few characters (the provider's prefix) and its last four.
func KeyHint(key string) string {
	if len(key) < 12 {
		return "…" + key[max(0, len(key)-2):]
	}
	return key[:min(7, len(key)/4)] + "…" + key[len(key)-4:]
}

type AIConnection struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Provider     string    `json:"provider"` // anthropic | openai (any OpenAI-compatible endpoint)
	Model        string    `json:"model"`
	BaseURL      string    `json:"base_url"`
	HasKey       bool      `json:"has_key"`
	KeyHint      string    `json:"key_hint"`
	ShareResults bool      `json:"share_results"`
	IsDefault    bool      `json:"is_default"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// Usage over the last 30 days.
	Questions    int   `json:"questions_30d"`
	InputTokens  int64 `json:"input_tokens_30d"`
	OutputTokens int64 `json:"output_tokens_30d"`

	key []byte // sealed
}

const aiCols = `c.id, c.name, c.provider, c.model, c.base_url, c.key_ciphertext, c.key_hint, c.share_results, c.is_default, c.created_at, c.updated_at,
	COALESCE((SELECT count(*) FROM ai_usage u WHERE u.connection_id = c.id AND u.created_at > now() - interval '30 days'), 0),
	COALESCE((SELECT sum(input_tokens) FROM ai_usage u WHERE u.connection_id = c.id AND u.created_at > now() - interval '30 days'), 0),
	COALESCE((SELECT sum(output_tokens) FROM ai_usage u WHERE u.connection_id = c.id AND u.created_at > now() - interval '30 days'), 0)`

func scanAI(row pgx.Row) (AIConnection, error) {
	var c AIConnection
	err := row.Scan(&c.ID, &c.Name, &c.Provider, &c.Model, &c.BaseURL, &c.key, &c.KeyHint, &c.ShareResults, &c.IsDefault,
		&c.CreatedAt, &c.UpdatedAt, &c.Questions, &c.InputTokens, &c.OutputTokens)
	c.HasKey = len(c.key) > 0
	return c, err
}

// AIConnections lists every connection, the default first.
func (s *Store) AIConnections(ctx context.Context) ([]AIConnection, error) {
	rows, err := s.db.Query(ctx, `SELECT `+aiCols+` FROM ai_connections c ORDER BY c.is_default DESC, c.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AIConnection{}
	for rows.Next() {
		c, err := scanAI(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AIConnection returns one connection; id "" means the default.
func (s *Store) AIConnection(ctx context.Context, id string) (AIConnection, error) {
	where, args := `c.id = $1`, []any{id}
	if id == "" {
		where, args = `TRUE ORDER BY c.is_default DESC, c.created_at LIMIT 1`, nil
	}
	c, err := scanAI(s.db.QueryRow(ctx, `SELECT `+aiCols+` FROM ai_connections c WHERE `+where, args...))
	return c, notFound(err)
}

// AIKey decrypts a connection's API key ("" when it has none).
func (s *Store) AIKey(c AIConnection) (string, error) {
	if len(c.key) == 0 {
		return "", nil
	}
	return s.open(c.key)
}

// AIConnectionInput is a new connection, or a change to one (nil = unchanged). Key: nil keeps the stored key,
// "" removes it, anything else replaces it.
type AIConnectionInput struct {
	Name         *string
	Provider     *string
	Model        *string
	BaseURL      *string
	Key          *string
	ShareResults *bool
	IsDefault    *bool
}

func (s *Store) CreateAIConnection(ctx context.Context, id, userID string, in AIConnectionInput) (AIConnection, error) {
	sealed, hint, err := s.sealKey(in.Key)
	if err != nil {
		return AIConnection{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AIConnection{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var others int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM ai_connections`).Scan(&others); err != nil {
		return AIConnection{}, err
	}
	def := others == 0 || (in.IsDefault != nil && *in.IsDefault) // the first connection is the default
	if def {
		if _, err := tx.Exec(ctx, `UPDATE ai_connections SET is_default = false WHERE is_default`); err != nil {
			return AIConnection{}, err
		}
	}
	share := in.ShareResults == nil || *in.ShareResults
	var uid any
	if userID != "" {
		uid = userID
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ai_connections (id, name, provider, model, base_url, key_ciphertext, key_hint, share_results, is_default, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, deref(in.Name), deref(in.Provider), deref(in.Model), deref(in.BaseURL), sealed, hint, share, def, uid); err != nil {
		return AIConnection{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return AIConnection{}, err
	}
	return s.AIConnection(ctx, id)
}

func (s *Store) UpdateAIConnection(ctx context.Context, id string, in AIConnectionInput) (AIConnection, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return AIConnection{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if in.IsDefault != nil && *in.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE ai_connections SET is_default = false WHERE is_default AND id <> $1`, id); err != nil {
			return AIConnection{}, err
		}
	}
	tag, err := tx.Exec(ctx, `
		UPDATE ai_connections SET name = COALESCE($2, name), provider = COALESCE($3, provider), model = COALESCE($4, model),
		       base_url = COALESCE($5, base_url), share_results = COALESCE($6, share_results),
		       is_default = CASE WHEN $7::bool THEN true ELSE is_default END, updated_at = now()
		WHERE id = $1`, id, in.Name, in.Provider, in.Model, in.BaseURL, in.ShareResults, in.IsDefault != nil && *in.IsDefault)
	if err != nil {
		return AIConnection{}, err
	}
	if tag.RowsAffected() == 0 {
		return AIConnection{}, ErrNotFound
	}
	if in.Key != nil {
		sealed, hint, err := s.sealKey(in.Key)
		if err != nil {
			return AIConnection{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE ai_connections SET key_ciphertext = $2, key_hint = $3 WHERE id = $1`, id, sealed, hint); err != nil {
			return AIConnection{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return AIConnection{}, err
	}
	return s.AIConnection(ctx, id)
}

func (s *Store) sealKey(key *string) ([]byte, string, error) {
	if key == nil || *key == "" {
		return nil, "", nil
	}
	k := strings.TrimSpace(*key)
	sealed, err := s.seal(k)
	if err != nil {
		return nil, "", err
	}
	return sealed, KeyHint(k), nil
}

// DeleteAIConnection removes a connection; if it was the default, the oldest remaining one becomes the default.
func (s *Store) DeleteAIConnection(ctx context.Context, id string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `DELETE FROM ai_connections WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `
		UPDATE ai_connections SET is_default = true
		WHERE id = (SELECT id FROM ai_connections ORDER BY created_at LIMIT 1)
		  AND NOT EXISTS (SELECT 1 FROM ai_connections WHERE is_default)`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AIUsage is one answered (or failed) question.
type AIUsage struct {
	UserID, ProjectID, ConnectionID string
	InputTokens, OutputTokens       int64
	ToolCalls                       int
	OK                              bool
}

func (s *Store) RecordAIUsage(ctx context.Context, u AIUsage) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO ai_usage (user_id, project_id, connection_id, input_tokens, output_tokens, tool_calls, ok)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, nullable(u.UserID), nullable(u.ProjectID), nullable(u.ConnectionID),
		u.InputTokens, u.OutputTokens, u.ToolCalls, u.OK)
	return err
}

// nullable stores "" as NULL (references that are absent).
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// AIQuestionsSince counts a user's questions since a time (rate limiting).
func (s *Store) AIQuestionsSince(ctx context.Context, userID string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM ai_usage WHERE user_id = $1 AND created_at > $2`, userID, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("counting questions: %w", err)
	}
	return n, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
