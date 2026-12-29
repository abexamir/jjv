package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/abexamir/jjv/internal/jjvapi"
)

func TestFindGroup(t *testing.T) {
	groups := []jjvapi.Group{
		{Code: "fra1", Name: "Frankfurt 1", Country: "Germany"},
		{Code: "fra10", Name: "Frankfurt 2", Country: "Germany"},
		{Code: "par1", Name: "Paris", Country: "France"},
	}
	for _, c := range []struct{ query, current, want string }{
		{"fra1", "", "fra1"}, // an exact code beats the partial match on fra10
		{"PARIS", "", "par1"},
		{"france", "", "par1"},
		{"", "frankfurt-2-fra10", "fra10"},
		{"germany", "", ""}, // ambiguous
		{"tokyo", "", ""},
		{"", "gone", ""},
	} {
		g, err := findGroup(groups, c.query, c.current)
		if g.Code != c.want || (err != nil) != (c.want == "") {
			t.Errorf("%q/%q: got %q, %v", c.query, c.current, g.Code, err)
		}
	}
}

func TestFetchGeoKeepsOldFilesOnBadChecksum(t *testing.T) {
	bad := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Ext(r.URL.Path) {
		case ".dat":
			fmt.Fprint(w, "new")
		default:
			sum := sha256.Sum256([]byte("new"))
			if bad && r.URL.Path == "/geosite.dat.sha256sum" {
				sum[0]++
			}
			fmt.Fprintf(w, "%x  file\n", sum)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	geoip := filepath.Join(dir, "geoip.dat")
	os.WriteFile(geoip, []byte("old"), 0o600)
	if err := fetchGeo(srv.Client(), srv.URL+"/", dir); err == nil {
		t.Fatal("bad checksum accepted")
	}
	if b, _ := os.ReadFile(geoip); string(b) != "old" {
		t.Fatalf("geoip.dat replaced: %q", b)
	}
	bad = false
	if err := fetchGeo(srv.Client(), srv.URL+"/", dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(geoip); string(b) != "new" {
		t.Fatalf("got %q", b)
	}
}
