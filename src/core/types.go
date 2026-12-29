package core

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"
)

const HeartbeatTTL = 30 * time.Second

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

type Resources struct {
	CPUPercent      float64 `json:"cpu_percent"`
	MemoryAvailable uint64  `json:"memory_available"`
	MemoryTotal     uint64  `json:"memory_total"`
	Scope           string  `json:"scope"`
}

type Node struct {
	Draining     bool       `json:"draining"`
	ManualDrain  bool       `json:"manual_drain,omitempty"`
	Online       bool       `json:"online"`
	Resources    *Resources `json:"resources,omitempty"`
	ResourceAt   *time.Time `json:"resource_at,omitempty"`
	RunningJobs  int        `json:"running_jobs,omitempty"`
	ReservedJobs int        `json:"reserved_jobs,omitempty"`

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
	Target    string `json:"target"`
	RequestID string `json:"request_id,omitempty"`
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

const (
	MigrationRequested        = "requested"
	MigrationPreparing        = "preparing"
	MigrationCommitted        = "committed"
	MigrationActivated        = "activated"
	MigrationCompleted        = "completed"
	MigrationAborted          = "aborted"
	MigrationRecoveryRequired = "recovery_required"
)

type Migration struct {
	ID          string     `json:"id"`
	JobID       string     `json:"job_id"`
	RequestID   string     `json:"request_id,omitempty"`
	Source      string     `json:"source"`
	Destination string     `json:"destination"`
	Generation  uint64     `json:"generation"`
	Sequence    uint64     `json:"sequence"`
	StateDigest string     `json:"state_digest,omitempty"`
	Status      string     `json:"status"`
	Recovery    bool       `json:"recovery"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Deadline    time.Time  `json:"deadline"`
	PreparingAt *time.Time `json:"preparing_at,omitempty"`
	CommittedAt *time.Time `json:"committed_at,omitempty"`
	ActivatedAt *time.Time `json:"activated_at,omitempty"`
	ResumedAt   *time.Time `json:"resumed_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

type Preparation struct {
	Migration  Migration  `json:"migration"`
	Assignment Assignment `json:"assignment"`
}

type PreparedRequest struct {
	Node        string `json:"node"`
	Generation  uint64 `json:"generation"`
	Sequence    uint64 `json:"sequence"`
	StateDigest string `json:"state_digest,omitempty"`
	Error       string `json:"error,omitempty"`
}
