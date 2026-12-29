package core

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"
)

const (
	MaxModule = 4 << 20
	MaxInput  = 1 << 20
	MaxState  = 1 << 20
	MaxResult = 1 << 20
	MaxBody   = 8 << 20
)

const (
	Running   = "running"
	Completed = "completed"
	Failed    = "failed"
)

const (
	LanguageWasm       = "wasm"
	LanguageJavaScript = "javascript"
	LanguageTypeScript = "typescript"
	LanguagePython     = "python"
)

type Module struct {
	Language string `json:"language,omitempty"`
	Name     string `json:"name"`
	Digest   string `json:"digest"`
	Code     []byte `json:"code,omitempty"`
}

type Node struct {
	Languages []string  `json:"languages,omitempty"`
	ID        string    `json:"id"`
	LastSeen  time.Time `json:"last_seen"`
}

type Job struct {
	ID          string `json:"id"`
	Module      string `json:"module"`
	Input       []byte `json:"input,omitempty"`
	InputDigest string `json:"input_digest"`
	Owner       string `json:"owner"`
	Generation  uint64 `json:"generation"`
	Sequence    uint64 `json:"sequence"`
	Status      string `json:"status"`
	Target      string `json:"target,omitempty"`
	State       []byte `json:"state,omitempty"`
	StateDigest string `json:"state_digest,omitempty"`
	Result      []byte `json:"result,omitempty"`
	Error       string `json:"error,omitempty"`
}

type Assignment struct {
	Job    Job    `json:"job"`
	Module Module `json:"module"`
}

type SubmitRequest struct {
	Module string `json:"module"`
	Input  []byte `json:"input"`
	Node   string `json:"node,omitempty"`
}

type MigrationRequest struct {
	Target string `json:"target"`
}

type CommitRequest struct {
	Node       string `json:"node"`
	Generation uint64 `json:"generation"`
	Sequence   uint64 `json:"sequence"`
	State      []byte `json:"state,omitempty"`
	Result     []byte `json:"result,omitempty"`
	Done       bool   `json:"done,omitempty"`
	Error      string `json:"error,omitempty"`
}

func Digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func Language(language string) string {
	if language == "" {
		return LanguageWasm
	}
	return language
}

func ValidLanguage(language string) bool {
	switch Language(language) {
	case LanguageWasm, LanguageJavaScript, LanguageTypeScript, LanguagePython:
		return true
	}
	return false
}

func Supports(languages []string, language string) bool {
	if len(languages) == 0 {
		return Language(language) == LanguageWasm
	}
	return slices.Contains(languages, Language(language))
}

func ModuleDigest(language string, code []byte) string {
	if Language(language) == LanguageWasm {
		return Digest(code)
	}
	h := sha256.New()
	h.Write([]byte(Language(language)))
	h.Write([]byte{0})
	h.Write(code)
	return hex.EncodeToString(h.Sum(nil))
}
