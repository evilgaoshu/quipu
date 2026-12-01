// Package backup implements online-safe SQLite backups, validated restores,
// scheduled snapshot retention, and backup status reporting.
package backup

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// StatusFileName is the JSON status file stored inside the Quipu home
// directory (mode 0600) so `quipu doctor` can report the last backup outcome
// even if the database is unavailable or a backup failed.
const StatusFileName = "backup-status.json"

// Status describes the latest backup attempt and the latest successful backup.
type Status struct {
	LastAttemptAt   *time.Time `json:"last_attempt_at,omitempty"`
	LastSource      string     `json:"last_source,omitempty"` // "scheduled" | "manual"
	LastOK          bool       `json:"last_ok"`
	LastError       string     `json:"last_error,omitempty"`
	LastErrorAt     *time.Time `json:"last_error_at,omitempty"`
	LastSuccessAt   *time.Time `json:"last_success_at,omitempty"`
	LastSuccessPath string     `json:"last_success_path,omitempty"`
	LastSizeBytes   int64      `json:"last_size_bytes,omitempty"`
	LastDurationMS  int64      `json:"last_duration_ms,omitempty"`
	RetainedCount   int        `json:"retained_count,omitempty"`
}

// StatusPath returns the path to the backup status file inside home.
func StatusPath(home string) string {
	return filepath.Join(home, StatusFileName)
}

// ReadStatus reads the recorded backup status from home. It returns (nil, nil)
// when no status file exists yet.
func ReadStatus(home string) (*Status, error) {
	b, err := os.ReadFile(StatusPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: read status: %w", err)
	}
	var st Status
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("backup: parse status: %w", err)
	}
	return &st, nil
}

func recordStatus(home, source string, res *BackupResult, retained int, runErr error, at time.Time) error {
	if home == "" {
		return nil
	}
	st, err := ReadStatus(home)
	if err != nil || st == nil {
		st = &Status{}
	}
	t := at.UTC()
	st.LastAttemptAt = &t
	st.LastSource = source
	if runErr != nil {
		st.LastOK = false
		st.LastError = runErr.Error()
		st.LastErrorAt = &t
	} else {
		st.LastOK = true
		st.LastError = ""
		st.LastSuccessAt = &t
		if res != nil {
			st.LastSuccessPath = res.Path
			st.LastSizeBytes = res.SizeBytes
			st.LastDurationMS = res.DurationMS
		}
		if retained >= 0 {
			st.RetainedCount = retained
		}
	}
	return writeStatusFile(home, st)
}

func writeStatusFile(home string, st *Status) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("backup: create status dir: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("backup: encode status: %w", err)
	}
	data = append(data, '\n')
	tmp := filepath.Join(home, fmt.Sprintf(".%s.%s.tmp", StatusFileName, randomHex(8)))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("backup: create temp status file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: write status: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: sync status: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: close status: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: chmod status: %w", err)
	}
	if err := os.Rename(tmp, StatusPath(home)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: rename status: %w", err)
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
