package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// All native Windows bridge modes share a lock next to the configured message
// store, even when the recovery pairing uses a different session database.
// The OS releases the byte-range lock if the process exits unexpectedly.
func lockConnection(ctx context.Context, messagesDB string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 200*time.Second)
	defer cancel()
	path := filepath.Join(filepath.Dir(messagesDB), ".whatsapp-connection.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errors.New("cannot open WhatsApp connection lock")
	}
	var offset windows.Overlapped
	h := windows.Handle(f.Fd())
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			break
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	_ = f.Close()
	return nil, errors.New("WhatsApp connection lock unavailable; no connection opened")
}
