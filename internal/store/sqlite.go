package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, registers as "sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var hashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SQLite is the SQLite-backed store. For now it holds callers and their
// topics; requests and the audit log arrive with task 11.
type SQLite struct {
	db *sql.DB
}

// Open opens (creating if needed) the database at path with owner-only file
// permissions, then applies any pending embedded migrations.
func Open(ctx context.Context, path string) (*SQLite, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve db path: %w", err)
	}
	// Create the file ourselves so it is 0600, not the driver's default.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("store: create db file: %w", err)
	}
	_ = f.Close()

	dsn := (&url.URL{
		Scheme:   "file",
		Path:     abs,
		RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
	}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(1) // tiny workload; serialising avoids SQLITE_BUSY
	s := &SQLite{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *SQLite) Close() error { return s.db.Close() }

func (s *SQLite) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("store: migrations table: %w", err)
	}
	current, err := s.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("store: read migrations: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		num, _, ok := strings.Cut(e.Name(), "_")
		version, convErr := strconv.Atoi(num)
		if !ok || convErr != nil {
			return fmt.Errorf("store: bad migration name %q", e.Name())
		}
		if version <= current {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return fmt.Errorf("store: read migration %s: %w", e.Name(), err)
		}
		if err := s.apply(ctx, version, string(body)); err != nil {
			return fmt.Errorf("store: migration %s: %w", e.Name(), err)
		}
	}
	return nil
}

