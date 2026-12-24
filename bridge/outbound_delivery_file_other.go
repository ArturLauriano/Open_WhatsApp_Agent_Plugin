//go:build !windows

package main

import (
	"os"
	"path/filepath"
)

// The per-message retry budget must not be reset by a process or machine crash.
func replaceDeliveryFile(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
