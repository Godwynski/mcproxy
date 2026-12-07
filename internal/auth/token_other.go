//go:build !windows

package auth

import "os"

func createTokenFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

func protectTokenFile(path string) error {
	return os.Chmod(path, 0o600)
}
