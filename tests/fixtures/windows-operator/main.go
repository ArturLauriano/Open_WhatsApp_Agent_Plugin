// This fixture records only the hash of its synthetic input. It cannot send.
package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func main() {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 8192))
	if err != nil || len(os.Args) != 2 {
		os.Exit(2)
	}
	journal := os.Getenv("WDM_OUTBOUND_JOURNAL")
	if filepath.Base(journal) != "outbound" || filepath.Dir(journal) != os.Getenv("WDM_TEST_ROOT") || os.Getenv("WDM_ON_DEMAND_ROOT") != os.Getenv("WDM_TEST_ROOT") {
		os.Exit(3)
	}
	fmt.Printf("%s %x\n", os.Args[1], sha256.Sum256(data))
	os.Exit(17)
}
