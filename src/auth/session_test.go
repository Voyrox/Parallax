package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessionAbsoluteExpiry(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	session, err := s.IssueSession(ctx, Operator, "test", time.Hour, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Verify(session.Token)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(30 * time.Second).Unix()
	if _, err = s.db.Exec("UPDATE credentials SET expires_at=? WHERE id=?", expires, id.ID); err != nil {
		t.Fatal(err)
	}
	renewed, err := s.Renew(ctx, session.RefreshToken)
	if err != nil || renewed.ExpiresAt != expires {
		t.Fatalf("renewal exceeded absolute expiry: got %d, want %d, err %v", renewed.ExpiresAt, expires, err)
	}
	if _, err = s.db.Exec("UPDATE credentials SET expires_at=? WHERE id=?", time.Now().Unix()-1, id.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Renew(ctx, session.RefreshToken); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expired session renewal: %v", err)
	}
}
