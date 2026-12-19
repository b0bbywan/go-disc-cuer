package cue

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
	"time"

	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/types"
	"github.com/b0bbywan/go-disc-cuer/utils"
)

// coverStub points coverArtURL at a local handler for the duration of a test.
func coverStub(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prev := coverArtURL
	coverArtURL = srv.URL
	t.Cleanup(func() { coverArtURL = prev })
}

func TestFetchCoverArt(t *testing.T) {
	cfg := &config.Config{AppName: "my-player", AppVersion: "1.2.0"}
	coverStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mb-123/front" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got, want := r.UserAgent(), cfg.GetUserAgent(); got != want {
			t.Errorf("User-Agent = %q, want %q", got, want)
		}
		if _, err := w.Write([]byte("JPEGDATA")); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	dst := filepath.Join(t.TempDir(), "cover.jpg")
	if err := fetchCoverArt(context.Background(), cfg, "mb-123", dst); err != nil {
		t.Fatalf("fetchCoverArt() error = %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("reading cover: %v", err)
	}
	if string(got) != "JPEGDATA" {
		t.Errorf("cover content = %q, want %q", got, "JPEGDATA")
	}
}

func TestFetchCoverArtStatusError(t *testing.T) {
	coverStub(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	})

	cfg := &config.Config{}
	dst := filepath.Join(t.TempDir(), "cover.jpg")
	if err := fetchCoverArt(context.Background(), cfg, "mb-123", dst); err == nil {
		t.Fatal("expected error on 404, got nil")
	}
	if _, err := os.Stat(dst); err == nil {
		t.Error("no file should be written on failure")
	}
}

func TestEnsureCoverArtSkipsWhenPresent(t *testing.T) {
	called := false
	coverStub(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	info := &types.DiscInfo{ID: "mb-123", CoverArtPath: "/already/set.jpg"}
	if err := ensureCoverArt(context.Background(), &config.Config{CacheLocation: t.TempDir()}, info, "disc-1"); err != nil {
		t.Fatalf("ensureCoverArt() error = %v", err)
	}

	if called {
		t.Error("ensureCoverArt should not hit the network when cover art is already set")
	}
	if info.CoverArtPath != "/already/set.jpg" {
		t.Errorf("CoverArtPath changed to %q", info.CoverArtPath)
	}
}

func TestEnsureCoverArtSetsPathOnSuccess(t *testing.T) {
	coverStub(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte("JPEGDATA")); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	cache := t.TempDir()
	id := "disc-1"
	// write() creates this folder in the real flow; do the same here.
	if err := utils.CreateFolderIfNeeded(utils.CacheCoverArtPath(cache, id)); err != nil {
		t.Fatalf("seeding cache dir: %v", err)
	}

	info := &types.DiscInfo{ID: "mb-123"}
	if err := ensureCoverArt(context.Background(), &config.Config{CacheLocation: cache}, info, id); err != nil {
		t.Fatalf("ensureCoverArt() error = %v", err)
	}

	want := utils.CacheCoverArtPath(cache, id)
	if info.CoverArtPath != want {
		t.Errorf("CoverArtPath = %q, want %q", info.CoverArtPath, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Errorf("expected cover file at %s: %v", want, err)
	}
}

func TestEnsureCoverArtNonFatalOnFailure(t *testing.T) {
	coverStub(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	})

	info := &types.DiscInfo{ID: "mb-123"}
	if err := ensureCoverArt(context.Background(), &config.Config{CacheLocation: t.TempDir()}, info, "disc-1"); err != nil {
		t.Fatalf("ensureCoverArt() error = %v", err)
	}

	// Failure is logged, not propagated; the path stays empty.
	if info.CoverArtPath != "" {
		t.Errorf("CoverArtPath should stay empty on failure, got %q", info.CoverArtPath)
	}
}

// hangingCoverStub points coverArtURL at a handler that sends nothing until the
// client gives up.
func hangingCoverStub(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	coverStub(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	})
	// Registered after coverStub, so it runs first and unblocks srv.Close.
	t.Cleanup(func() { close(done) })
}

// assertNoFiles fails if dir holds any file: no sheet, cover or temp file.
func assertNoFiles(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			t.Errorf("unexpected file left in cache: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
}

func TestEnsureCoverArtTimeoutNonFatal(t *testing.T) {
	hangingCoverStub(t)
	cache := t.TempDir()
	if err := utils.CreateFolderIfNeeded(utils.CacheCoverArtPath(cache, "disc-1")); err != nil {
		t.Fatalf("seeding cache dir: %v", err)
	}
	cfg := &config.Config{CacheLocation: cache, CoverArtTimeout: 50 * time.Millisecond}

	info := &types.DiscInfo{ID: "mb-123"}
	if err := ensureCoverArt(context.Background(), cfg, info, "disc-1"); err != nil {
		t.Fatalf("a timeout must not be fatal, got %v", err)
	}
	if info.CoverArtPath != "" {
		t.Errorf("CoverArtPath should stay empty on timeout, got %q", info.CoverArtPath)
	}
	assertNoFiles(t, cache)
}

func TestEnsureCoverArtCancelledIsFatal(t *testing.T) {
	hangingCoverStub(t)
	cache := t.TempDir()
	if err := utils.CreateFolderIfNeeded(utils.CacheCoverArtPath(cache, "disc-1")); err != nil {
		t.Fatalf("seeding cache dir: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	info := &types.DiscInfo{ID: "mb-123"}
	err := ensureCoverArt(ctx, &config.Config{CacheLocation: cache}, info, "disc-1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ensureCoverArt() error = %v, want context.Canceled", err)
	}
	assertNoFiles(t, cache)
}

func TestWriteAtomicFailureLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "cover.jpg")
	if err := writeAtomic(dst, iotest.ErrReader(errors.New("cut"))); err == nil {
		t.Fatal("expected the reader error, got nil")
	}
	assertNoFiles(t, dir)
}

// TestResolveCancelledDuringCoverArt checks that a sheet whose cover download
// was cut short by cancellation is not cached without its cover.
func TestResolveCancelledDuringCoverArt(t *testing.T) {
	hangingCoverStub(t)
	cache := t.TempDir()
	cfg := &config.Config{CacheLocation: cache}
	g := New(cfg, parsedDiscOpener(issue9MBTOC), withResolver(func(_ context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
		return &types.DiscInfo{ID: "mb-123", Artist: "A", Title: "T", Tracks: []string{"x"}}, nil
	}))

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	if _, err := g.Resolve(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Resolve() error = %v, want context.Canceled", err)
	}
	assertNoFiles(t, cache)
}
