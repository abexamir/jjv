package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateDownload(t *testing.T) {
	sum := sha256.Sum256([]byte("binary"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.Redirect(w, r, "/tag/v9.9.9", http.StatusFound)
		case "/SHA256SUMS":
			fmt.Fprintf(w, "%x  good\n%x  bad\n", sum, sum)
		case "/good":
			fmt.Fprint(w, "binary")
		case "/bad":
			fmt.Fprint(w, "tampered")
		}
	}))
	defer srv.Close()

	if tag, err := latestTag(srv.Client(), srv.URL); err != nil || tag != "v9.9.9" {
		t.Errorf("latest: %q, %v", tag, err)
	}
	if b, err := fetchRelease(srv.Client(), srv.URL+"/", "good"); err != nil || string(b) != "binary" {
		t.Errorf("good: %q, %v", b, err)
	}
	for _, name := range []string{"bad", "missing"} {
		if _, err := fetchRelease(srv.Client(), srv.URL+"/", name); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReplaceBinary(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "jjv")
	os.WriteFile(exe, []byte("v1"), 0o755)
	for _, v := range []string{"v2", "v3"} { // twice: the second run meets a leftover .old
		if err := replaceBinary(exe, []byte(v)); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(exe); string(b) != v {
			t.Fatalf("got %q, want %q", b, v)
		}
	}
}

func TestCompletionCoversUsage(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range subcommands {
		if !strings.Contains(string(src), `case "`+c.name+`"`) {
			t.Errorf("%s is not a command", c.name)
		}
	}
	for _, line := range strings.Split(string(src), "\n") {
		name, ok := strings.CutPrefix(line, "\tcase \"")
		if !ok || strings.HasPrefix(name, "__") {
			continue
		}
		name, _, _ = strings.Cut(name, `"`)
		if !strings.Contains(completionScript("bash"), name) {
			t.Errorf("%s has no completion", name)
		}
	}
}
