package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPairPhoneInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phone")
	t.Setenv("WDM_PAIR_PHONE_FILE", path)
	for _, tt := range []struct{ input, want string }{
		{" +12025550199\n", "12025550199"},
		{"0000000", ""},
		{"+1 2025550199", ""},
		{"123456", ""},
	} {
		if err := os.WriteFile(path, []byte(tt.input), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := loadPairPhone()
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Fatalf("unexpected validation for %q: %q, %v", tt.input, got, err)
		}
	}
}
