package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
)

type GCResult struct {
	Checkpoints int64 `json:"checkpoints_removed"`
	Blobs       int   `json:"blobs_removed"`
}

func (s *Store) GC(retain int) (GCResult, error) {
	var out GCResult
	if retain < 1 || retain > 10000 {
		return out, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("DELETE FROM checkpoints WHERE sequence <= (SELECT sequence FROM jobs WHERE id=checkpoints.job_id)-? AND sequence != (SELECT sequence FROM jobs WHERE id=checkpoints.job_id)", retain)
	if err != nil {
		return out, err
	}
	out.Checkpoints, err = res.RowsAffected()
	if err != nil {
		return out, err
	}
	live, err := references(tx)
	if err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	entries, err := os.ReadDir(s.blobs.dir)
	if err != nil {
		return out, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || live[name] || (!validDigest(name) && !strings.HasPrefix(name, ".blob-")) {
			continue
		}
		if err = os.Remove(filepath.Join(s.blobs.dir, name)); err != nil {
			return out, err
		}
		out.Blobs++
	}
	return out, syncDir(s.blobs.dir)
}

func references(tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.Query("SELECT blob FROM modules UNION SELECT input_digest FROM jobs UNION SELECT state_digest FROM jobs WHERE state_digest!='' UNION SELECT result_digest FROM jobs WHERE result_digest!='' UNION SELECT digest FROM checkpoints")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live := map[string]bool{}
	for rows.Next() {
		var digest string
		if err = rows.Scan(&digest); err != nil {
			return nil, err
		}
		live[digest] = true
	}
	return live, rows.Err()
}
