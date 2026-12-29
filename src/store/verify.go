package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/Voyrox/Parallax/src/core"
)

type Verification struct {
	Modules     int `json:"modules"`
	Jobs        int `json:"jobs"`
	Checkpoints int `json:"checkpoints"`
}

func (s *Store) Verify() (Verification, error) {
	var out Verification
	err := s.transaction(func(tx *sql.Tx) error {
		var integrity string
		if err := tx.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
			return err
		}
		if integrity != "ok" {
			return fmt.Errorf("SQLite integrity: %s", integrity)
		}
		rows, err := tx.Query("SELECT digest,language,blob FROM modules")
		if err != nil {
			return err
		}
		for rows.Next() {
			var digest, language, blob string
			if err = rows.Scan(&digest, &language, &blob); err != nil {
				rows.Close()
				return err
			}
			raw, err := s.blobs.get(blob, core.MaxModule)
			if err != nil {
				rows.Close()
				return err
			}
			if core.ModuleDigest(language, raw) != digest {
				rows.Close()
				return errors.New("corrupt module")
			}
			out.Modules++
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		rows, err = tx.Query("SELECT " + jobColumns + " FROM jobs")
		if err != nil {
			return err
		}
		var records []jobRecord
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				rows.Close()
				return err
			}
			records = append(records, j)
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, j := range records {
			if _, err = s.hydrate(tx, j); err != nil {
				return fmt.Errorf("job %s: %w", j.ID, err)
			}
			out.Jobs++
		}
		rows, err = tx.Query("SELECT c.digest,c.size,c.version,c.module,c.input_digest,c.generation,j.module,j.input_digest,j.generation FROM checkpoints c JOIN jobs j ON j.id=c.job_id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var digest, module, input, jmodule, jinput string
			var size, version int
			var generation, jgeneration uint64
			if err = rows.Scan(&digest, &size, &version, &module, &input, &generation, &jmodule, &jinput, &jgeneration); err != nil {
				return err
			}
			if version != 1 || size < 0 || size > core.MaxState || module != jmodule || input != jinput || generation == 0 || generation > jgeneration {
				return errors.New("invalid checkpoint envelope")
			}
			raw, err := s.blobs.get(digest, core.MaxState)
			if err != nil {
				return err
			}
			if len(raw) != size {
				return errors.New("checkpoint size mismatch")
			}
			out.Checkpoints++
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) Ready() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.Ping(); err != nil {
		return err
	}
	info, err := os.Stat(s.blobs.dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("blob directory unavailable")
	}
	return nil
}

type Metrics struct {
	Running     int64
	Completed   int64
	Failed      int64
	Checkpoints int64
	ActiveNodes int
}

func (s *Store) Metrics() (Metrics, error) {
	var out Metrics
	err := s.transaction(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT COUNT(*) FILTER(WHERE status='running'),COUNT(*) FILTER(WHERE status='completed'),COUNT(*) FILTER(WHERE status='failed') FROM jobs").Scan(&out.Running, &out.Completed, &out.Failed); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT COUNT(*) FROM checkpoints").Scan(&out.Checkpoints); err != nil {
			return err
		}
		for id := range s.nodes {
			if s.available(id) {
				out.ActiveNodes++
			}
		}
		return nil
	})
	return out, err
}
