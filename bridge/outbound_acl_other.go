//go:build !windows

package main

import (
	"errors"
	"os"
)

func privateStagedMode(info os.FileInfo) bool {
	return info.Mode().Perm()&0077 == 0
}

func openPrivateStaging(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !privateStagedMode(info) {
		return nil, errors.New("insecure staging folder")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !privateStagedMode(opened) {
		_ = f.Close()
		return nil, errors.New("staging folder changed")
	}
	return f, nil
}

func openPrivateStagedFile(root *os.Root, _, name string) (*os.File, error) {
	return root.Open(name)
}
