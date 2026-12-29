package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Session contains a short-lived access JWT and, on issuance, its refresh secret.
type Session struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresAt    int64  `json:"expires_at"`
}

// ErrInvalidSession means the client cannot exchange the presented secret.
var ErrInvalidSession = errors.New("invalid, expired or revoked session")

// IssueSession creates a renewable credential with an absolute lifetime of ttl.
func (s *Signer) IssueSession(ctx context.Context, role, subject string, ttl, access time.Duration) (Session, error) {
	if access < time.Minute || access > time.Hour {
		return Session{}, errors.New("access duration must be between 1m and 1h")
	}
	return s.issue(ctx, role, subject, ttl, access)
}

func createSession(tx *sql.Tx, id string, ttl time.Duration) (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	digest := sha256.Sum256(secret)
	_, err := tx.Exec("INSERT INTO sessions(id,secret_hash,access_seconds) VALUES(?,?,?)", id, hex.EncodeToString(digest[:]), int64(ttl/time.Second))
	return hex.EncodeToString(secret), err
}

// Renew exchanges a session secret without extending the session lifetime.
func (s *Signer) Renew(ctx context.Context, refresh string) (_ Session, retErr error) {
	if len(refresh) != 64 {
		return Session{}, ErrInvalidSession
	}
	secret, err := hex.DecodeString(refresh)
	if err != nil {
		return Session{}, ErrInvalidSession
	}
	digest := sha256.Sum256(secret)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer rollback(tx, &retErr)
	var id, role, subject string
	var expires, access int64
	err = tx.QueryRow(`SELECT c.id,c.role,c.subject,c.expires_at,s.access_seconds
		FROM sessions s JOIN credentials c ON s.id=c.id
		WHERE s.secret_hash=? AND NOT EXISTS(SELECT 1 FROM revocations r WHERE r.id=c.id)`,
		hex.EncodeToString(digest[:])).Scan(&id, &role, &subject, &expires, &access)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrInvalidSession
	}
	if err != nil {
		return Session{}, err
	}
	now := time.Now()
	if expires <= now.Unix() {
		return Session{}, ErrInvalidSession
	}
	session, err := s.sign(tx, role, subject, id, now, time.Unix(min(expires, now.Unix()+access), 0))
	if err != nil {
		return Session{}, err
	}
	if err = tx.Commit(); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (s *Signer) sign(tx *sql.Tx, role, subject, id string, now, expires time.Time) (Session, error) {
	var kid string
	var key []byte
	err := tx.QueryRow("SELECT id,secret FROM signing_keys WHERE retires_at IS NULL").Scan(&kid, &key)
	if errors.Is(err, sql.ErrNoRows) {
		kid, key = "legacy", s.key
	} else if err != nil {
		return Session{}, err
	}
	claims := Claims{Role: role, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: issuer, Audience: jwt.ClaimStrings{audience}, Subject: subject, ID: id,
		IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expires),
	}}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["kid"] = kid
	raw, err := token.SignedString(key)
	return Session{Token: raw, ExpiresAt: expires.Unix()}, err
}

func (s *Signer) verificationKey(token *jwt.Token) (any, error) {
	now := time.Now().Unix()
	kid, ok := token.Header["kid"]
	if !ok || kid == "legacy" {
		var allowed bool
		err := s.db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM signing_keys WHERE retires_at IS NULL)
			OR EXISTS(SELECT 1 FROM signing_keys WHERE id='legacy' AND retires_at > ?)`, now).Scan(&allowed)
		if err != nil || !allowed {
			return nil, errors.New("legacy signing key unavailable")
		}
		return s.key, nil
	}
	id, ok := kid.(string)
	if !ok || len(id) != 32 {
		return nil, errors.New("invalid signing key ID")
	}
	var key []byte
	err := s.db.QueryRow("SELECT secret FROM signing_keys WHERE id=? AND (retires_at IS NULL OR retires_at > ?)", id, now).Scan(&key)
	return key, err
}

// Rotate activates a new key and retains the previous key for overlap.
func (s *Signer) Rotate(ctx context.Context, overlap time.Duration) (_ string, retErr error) {
	if overlap < 0 || overlap > 30*24*time.Hour || overlap%time.Second != 0 {
		return "", errors.New("signing key overlap must be 0s–720h in whole seconds")
	}
	secret, id := make([]byte, 32), make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer rollback(tx, &retErr)
	now := time.Now().Unix()
	retire := now + int64(overlap/time.Second)
	result, err := tx.Exec("UPDATE signing_keys SET retires_at=? WHERE retires_at IS NULL", retire)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil {
		return "", err
	} else if n == 0 {
		if _, err = tx.Exec("INSERT INTO signing_keys(id,secret,retires_at) VALUES('legacy',X'',?)", retire); err != nil {
			return "", err
		}
	}
	if _, err = tx.Exec("DELETE FROM signing_keys WHERE retires_at <= ?", now); err != nil {
		return "", err
	}
	kid := hex.EncodeToString(id)
	if _, err = tx.Exec("INSERT INTO signing_keys(id,secret) VALUES(?,?)", kid, secret); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return kid, nil
}

func rollback(tx *sql.Tx, retErr *error) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		*retErr = errors.Join(*retErr, err)
	}
}
