//go:build unix

package sync

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestScanSkipsFIFOWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Stop()

	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	type result struct {
		names []string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		files, err := s.Scan()
		names := make([]string, 0, len(files))
		for _, f := range files {
			names = append(names, f.Name)
		}
		done <- result{names: names, err: err}
	}()

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Scan: %v", r.err)
		}
		for _, name := range r.names {
			if name == "pipe" {
				t.Fatal("Scan included FIFO pipe")
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Scan blocked on FIFO")
	}
}
