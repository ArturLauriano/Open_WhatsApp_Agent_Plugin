//go:build !windows

package main

import "context"

// Linux operator and gateway launchers already serialize via flock.
func lockConnection(context.Context, string) (func(), error) {
	return func() {}, nil
}
