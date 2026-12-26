package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lk-network-lab/internal/scenario"
)

func TestProcessHelper(t *testing.T) {
	switch os.Getenv("LAB_TASK_TEST_CHILD") {
	case "failure":
		os.Stderr.WriteString("panic: do-not-forward")
		os.Exit(2)
	case "wait":
		_, _ = os.Stdout.WriteString("ready")
		time.Sleep(8 * time.Second)
		os.Exit(0)
	}
}
func helper(t *testing.T, mode string) *process {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessHelper$")
	cmd.Env = envWithoutSecrets("LAB_TASK_TEST_CHILD=" + mode)
	p, err := launch(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p
}
func TestExitReasonDoesNotPublishChildOutput(t *testing.T) {
	p := helper(t, "failure")
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit")
	}
	msg := p.failure("fixture").Error()
	if strings.Contains(msg, "do-not-forward") || !strings.Contains(msg, "panic:") || !strings.Contains(msg, "2") {
		t.Fatal(msg)
	}
}
func TestStopOwnedProcessAndIsolateEnvironment(t *testing.T) {
	t.Setenv("LIVEKIT_API_SECRET", "sandbox-test-value")
	t.Setenv("OBSERVER_ADMIN_KEY", "sandbox-test-value")
	t.Setenv("QA_WORKER_SECRET", "sandbox-test-value")
	t.Setenv("GF_SECURITY_ADMIN_PASSWORD", "sandbox-test-value")
	if slices.ContainsFunc(envWithoutSecrets(), func(x string) bool { return strings.Contains(x, "sandbox-test-value") }) {
		t.Fatal("inherited a server credential")
	}
	p := helper(t, "wait")
	p.close()
	select {
	case <-p.done:
	default:
		t.Fatal("process still alive")
	}
	p.close()
}
func TestContentRevisionsAndInvalidPlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.js")
	os.WriteFile(path, []byte("one"), 0600)
	a := Build{Name: "one", Browser: os.Args[0], SFU: os.Args[0], Script: path}
	if err := a.Prepare(); err != nil {
		t.Fatal(err)
	}
	b := a
	b.Name = "two"
	if err := b.Prepare(); err != nil || b.Revision != a.Revision {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte("two"), 0600)
	if err := b.Prepare(); err != nil || b.Revision == a.Revision {
		t.Fatal(err)
	}
	if r, err := Run(context.Background(), a, scenario.Plan{}, nil); err == nil || r != nil {
		t.Fatal("invalid plan started")
	}
}
