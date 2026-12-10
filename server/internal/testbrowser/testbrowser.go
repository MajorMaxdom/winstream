// Package testbrowser prepares throw-away browser profiles for tests.
package testbrowser

import (
	"os"
	"path/filepath"
)

// Profile creates an empty profile folder. With a fresh profile, Edge and Chrome try to sign in to Windows with an
// empty password to find out whether the account has one. Ten of these failed sign-ins within ten minutes lock the
// Windows account, RDP included. The stored result below makes them skip it: "not empty", checked far in the future.
func Profile(prefix string) (string, error) {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", err
	}
	const state = `{"password_manager":{"os_password_blank":false,"os_password_last_changed":"99999999999999999"}}`
	return dir, os.WriteFile(filepath.Join(dir, "Local State"), []byte(state), 0o600)
}
