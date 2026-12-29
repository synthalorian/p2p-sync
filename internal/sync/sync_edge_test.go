package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/synth/p2p-sync/internal/transport"
)

func waitForWatchExit(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not exit within timeout")
	}
}

func TestNewMissingPathAndUncleanDir(t *testing.T) {
	base := t.TempDir()
	s, err := New(filepath.Join(base, "missing"))
	if err == nil || s != nil {
		if s != nil {
			s.Stop()
		}
		t.Fatalf("New on missing directory returned s=%v err=%v, want error", s, err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("New missing dir error = %v, want wrapping os.ErrNotExist", err)
	}

	if err := os.Mkdir(filepath.Join(base, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("cleaned path content")
	if err := os.WriteFile(filepath.Join(base, "top.txt"), content, 0600); err != nil {
		t.Fatal(err)
	}

	s, err = New(filepath.Join(base, "sub", ".."))
	if err != nil {
		t.Fatalf("New with unclean path: %v", err)
	}
	defer s.Stop()
	if !filepath.IsAbs(s.Dir) || filepath.Clean(s.Dir) != filepath.Clean(base) {
		t.Fatalf("s.Dir = %q, want cleaned absolute %q", s.Dir, filepath.Clean(base))
	}
	files, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(files) != 1 || files[0].Name != "top.txt" {
		t.Fatalf("Scan files = %+v, want top.txt", files)
	}
}

func TestScanEmptyAndSortedHashes(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Stop()

	files, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan empty dir: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("Scan empty dir returned %d files: %+v", len(files), files)
	}

	large := make([]byte, 100000)
	for i := range large {
		large[i] = byte(i % 251)
	}
	contents := map[string][]byte{
		"z-last.txt":  []byte("z-content"),
		"a-first.txt": {},
		"m-large.bin": large,
	}
	for _, name := range []string{"z-last.txt", "a-first.txt", "m-large.bin"} {
		if err := os.WriteFile(filepath.Join(dir, name), contents[name], 0600); err != nil {
			t.Fatal(err)
		}
	}

	files, err = s.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	wantNames := []string{"a-first.txt", "m-large.bin", "z-last.txt"}
	if len(files) != len(wantNames) {
		t.Fatalf("got %d files, want %d: %+v", len(files), len(wantNames), files)
	}
	for i, name := range wantNames {
		sum := sha256.Sum256(contents[name])
		want := transport.FileInfo{
			Name: name,
			Hash: hex.EncodeToString(sum[:]),
			Size: int64(len(contents[name])),
		}
		if files[i] != want {
			t.Fatalf("files[%d] = %+v, want %+v", i, files[i], want)
		}
	}
}

func TestHashFileErrors(t *testing.T) {
	dir := t.TempDir()
	hash, size, err := hashFile(filepath.Join(dir, "absent.bin"))
	if err == nil || hash != "" || size != 0 {
		t.Fatalf("hashFile missing: hash=%q size=%d err=%v, want empty hash, 0 size, error", hash, size, err)
	}

	hash, size, err = hashFile(dir)
	if err == nil || hash != "" || size != 0 {
		t.Fatalf("hashFile on directory: hash=%q size=%d err=%v, want read error and zero results", hash, size, err)
	}
}

func TestScanReturnsErrorWhenDirRemoved(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "watchdir")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Stop()

	if err := os.Remove(dir); err != nil {
		t.Fatalf("remove watched dir: %v", err)
	}
	files, err := s.Scan()
	if err == nil {
		t.Fatalf("Scan after directory removal succeeded: %+v", files)
	}
	if len(files) != 0 {
		t.Fatalf("Scan on error returned non-empty files: %+v", files)
	}
}

func TestWatchOpFiltering(t *testing.T) {
	dir := t.TempDir()
	content := []byte("watched file body")
	if err := os.WriteFile(filepath.Join(dir, "doc.txt"), content, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	wantFiles := []transport.FileInfo{{
		Name: "doc.txt",
		Hash: hex.EncodeToString(sum[:]),
		Size: int64(len(content)),
	}}

	events := make(chan fsnotify.Event, 16)
	events <- fsnotify.Event{Op: fsnotify.Chmod}
	events <- fsnotify.Event{Op: fsnotify.Write}
	events <- fsnotify.Event{Op: fsnotify.Chmod}
	events <- fsnotify.Event{Op: fsnotify.Create}
	events <- fsnotify.Event{Op: fsnotify.Remove}
	events <- fsnotify.Event{Op: fsnotify.Rename}
	events <- fsnotify.Event{Op: fsnotify.Chmod}
	close(events)

	var calls [][]transport.FileInfo
	s := &Sync{
		Dir:     dir,
		watcher: &fsnotify.Watcher{Events: events},
		stop:    make(chan struct{}),
		OnChange: func(files []transport.FileInfo) {
			calls = append(calls, files)
		},
	}

	waitForWatchExit(t, s.watch)

	if len(calls) != 4 {
		t.Fatalf("OnChange called %d times, want 4 (Chmod ignored)", len(calls))
	}
	for i, got := range calls {
		if !reflect.DeepEqual(got, wantFiles) {
			t.Fatalf("OnChange call %d files = %+v, want %+v", i, got, wantFiles)
		}
	}
}

func TestWatchSurvivesErrorEvents(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}

	events := make(chan fsnotify.Event, 4)
	errs := make(chan error, 1)
	errs <- errors.New("synthetic watcher overflow")
	events <- fsnotify.Event{Op: fsnotify.Write}
	close(events)

	calls := 0
	s := &Sync{
		Dir:     dir,
		watcher: &fsnotify.Watcher{Events: events, Errors: errs},
		stop:    make(chan struct{}),
		OnChange: func(files []transport.FileInfo) {
			calls++
		},
	}

	waitForWatchExit(t, s.watch)
	if calls != 1 {
		t.Fatalf("OnChange called %d times after error event, want 1", calls)
	}
}

func TestWatchExitPaths(t *testing.T) {
	t.Run("stop channel closes loop", func(t *testing.T) {
		stop := make(chan struct{})
		close(stop)
		s := &Sync{
			Dir:     t.TempDir(),
			watcher: &fsnotify.Watcher{Events: make(chan fsnotify.Event)},
			stop:    stop,
		}
		waitForWatchExit(t, s.watch)
	})

	t.Run("closed errors channel exits loop", func(t *testing.T) {
		errs := make(chan error)
		close(errs)
		s := &Sync{
			Dir:     t.TempDir(),
			watcher: &fsnotify.Watcher{Events: make(chan fsnotify.Event), Errors: errs},
			stop:    make(chan struct{}),
		}
		waitForWatchExit(t, s.watch)
	})

	t.Run("nil OnChange does not panic on change events", func(t *testing.T) {
		events := make(chan fsnotify.Event, 2)
		events <- fsnotify.Event{Op: fsnotify.Write}
		events <- fsnotify.Event{Op: fsnotify.Create}
		close(events)
		s := &Sync{
			Dir:     t.TempDir(),
			watcher: &fsnotify.Watcher{Events: events},
			stop:    make(chan struct{}),
		}
		waitForWatchExit(t, s.watch)
	})

	t.Run("Scan failure suppresses OnChange", func(t *testing.T) {
		parent := t.TempDir()
		dir := filepath.Join(parent, "deleted-before-watch")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		events := make(chan fsnotify.Event, 2)
		events <- fsnotify.Event{Op: fsnotify.Write}
		events <- fsnotify.Event{Op: fsnotify.Remove}
		close(events)
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}

		calls := 0
		s := &Sync{
			Dir:     dir,
			watcher: &fsnotify.Watcher{Events: events},
			stop:    make(chan struct{}),
			OnChange: func(files []transport.FileInfo) {
				calls++
			},
		}
		waitForWatchExit(t, s.watch)
		if calls != 0 {
			t.Fatalf("OnChange called %d times despite Scan errors, want 0", calls)
		}
	})
}
