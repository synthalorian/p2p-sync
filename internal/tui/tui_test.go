package tui

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"testing"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = old
	}()

	fn()

	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	os.Stdout = old
	out, err := io.ReadAll(r)
	if closeErr := r.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return string(out)
}

func TestTUIStatusReflectsAddAndRemove(t *testing.T) {
	tr := New()
	if len(tr.peers) != 0 || len(tr.events) != 0 {
		t.Fatalf("New() state = peers %v, events %v; want empty", tr.peers, tr.events)
	}
	if got := captureStdout(t, tr.Status); got != "Peers: []\n" {
		t.Fatalf("initial Status() output = %q, want %q", got, "Peers: []\n")
	}

	if got := captureStdout(t, func() { tr.AddPeer("alpha") }); got != "[peer] alpha connected\n" {
		t.Fatalf("AddPeer output = %q", got)
	}
	if got := captureStdout(t, func() { tr.AddPeer("beta") }); got != "[peer] beta connected\n" {
		t.Fatalf("AddPeer output = %q", got)
	}
	if got := captureStdout(t, func() { tr.AddPeer("gamma") }); got != "[peer] gamma connected\n" {
		t.Fatalf("AddPeer output = %q", got)
	}
	if got := captureStdout(t, tr.Status); got != "Peers: [alpha beta gamma]\n" {
		t.Fatalf("Status() output = %q, want %q", got, "Peers: [alpha beta gamma]\n")
	}

	if got := captureStdout(t, func() { tr.RemovePeer("beta") }); got != "[peer] beta disconnected\n" {
		t.Fatalf("RemovePeer output = %q", got)
	}
	if !slices.Equal(tr.peers, []string{"alpha", "gamma"}) {
		t.Fatalf("after removing middle peer, peers = %v, want [alpha gamma]", tr.peers)
	}

	tr.RemovePeer("absent")
	if !slices.Equal(tr.peers, []string{"alpha", "gamma"}) {
		t.Fatalf("after removing absent peer, peers = %v, want [alpha gamma]", tr.peers)
	}

	tr.RemovePeer("alpha")
	tr.RemovePeer("gamma")
	if len(tr.peers) != 0 {
		t.Fatalf("after removing all peers, peers = %v, want empty", tr.peers)
	}
	if got := captureStdout(t, tr.Status); got != "Peers: []\n" {
		t.Fatalf("Status() after removals = %q, want %q", got, "Peers: []\n")
	}
}

func TestTUILogEventKeepsLatest100InOrder(t *testing.T) {
	tr := New()
	if got := captureStdout(t, func() { tr.LogEvent("event-000") }); got != "[sync] event-000\n" {
		t.Fatalf("LogEvent output = %q, want %q", got, "[sync] event-000\n")
	}
	if !slices.Equal(tr.events, []string{"event-000"}) {
		t.Fatalf("events after first log = %v", tr.events)
	}

	for i := 1; i < 100; i++ {
		tr.LogEvent(fmt.Sprintf("event-%03d", i))
	}
	if len(tr.events) != 100 {
		t.Fatalf("len(events) at capacity = %d, want 100", len(tr.events))
	}
	if tr.events[0] != "event-000" || tr.events[99] != "event-099" {
		t.Fatalf("events at capacity endpoints = %q, %q", tr.events[0], tr.events[99])
	}

	for i := 100; i < 125; i++ {
		tr.LogEvent(fmt.Sprintf("event-%03d", i))
	}
	if len(tr.events) != 100 {
		t.Fatalf("len(events) after overflow = %d, want 100", len(tr.events))
	}
	for i := 0; i < 100; i++ {
		want := fmt.Sprintf("event-%03d", i+25)
		if tr.events[i] != want {
			t.Fatalf("events[%d] = %q, want %q", i, tr.events[i], want)
		}
	}
}

func TestTUIConcurrentUpdatesPreserveCounts(t *testing.T) {
	tr := New()
	const goroutines = 8
	const perGoroutine = 40

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				tr.AddPeer(fmt.Sprintf("peer-%d-%d", g, i))
				tr.LogEvent(fmt.Sprintf("sync-%d-%d", g, i))
			}
		}(g)
	}
	wg.Wait()

	if len(tr.peers) != goroutines*perGoroutine {
		t.Fatalf("len(peers) = %d, want %d", len(tr.peers), goroutines*perGoroutine)
	}
	if len(tr.events) != 100 {
		t.Fatalf("len(events) = %d, want ring capacity 100", len(tr.events))
	}
}
