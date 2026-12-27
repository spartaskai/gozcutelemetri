//go:build !unix

package spool

import "os"

// The agent runs on Linux. These versions exist so that the package can be built and tested elsewhere.

func lockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
}

func syncDir(string) error { return nil }
