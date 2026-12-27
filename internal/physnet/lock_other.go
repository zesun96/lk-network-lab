//go:build !linux

package physnet

import "os"

// Real commands fail closed outside Linux. The portable command generator
// and injected command runner are also used by workstation tests.
func lock(file *os.File) error { return nil }

func trusted(info os.FileInfo) bool { return true }
