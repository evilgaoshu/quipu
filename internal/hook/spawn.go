package hook

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

func spawnDetachedWorker(_ context.Context, req SpawnWorkerRequest) error {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "quipu"
	}
	args := []string{"extract-worker"}
	if req.Home != "" {
		args = append(args, "--home", req.Home)
	}
	if req.Harness != "" {
		args = append(args, "--harness", string(req.Harness))
	}
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Env = setEnv(os.Environ(), EnvHookDisable, "1")
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func setEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, e)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}
