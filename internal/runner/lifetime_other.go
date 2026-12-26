//go:build !windows

package runner

import "os"

// Linux configures the parent death signal before the child starts.
func trackChild(*os.Process) (func(), error) { return func() {}, nil }
