package store

import (
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Voyrox/Parallax/src/core"
)

type blobs struct{ dir string }

func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func validDigest(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	b, err := hex.DecodeString(digest)
	return err == nil && hex.EncodeToString(b) == digest
}

func (b blobs) get(digest string, limit int) ([]byte, error) {
	if !validDigest(digest) {
		return nil, errors.New("invalid blob digest")
	}
	f, err := os.Open(filepath.Join(b.dir, digest))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, errors.New("invalid blob size or type")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit || core.Digest(raw) != digest {
		return nil, errors.New("corrupt blob")
	}
	return raw, nil
}

func (b blobs) put(raw []byte, limit int) (string, error) {
	if len(raw) > limit {
		return "", ErrInvalid
	}
	digest := core.Digest(raw)
	path := filepath.Join(b.dir, digest)
	if _, err := b.get(digest, limit); err == nil {
		return digest, syncDir(b.dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	f, err := os.CreateTemp(b.dir, ".blob-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	if err = syncDir(b.dir); err != nil {
		return "", err
	}
	return digest, nil
}
