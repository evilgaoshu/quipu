//go:build !unix

package hook

import "os/exec"

func detachProcess(_ *exec.Cmd) {}
