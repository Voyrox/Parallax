package script

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const maxBundleBytes = 16 << 20

// unpackBundle accepts only ordinary files under the fixed entry point and
// dependency tree. It never installs dependencies or runs a build on a worker.
func unpackBundle(code []byte, dir, entry, runtime string) error {
	reader, err := zip.NewReader(bytes.NewReader(code), int64(len(code)))
	if err != nil {
		return err
	}
	if len(reader.File) > 512 {
		return errors.New("too many files in guest bundle")
	}
	seen := make(map[string]bool)
	var total uint64
	var manifest struct {
		Version int    `json:"version"`
		Runtime string `json:"runtime"`
	}
	for _, file := range reader.File {
		name := file.Name
		dependency := strings.HasPrefix(name, "deps/")
		if entry != "guest.py" {
			dependency = strings.HasPrefix(name, "node_modules/") || strings.HasPrefix(name, "lib/")
		}
		if name != "parallax.json" && name != entry && !dependency {
			return fmt.Errorf("unexpected guest bundle path %q", name)
		}
		if !file.Mode().IsRegular() || !safeBundlePath(name) || seen[strings.ToLower(name)] {
			return fmt.Errorf("invalid or duplicate guest bundle path %q", name)
		}
		seen[strings.ToLower(name)] = true
		if file.UncompressedSize64 > maxBundleBytes-total || (name == "parallax.json" && file.UncompressedSize64 > 4096) {
			return errors.New("guest bundle exceeds unpacked size limit")
		}
		total += file.UncompressedSize64
		if err = unpackFile(file, dir); err != nil {
			return err
		}
	}
	if !seen["parallax.json"] || !seen[entry] {
		return errors.New("guest bundle requires parallax.json and a guest entry point")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "parallax.json"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &manifest); err != nil || manifest.Version != 1 || runtime == "" || manifest.Runtime != runtime {
		return errors.New("guest bundle requires version 1 and a matching interpreter version")
	}
	return nil
}

func safeBundlePath(name string) bool {
	if len(name) > 512 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, char := range part {
			if !(char < unicode.MaxASCII && (unicode.IsLetter(char) || unicode.IsDigit(char) || strings.ContainsRune("._@+-", char))) {
				return false
			}
		}
	}
	return true
}

func unpackFile(file *zip.File, dir string) error {
	path := filepath.Join(dir, filepath.FromSlash(file.Name))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	in, err := file.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, int64(file.UncompressedSize64)+1))
	if n != int64(file.UncompressedSize64) {
		err = errors.Join(err, errors.New("guest bundle file size mismatch"))
	}
	return errors.Join(err, out.Close())
}

func isBundle(code []byte) bool {
	return bytes.HasPrefix(code, []byte("PK\x03\x04"))
}

func writeGuest(code []byte, dir, entry, runtime string) error {
	if isBundle(code) {
		return unpackBundle(code, dir, entry, runtime)
	}
	return os.WriteFile(filepath.Join(dir, entry), code, 0600)
}
