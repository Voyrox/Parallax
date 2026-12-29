package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Voyrox/Parallax/src/auth"
	"github.com/Voyrox/Parallax/src/cert"
	"github.com/Voyrox/Parallax/src/core"
)

func TestBackupRestore(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	backup := filepath.Join(root, "backup")
	restored := filepath.Join(root, "restored")
	s, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Backup(data, backup); err == nil {
		t.Fatal("live backup accepted")
	}
	if _, err = s.Deploy(core.Module{Name: "batch", Code: []byte("module")}); err != nil {
		t.Fatal(err)
	}
	if err = s.Register("a"); err != nil {
		t.Fatal(err)
	}
	j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
	if err != nil {
		t.Fatal(err)
	}
	j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: 0, State: []byte("checkpoint")})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Issue(auth.Worker, "a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Backup(data, backup); err == nil {
		t.Fatal("backup accepted live credential writer")
	}
	if err = signer.Close(); err != nil {
		t.Fatal(err)
	}
	oldKey, err := os.ReadFile(filepath.Join(data, "auth.key"))
	if err != nil {
		t.Fatal(err)
	}
	manager := cert.New(data)
	if err = manager.Init([]string{"localhost"}); err != nil {
		t.Fatal(err)
	}
	manifest, err := Backup(data, backup)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Backup(data, backup); err == nil {
		t.Fatal("overwrote backup")
	}
	if _, err = Restore(backup, restored); err != nil {
		t.Fatal(err)
	}
	if _, err = Restore(backup, restored); err == nil {
		t.Fatal("overwrote restored data")
	}
	newKey, err := os.ReadFile(filepath.Join(restored, "auth.key"))
	if err != nil || bytes.Equal(oldKey, newKey) {
		t.Fatal("JWT signing key was not rotated")
	}
	restoredSigner, err := auth.Open(restored)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restoredSigner.Verify(token); err == nil {
		t.Fatal("old token accepted")
	}
	if err = restoredSigner.Close(); err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(manager.CAPath())
	if err != nil {
		t.Fatal(err)
	}
	restoredCA, err := os.ReadFile(cert.New(restored).CAPath())
	if err != nil || !bytes.Equal(ca, restoredCA) {
		t.Fatal("CA was not preserved")
	}
	s, err = Open(restored)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Job(j.ID)
	if err != nil || result.Sequence != 1 || !bytes.Equal(result.State, j.State) {
		t.Fatalf("restore: %+v %v", result, err)
	}
	if _, err = s.Verify(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for name := range manifest.Files {
		if filepath.Base(name) == j.StateDigest {
			if err = os.WriteFile(filepath.Join(backup, name), []byte("corrupt"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	broken := filepath.Join(root, "broken")
	if _, err = Restore(backup, broken); err == nil {
		t.Fatal("corrupt backup accepted")
	}
	if _, err = os.Stat(broken); !os.IsNotExist(err) {
		t.Fatal("failed restore published data")
	}
}
