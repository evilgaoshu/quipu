package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// StateDir is the per-session upload state directory inside the home.
const StateDir = "hook-state"

// sessionState is the upload offset and last uploaded rule-file snapshot
// hashes of one session.
type sessionState struct {
	path       string
	Harness    string `json:"harness"`
	SessionID  string `json:"session_id"`
	Transcript string `json:"transcript"`
	Offset     int64  `json:"offset"`
	// ContextHashes maps each uploaded rule file to the hash of its raw content,
	// so an unchanged file is skipped before it is redacted.
	ContextHashes map[string]string `json:"context_hashes,omitempty"`
	// ContextRetryAt delays the next rule file upload after the server did not
	// store one (capture off, or a server without snapshot support).
	ContextRetryAt time.Time `json:"context_retry_at,omitzero"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func statePath(home string, h harness.Name, sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(home, StateDir, string(h)+"-"+hex.EncodeToString(sum[:12])+".json")
}

func loadState(home string, h harness.Name, sessionID string) *sessionState {
	st := &sessionState{path: statePath(home, h, sessionID), Harness: string(h), SessionID: sessionID}
	if b, err := os.ReadFile(st.path); err == nil {
		_ = json.Unmarshal(b, st)
	}
	return st
}

// save writes the state atomically (rename), mode 0600.
func (s *sessionState) save() error {
	s.UpdatedAt = time.Now().UTC()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// cleanupStates removes state files untouched for longer than maxAge.
func cleanupStates(home string, maxAge time.Duration) {
	dir := filepath.Join(home, StateDir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// LogFile is the hook client's error log inside the home.
const LogFile = "hook.log"

const maxLogBytes = 1 << 20

// logger appends to ~/.quipu/hook.log (rotated to hook.log.1 at 1 MiB).
// Hooks must not write to stderr/stdout: harnesses may show or parse it.
type logger struct {
	path  string
	debug bool
	mu    sync.Mutex
}

func newLogger(home string, debug bool) *logger {
	return &logger{path: filepath.Join(home, LogFile), debug: debug}
}

func (l *logger) errorf(format string, args ...any) { l.write("ERROR", format, args...) }

func (l *logger) debugf(format string, args ...any) {
	if l.debug {
		l.write("DEBUG", format, args...)
	}
}

func (l *logger) write(level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return
	}
	if st, err := os.Stat(l.path); err == nil && st.Size() > maxLogBytes {
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s %s\n", time.Now().UTC().Format(time.RFC3339Nano), level, fmt.Sprintf(format, args...))
}
