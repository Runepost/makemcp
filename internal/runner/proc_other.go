//go:build !unix

package runner

import "os/exec"

// makemcp relies on POSIX process groups; other platforms only get a
// best-effort kill of the direct child and cannot find leftover processes.

func setProcessGroup(*exec.Cmd) {}

func signalGroup(cmd *exec.Cmd, _ bool) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func groupAlive(*exec.Cmd) bool { return false }
