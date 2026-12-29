package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	stdsync "sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/synth/p2p-sync/internal/transport"
)

func TestScanRegularFiles(t *testing.T) {
	dir := t.TempDir()
	content := []byte("hello sync")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), content, 0600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "nested.txt"), []byte("nested"), 0600); err != nil {
		t.Fatal(err)
	}

	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Stop()

	files, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1: %+v", len(files), files)
	}
	sum := sha256.Sum256(content)
	if files[0].Name != "a.txt" || files[0].Size != int64(len(content)) || files[0].Hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("unexpected FileInfo: %+v", files[0])
	}
}

func TestScanSkipsSymlinksOutsideDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation on Windows requires elevated privileges")
	}
	dir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(dir, "dirlink")); err != nil {
		t.Fatalf("dir symlink: %v", err)
	}

	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Stop()

	files, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, f := range files {
		if f.Name == "link.txt" || f.Name == "dirlink" {
			t.Fatalf("Scan included symlink %q: %+v", f.Name, f)
		}
	}
}

func TestSyncStopIdempotent(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.Start()

	var wg stdsync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Stop()
		}()
	}
	wg.Wait()
	s.Stop()
}

func TestStartTwiceRunsSingleWatchLoop(t *testing.T) {
	dir := t.TempDir()
	events := make(chan fsnotify.Event, 2)
	events <- fsnotify.Event{Op: fsnotify.Write}
	events <- fsnotify.Event{Op: fsnotify.Write}

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	stop := make(chan struct{})
	var cleanupOnce stdsync.Once
	cleanup := func() {
		cleanupOnce.Do(func() {
			close(release)
			close(stop)
		})
	}
	defer cleanup()

	s := &Sync{
		Dir:     dir,
		watcher: &fsnotify.Watcher{Events: events},
		stop:    stop,
		OnChange: func(files []transport.FileInfo) {
			entered <- struct{}{}
			<-release
		},
	}

	var startWg stdsync.WaitGroup
	for i := 0; i < 8; i++ {
		startWg.Add(1)
		go func() {
			defer startWg.Done()
			s.Start()
		}()
	}
	startWg.Wait()
	s.Start()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("OnChange was not called after Start")
	}

	select {
	case <-entered:
		t.Fatal("second OnChange started while first callback was still blocked; Start spawned concurrent watch loops")
	case <-time.After(500 * time.Millisecond):
	}
}

func TestNewRejectsNonDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "regular.txt")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(file)
	if err == nil {
		if s != nil {
			s.Stop()
		}
		t.Fatal("expected error when New is given a regular file, got nil")
	}
}
