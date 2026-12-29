package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	t.Setenv("PARALLAX_TOKEN", "")
	t.Setenv("PARALLAX_TOKEN_FILE", path)
	if err := os.WriteFile(path, []byte("test-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	token, err := readToken()
	if err != nil || token != "test-token" {
		t.Fatalf("token: %q %v", token, err)
	}
	t.Setenv("PARALLAX_TOKEN", "override")
	token, err = readToken()
	if err != nil || token != "override" {
		t.Fatalf("override: %q %v", token, err)
	}
	t.Setenv("PARALLAX_TOKEN", "")
	if err = os.WriteFile(path, []byte(strings.Repeat("x", 4097)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = readToken(); err == nil {
		t.Fatal("accepted oversized token")
	}
}
