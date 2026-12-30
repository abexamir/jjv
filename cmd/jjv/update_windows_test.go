package main

import (
	"os"
	"testing"
)

// Updating while the tunnel runs must work, and the tunnel must still be recognised.
func TestReplaceRunningBinary(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := replaceBinary(exe, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Error("the binary was not replaced")
	}
	if !isDaemon(os.Getpid()) {
		t.Error("the running process is no longer recognised")
	}
}