func (s *SQLite) apply(ctx context.Context, version int, sqlText string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	if _, err := tx.ExecContext(ctx, sqlText); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
		version, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaVersion returns the highest applied migration number.
func (s *SQLite) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// AddCaller stores a new caller. tokenHash must be HashToken output; the
// token itself never comes here. Topics are deduplicated and sorted.
func (s *SQLite) AddCaller(ctx context.Context, name string, topics []string, tokenHash string) (Caller, error) {
	return s.addCaller(ctx, name, topics, tokenHash, "")
}

// AddKeyCaller stores a caller who signs requests with an Ed25519 key
// (task 19) instead of a bearer token. publicKey is the base64 of the raw
// 32-byte key. The caller gets a random token hash whose token is never
// known to anyone, so the bearer path cannot be used for them.
func (s *SQLite) AddKeyCaller(ctx context.Context, name string, topics []string, publicKey string) (Caller, error) {
	if len(publicKey) != 44 {
		return Caller{}, errors.New("store: a public key is 44 base64 characters")
	}
	unknown, err := NewToken()
	if err != nil {
		return Caller{}, err
	}
	return s.addCaller(ctx, name, topics, HashToken(unknown), publicKey)
}

func (s *SQLite) addCaller(ctx context.Context, name string, topics []string, tokenHash, publicKey string) (Caller, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Caller{}, errors.New("store: caller name is required")
	}
	if !hashRE.MatchString(tokenHash) {
		return Caller{}, errors.New("store: token hash must be 64 lowercase hex characters")
	}
	topics, err := cleanTopics(topics)
	if err != nil {
		return Caller{}, err
	}
	idb := make([]byte, 8)
	if _, err := rand.Read(idb); err != nil {
		return Caller{}, fmt.Errorf("store: generate id: %w", err)
	}
	c := Caller{
		ID:        "c_" + hex.EncodeToString(idb),
		Name:      name,
		TokenHash: tokenHash,
		PublicKey: publicKey,
		CreatedAt: time.Now().UTC(),
		Topics:    topics,
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Caller{}, fmt.Errorf("store: add caller: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO callers (id, name, token_hash, public_key, created_at) VALUES (?, ?, ?, ?, ?)`,
		c.ID, c.Name, c.TokenHash, nullable(c.PublicKey), c.CreatedAt.Format(time.RFC3339Nano)); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Caller{}, errors.New("store: that token or key is already in use")
		}
		return Caller{}, fmt.Errorf("store: add caller: %w", err)
	}
	for _, t := range topics {
		if _, err := tx.ExecContext(ctx, `INSERT INTO caller_topics (caller_id, topic) VALUES (?, ?)`, c.ID, t); err != nil {
			return Caller{}, fmt.Errorf("store: add topic: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Caller{}, fmt.Errorf("store: add caller: %w", err)
	}
	return c, nil
}

func cleanTopics(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, errors.New("store: at least one topic is required")
	}
	seen := map[string]bool{}
	var out []string
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" {
			return nil, errors.New("store: empty topic")
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListCallers returns every caller, oldest first, with topics.
func (s *SQLite) ListCallers(ctx context.Context) ([]Caller, error) {
	callers, err := s.loadCallers(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.loadTopics(ctx, callers); err != nil {
		return nil, err
	}
	return callers, nil
}

func (s *SQLite) loadCallers(ctx context.Context) ([]Caller, error) {
	return s.queryCallers(ctx, ``)
}

// queryCallers loads callers, optionally filtered by a WHERE clause on a single id.
func (s *SQLite) queryCallers(ctx context.Context, id string) ([]Caller, error) {
	q := `SELECT id, name, token_hash, COALESCE(public_key, ''), created_at, revoked_at FROM callers`
	var args []any
	if id != "" {
		q += ` WHERE id = ?`
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at, rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list callers: %w", err)
	}
	defer rows.Close()
	var out []Caller
	for rows.Next() {
		var c Caller
		var created string
		var revoked sql.NullString
		if err := rows.Scan(&c.ID, &c.Name, &c.TokenHash, &c.PublicKey, &created, &revoked); err != nil {
			return nil, fmt.Errorf("store: scan caller: %w", err)
		}
		if c.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, fmt.Errorf("store: bad created_at: %w", err)
		}
		if revoked.Valid {
			t, err := time.Parse(time.RFC3339Nano, revoked.String)
			if err != nil {
				return nil, fmt.Errorf("store: bad revoked_at: %w", err)
			}
			c.RevokedAt = &t
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *SQLite) loadTopics(ctx context.Context, callers []Caller) error {
	idx := make(map[string]int, len(callers))
	for i, c := range callers {
		idx[c.ID] = i
	}
	rows, err := s.db.QueryContext(ctx, `SELECT caller_id, topic FROM caller_topics ORDER BY topic`)
	if err != nil {
		return fmt.Errorf("store: list topics: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, topic string
		if err := rows.Scan(&id, &topic); err != nil {
			return fmt.Errorf("store: scan topic: %w", err)
		}
		if i, ok := idx[id]; ok {
			callers[i].Topics = append(callers[i].Topics, topic)
		}
	}
	return rows.Err()
}

// RevokeCaller marks a caller revoked. It is idempotent and keeps the first
// revocation time. An unknown id returns ErrNotFound.
func (s *SQLite) RevokeCaller(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE callers SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return fmt.Errorf("store: revoke: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var one int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM callers WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: revoke: %w", err)
	}
	return nil // already revoked
}

// CallerByTokenHash finds the caller whose stored hash equals hash. The scan
// compares against every caller with subtle.ConstantTimeCompare and never
// exits early, so how long it takes does not depend on which caller matched.
// There are only a handful of callers, so scanning them all costs nothing.
// A match then runs one extra query to load that caller's topics, so a hit is
// slightly slower than a miss. That is not exploitable without already
// knowing a valid hash. A revoked caller is returned with RevokedAt set;
// refusing it is the caller's job.
func (s *SQLite) CallerByTokenHash(ctx context.Context, hash string) (Caller, error) {
	callers, err := s.loadCallers(ctx)
	if err != nil {
		return Caller{}, err
	}
	match := -1
	for i, c := range callers {
		if subtle.ConstantTimeCompare([]byte(c.TokenHash), []byte(hash)) == 1 {
			match = i
		}
	}
	if match < 0 {
		return Caller{}, ErrNotFound
	}
	found := []Caller{callers[match]}
	if err := s.loadTopics(ctx, found); err != nil {
		return Caller{}, err
	}
	return found[0], nil
}

// CallerByID returns the caller with the given id, with topics. A revoked
// caller is returned with RevokedAt set. An unknown id returns ErrNotFound.
func (s *SQLite) CallerByID(ctx context.Context, id string) (Caller, error) {
	if id == "" {
		return Caller{}, ErrNotFound
	}
	callers, err := s.queryCallers(ctx, id)
	if err != nil {
		return Caller{}, err
	}
	if len(callers) == 0 {
		return Caller{}, ErrNotFound
	}
	if err := s.loadTopics(ctx, callers); err != nil {
		return Caller{}, err
	}
	return callers[0], nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ErrReplay means a signed request's nonce was already used.
var ErrReplay = errors.New("store: nonce already used")

// UseNonce records a signed request's nonce for callerID until expires. It
// returns ErrReplay if the nonce was already recorded and has not expired.
// Expired nonces are removed on the way.
func (s *SQLite) UseNonce(ctx context.Context, callerID, nonce string, expires time.Time) error {
	return s.useNonceAt(ctx, callerID, nonce, expires, time.Now())
}

// nonceTime is fixed width, so comparing the stored text orders times
// correctly (RFC3339Nano drops trailing zeros and does not).
const nonceTime = "2006-01-02T15:04:05.000000000Z"

func (s *SQLite) useNonceAt(ctx context.Context, callerID, nonce string, expires, at time.Time) error {
	now := at.UTC().Format(nonceTime)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM request_nonces WHERE expires_at < ?`, now); err != nil {
		return fmt.Errorf("store: nonces: %w", err)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO request_nonces (caller_id, nonce, expires_at) VALUES (?, ?, ?)`,
		callerID, nonce, expires.UTC().Format(nonceTime))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY KEY") {
			return ErrReplay
		}
		return fmt.Errorf("store: nonces: %w", err)
	}
	return nil
}
