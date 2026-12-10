package mediaoutput

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSharedDirectoryConcurrentSTRM(t *testing.T) {
	name := filepath.Join(t.TempDir(), "movie.strm")
	const base = "https://media.example"
	routes := []string{"/api/stream/115/1?token=first", "/api/stream/quark/1?token=second"}
	type result struct {
		route   string
		created bool
		err     error
	}
	ready := make(chan struct{})
	results := make(chan result, 2)
	for _, route := range routes {
		go func() {
			<-ready
			created, err := writeSTRM(name, base, route, "")
			results <- result{route, created, err}
		}()
	}
	close(ready)
	first, second := <-results, <-results
	if !first.created {
		first, second = second, first
	}
	if !first.created || first.err != nil || second.created || !errors.Is(second.err, errSTRMConflict) {
		t.Fatal(first, second)
	}
	body, err := os.ReadFile(name)
	if err != nil || string(body) != base+first.route+"\n" {
		t.Fatal(string(body), err)
	}
	if created, err := writeSTRM(name, base, first.route, ""); err != nil || created {
		t.Fatal(created, err)
	}
	// An address or signature change still belongs to the same confirmed source.
	if created, err := writeSTRM(name, "https://new.example/mediahub", first.route, ""); err != nil || !created {
		t.Fatal(created, err)
	}
	if created, err := writeSTRM(name, base, first.route+"updated", first.route); err != nil || !created {
		t.Fatal(created, err)
	}
}

func TestSharedDirectoryKeepsManualSTRM(t *testing.T) {
	name := filepath.Join(t.TempDir(), "movie.strm")
	const route = "/api/stream/115/1?token=signed"
	const manual = "https://player.example/watch?redirect=" + route + "\n"
	if err := os.WriteFile(name, []byte(manual), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSTRM(name, "https://media.example", route, ""); !errors.Is(err, errSTRMConflict) {
		t.Fatal(err)
	}
	body, err := os.ReadFile(name)
	if err != nil || string(body) != manual {
		t.Fatal(string(body), err)
	}
}
