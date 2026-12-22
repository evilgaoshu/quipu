//go:build unix

package harness

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLookupSkillFileIgnoresFIFO(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, ".claude", "skills", "pipe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "SKILL.md"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan bool, 1)
	go func() {
		_, ok := LookupSkillFile(ClaudeCode, repo, repo, "", "pipe")
		done <- ok
	}()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("a FIFO must not count as a skill file")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lookup blocked on a FIFO")
	}
}
