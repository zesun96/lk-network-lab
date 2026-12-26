//go:build !linux

package runner

import "os/exec"

func isolate(cmd *exec.Cmd) {}
func terminate(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
