package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Identify the server and session bundle by content, independent of their paths.
func (b *Build) Prepare() error {
	if b.Name == "" || len(b.Name) > 48 || strings.ContainsAny(b.Name, "\r\n\x00") {
		return errors.New("invalid build label")
	}
	var err error
	b.Browser, err = exec.LookPath(b.Browser)
	if err != nil {
		return err
	}
	b.SFU, err = exec.LookPath(b.SFU)
	if err != nil {
		return err
	}
	b.Script, err = filepath.Abs(b.Script)
	if err != nil {
		return err
	}
	hash := sha256.New()
	for _, file := range []string{b.SFU, b.Script} {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		hash.Write(h.Sum(nil))
	}
	b.Revision = hex.EncodeToString(hash.Sum(nil))[:16]
	return nil
}
