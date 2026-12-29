package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Voyrox/Parallax/src/db"
	"golang.org/x/sys/unix"
)

type BackupFile struct {
	Digest string `json:"sha256"`
	Size   int64  `json:"size"`
}

type BackupManifest struct {
	Version   int                   `json:"version"`
	CreatedAt time.Time             `json:"created_at"`
	Files     map[string]BackupFile `json:"files"`
}

func backupPath(name string) bool {
	switch name {
	case "metadata.sqlite", "credentials.sqlite", "auth.key", "managed-tls/authority.pem", "managed-tls/server.pem", "managed-tls/ca.crt", "managed-tls/next-authority.pem":
		return true
	}
	return strings.HasPrefix(name, "blobs/") && validDigest(strings.TrimPrefix(name, "blobs/"))
}

func fileDigest(path string) (BackupFile, error) {
	var out BackupFile
	info, err := os.Lstat(path)
	if err != nil {
		return out, err
	}
	if !info.Mode().IsRegular() {
		return out, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	hash := sha256.New()
	out.Size, err = io.Copy(hash, f)
	out.Digest = hex.EncodeToString(hash.Sum(nil))
	return out, err
}

func copyBackupFile(source, destination string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

func stageDirectory(dest string, fn func(string) error) error {
	dest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dest); err == nil {
		return errors.New("destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(dest)
	tmp, err := os.MkdirTemp(parent, ".parallax-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = fn(tmp); err != nil {
		return err
	}
	if err = filepath.WalkDir(tmp, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return syncDir(path)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		return errors.Join(f.Sync(), f.Close())
	}); err != nil {
		return err
	}
	if err = unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	return syncDir(parent)
}

func snapshot(database *sql.DB, path string) error {
	if _, err := database.Exec("VACUUM INTO ?", path); err != nil {
		return err
	}
	return os.Chmod(path, 0600)
}

func Backup(data, destination string) (BackupManifest, error) {
	out := BackupManifest{Version: 1, CreatedAt: time.Now().UTC(), Files: map[string]BackupFile{}}
	if _, err := os.Stat(filepath.Join(data, "metadata.sqlite")); err != nil {
		return out, err
	}
	s, err := Open(data)
	if err != nil {
		return out, err
	}
	defer s.Close()
	lock, err := db.Maintenance(data, true)
	if err != nil {
		return out, err
	}
	defer lock.Close()
	if _, err = s.Verify(); err != nil {
		return out, err
	}
	var live map[string]bool
	if err = s.transaction(func(tx *sql.Tx) error { var err error; live, err = references(tx); return err }); err != nil {
		return out, err
	}
	err = stageDirectory(destination, func(tmp string) error {
		if err := snapshot(s.db, filepath.Join(tmp, "metadata.sqlite")); err != nil {
			return err
		}
		if err := os.Mkdir(filepath.Join(tmp, "blobs"), 0700); err != nil {
			return err
		}
		for digest := range live {
			if !validDigest(digest) {
				return ErrInvalid
			}
			if err := copyBackupFile(filepath.Join(data, "blobs", digest), filepath.Join(tmp, "blobs", digest)); err != nil {
				return err
			}
		}
		credentials := filepath.Join(data, "credentials.sqlite")
		if _, err := os.Lstat(credentials); err == nil {
			database, err := db.Open(credentials)
			if err != nil {
				return err
			}
			err = snapshot(database, filepath.Join(tmp, "credentials.sqlite"))
			if err = errors.Join(err, database.Close()); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, name := range []string{"auth.key", "managed-tls/authority.pem", "managed-tls/server.pem", "managed-tls/ca.crt", "managed-tls/next-authority.pem"} {
			if _, err := os.Lstat(filepath.Join(data, name)); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
			if err := copyBackupFile(filepath.Join(data, name), filepath.Join(tmp, name)); err != nil {
				return err
			}
		}
		if err := filepath.WalkDir(tmp, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			name, err := filepath.Rel(tmp, path)
			if err != nil {
				return err
			}
			digest, err := fileDigest(path)
			if err != nil {
				return err
			}
			out.Files[name] = digest
			return nil
		}); err != nil {
			return err
		}
		if err := validateManifest(out); err != nil {
			return err
		}
		raw, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, "manifest.json"), raw, 0600)
	})
	return out, err
}

func validateManifest(m BackupManifest) error {
	if m.Version != 1 || len(m.Files) == 0 {
		return errors.New("unsupported backup manifest")
	}
	if _, ok := m.Files["metadata.sqlite"]; !ok {
		return errors.New("missing metadata")
	}
	_, auth := m.Files["auth.key"]
	_, credentials := m.Files["credentials.sqlite"]
	if auth != credentials {
		return errors.New("incomplete credentials backup")
	}
	count := 0
	for name, file := range m.Files {
		if !backupPath(name) || !validDigest(file.Digest) || file.Size < 0 {
			return errors.New("invalid manifest entry")
		}
		if strings.HasPrefix(name, "managed-tls/") && name != "managed-tls/next-authority.pem" {
			count++
		}
		if strings.HasPrefix(name, "blobs/") && strings.TrimPrefix(name, "blobs/") != file.Digest {
			return errors.New("blob digest mismatch")
		}
	}
	_, pendingCA := m.Files["managed-tls/next-authority.pem"]
	if (count != 0 || pendingCA) && count != 3 {
		return errors.New("incomplete managed TLS backup")
	}
	return nil
}

func Restore(source, destination string) (BackupManifest, error) {
	var out BackupManifest
	manifest := filepath.Join(source, "manifest.json")
	info, err := os.Lstat(manifest)
	if err != nil {
		return out, err
	}
	if !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return out, errors.New("invalid manifest file")
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	if err = validateManifest(out); err != nil {
		return out, err
	}
	err = stageDirectory(destination, func(tmp string) error {
		for name, want := range out.Files {
			from := filepath.Join(source, name)
			to := filepath.Join(tmp, name)
			if err := copyBackupFile(from, to); err != nil {
				return err
			}
			actual, err := fileDigest(to)
			if err != nil {
				return err
			}
			if actual != want {
				return fmt.Errorf("backup checksum mismatch: %s", name)
			}
		}
		s, err := Open(tmp)
		if err != nil {
			return err
		}
		_, err = s.Verify()
		if err = errors.Join(err, s.Close()); err != nil {
			return err
		}
		if _, ok := out.Files["credentials.sqlite"]; ok {
			database, err := db.Open(filepath.Join(tmp, "credentials.sqlite"))
			if err != nil {
				return err
			}
			_, err = database.Exec("INSERT OR IGNORE INTO revocations(id,revoked_at) SELECT id,? FROM credentials", time.Now().Unix())
			if err == nil {
				_, err = database.Exec("DROP TABLE IF EXISTS signing_keys")
			}
			if err = errors.Join(err, database.Close()); err != nil {
				return err
			}
			key := make([]byte, 32)
			if _, err = rand.Read(key); err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(tmp, "auth.key"), key, 0600); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
