package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeBridgeLockSerializesConnections(t *testing.T) {
	messagesDB := filepath.Join(t.TempDir(), "messages.db")
	release, err := lockConnection(context.Background(), messagesDB)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	second, err := lockConnection(ctx, messagesDB)
	if err == nil {
		second()
		t.Fatal("second bridge acquired an active installation lock")
	}

	release()
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	second, err = lockConnection(ctx, messagesDB)
	if err != nil {
		t.Fatal(err)
	}
	second()
}
