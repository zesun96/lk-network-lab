package runner

import (
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Closing the last job handle must terminate only the enrolled child.
func TestJobRelease(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessHelper$")
	cmd.Env = envWithoutSecrets("LAB_TASK_TEST_CHILD=wait")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	closeJob, err := trackChild(cmd.Process)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	ready := make([]byte, 5)
	if _, err = io.ReadFull(out, ready); err != nil || string(ready) != "ready" {
		closeJob()
		_ = cmd.Wait()
		t.Fatal("child failed to start")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	// A Windows job can report exit code zero for terminated members.
	// The fixture sleeps for eight seconds after acknowledging readiness.
	closeJob()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("orphaned test process")
	}
}
