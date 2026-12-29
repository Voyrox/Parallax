package auth

import (
	"github.com/golang-jwt/jwt/v5"
	"testing"
	"time"
)

func TestJWTValidation(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.Issue(Worker, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	same, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if claims, err := same.Verify(token); err != nil || claims.Subject != "node-a" {
		t.Fatalf("reopened key: %v", err)
	}
	other, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = other.Verify(token); err == nil {
		t.Fatal("accepted wrong signing key")
	}
	if _, err = s.Verify(token + "a"); err == nil {
		t.Fatal("accepted tampered token")
	}
	claims, err := s.Verify(token)
	if err != nil {
		t.Fatal(err)
	}
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Verify(expired); err == nil {
		t.Fatal("accepted expired token")
	}
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
	wrongAlgorithm, err := jwt.NewWithClaims(jwt.SigningMethodHS384, claims).SignedString(s.key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Verify(wrongAlgorithm); err == nil {
		t.Fatal("accepted wrong algorithm")
	}
}
