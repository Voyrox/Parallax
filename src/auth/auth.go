package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Voyrox/Parallax/src/db"
	"github.com/golang-jwt/jwt/v5"
)

const (
	Operator = "operator"
	Worker   = "worker"
	issuer   = "parallax"
	audience = "parallax-api"
)

type Claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

type Signer struct {
	key         []byte
	db          *sql.DB
	maintenance *os.File
}

func Open(dir string) (*Signer, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	maintenance, err := db.Maintenance(dir, false)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			maintenance.Close()
		}
	}()
	path := filepath.Join(dir, "auth.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		f, err := os.CreateTemp(dir, ".auth-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(f.Name())
		if _, err = f.Write(key); err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
		if err = os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		key, err = os.ReadFile(path)
		if err == nil {
			parent, e := os.Open(dir)
			if e != nil {
				return nil, e
			}
			e = parent.Sync()
			parent.Close()
			if e != nil {
				return nil, e
			}
		}
	}
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || len(key) != 32 {
		return nil, errors.New("invalid auth.key; expected 32-byte private regular file")
	}
	database, err := db.Open(filepath.Join(dir, "credentials.sqlite"))
	if err != nil {
		return nil, err
	}
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS credentials (id TEXT PRIMARY KEY, role TEXT NOT NULL, subject TEXT NOT NULL, issued_at INTEGER NOT NULL, expires_at INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS revocations (id TEXT PRIMARY KEY, revoked_at INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY REFERENCES credentials(id), secret_hash TEXT UNIQUE NOT NULL, access_seconds INTEGER NOT NULL)",
		"CREATE TABLE IF NOT EXISTS signing_keys (id TEXT PRIMARY KEY, secret BLOB NOT NULL, retires_at INTEGER)",
		"CREATE UNIQUE INDEX IF NOT EXISTS signing_current ON signing_keys((1)) WHERE retires_at IS NULL",
	} {
		if _, err = database.Exec(statement); err != nil {
			database.Close()
			return nil, err
		}
	}
	success = true
	return &Signer{key: key, db: database, maintenance: maintenance}, nil
}

func validSubject(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func (s *Signer) Issue(role, subject string, ttl time.Duration) (string, error) {
	session, err := s.issue(context.Background(), role, subject, ttl, 0)
	return session.Token, err
}

func (s *Signer) issue(ctx context.Context, role, subject string, ttl, access time.Duration) (_ Session, retErr error) {
	if (role != Operator && role != Worker) || !validSubject(subject) || ttl < time.Minute || ttl > 30*24*time.Hour || access < 0 || access > ttl {
		return Session{}, errors.New("invalid role, subject or duration (1m-720h)")
	}
	now := time.Now()
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return Session{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer rollback(tx, &retErr)
	credential := fmt.Sprintf("%x", id)
	_, err = tx.Exec("INSERT INTO credentials(id,role,subject,issued_at,expires_at) VALUES(?,?,?,?,?)", credential, role, subject, now.Unix(), now.Add(ttl).Unix())
	if err != nil {
		return Session{}, err
	}
	lifetime := ttl
	var refresh string
	if access > 0 {
		lifetime = access
		refresh, err = createSession(tx, credential, access)
		if err != nil {
			return Session{}, err
		}
	}
	session, err := s.sign(tx, role, subject, credential, now, now.Add(lifetime))
	if err != nil {
		return Session{}, err
	}
	if err = tx.Commit(); err != nil {
		return Session{}, err
	}
	session.RefreshToken = refresh
	return session, nil
}

func (s *Signer) Verify(raw string) (*Claims, error) {
	claims := &Claims{}
	if len(raw) > 4096 {
		return nil, errors.New("invalid token")
	}
	_, err := jwt.ParseWithClaims(raw, claims, s.verificationKey, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer), jwt.WithAudience(audience), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(5*time.Second))
	if err != nil || (claims.Role != Operator && claims.Role != Worker) || !validSubject(claims.Subject) || claims.IssuedAt == nil || claims.NotBefore == nil || claims.ID == "" {
		return nil, errors.New("invalid or expired token")
	}
	var revoked int
	if err = s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM revocations WHERE id=?)", claims.ID).Scan(&revoked); err != nil || revoked != 0 {
		return nil, errors.New("invalid, revoked or unavailable credential")
	}
	return claims, nil
}

type Credential struct {
	ID        string     `json:"id"`
	Role      string     `json:"role"`
	Subject   string     `json:"subject"`
	IssuedAt  time.Time  `json:"issued_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func (s *Signer) Close() error { return errors.Join(s.db.Close(), s.maintenance.Close()) }

func (s *Signer) Revoke(id string) error {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 16 || hex.EncodeToString(decoded) != id {
		return errors.New("invalid credential ID")
	}
	_, err = s.db.Exec("INSERT INTO revocations(id,revoked_at) VALUES(?,?) ON CONFLICT(id) DO NOTHING", id, time.Now().Unix())
	return err
}

func (s *Signer) List() ([]Credential, error) {
	rows, err := s.db.Query("SELECT c.id,c.role,c.subject,c.issued_at,c.expires_at,r.revoked_at FROM credentials c LEFT JOIN revocations r ON c.id=r.id ORDER BY c.issued_at DESC,c.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Credential{}
	for rows.Next() {
		var c Credential
		var issued, expires int64
		var revoked sql.NullInt64
		if err = rows.Scan(&c.ID, &c.Role, &c.Subject, &issued, &expires, &revoked); err != nil {
			return nil, err
		}
		c.IssuedAt = time.Unix(issued, 0).UTC()
		c.ExpiresAt = time.Unix(expires, 0).UTC()
		if revoked.Valid {
			at := time.Unix(revoked.Int64, 0).UTC()
			c.RevokedAt = &at
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
