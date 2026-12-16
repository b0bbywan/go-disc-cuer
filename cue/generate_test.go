package cue

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.uploadedlobster.com/discid"

	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/types"
	"github.com/b0bbywan/go-disc-cuer/utils"
)

// issue9MBTOC is the MusicBrainz TOC of the disc from issue #9; discid.Parse
// turns it into a real disc so the whole flow runs without a drive.
const (
	issue9MBTOC  = "1 21 347590 150 15947 29333 47188 62249 81995 99079 118776 131854 146350 163525 182410 195995 209445 227574 243154 257085 272920 292952 308907 327349"
	issue9DiscID = "23121815"
)

// parsedDiscOpener builds a disc opener that parses a TOC string instead of
// reading physical hardware.
func parsedDiscOpener(toc string) Option {
	return withDiscOpener(func(string) (readableDisc, error) {
		return discid.Parse(toc)
	})
}

func TestGenerateEndToEnd(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	cfg := &config.Config{CacheLocation: cache}

	var gotData discData
	resolver := withResolver(func(_ context.Context, _ Options, d discData) (*types.DiscInfo, error) {
		gotData = d
		return &types.DiscInfo{
			Artist:       "Various",
			Title:        "NRJ Hits 2003",
			ReleaseDate:  "2003",
			Genre:        "Pop",
			Tracks:       []string{"Hey Ho", "Papi Chulo"},
			CoverArtPath: "/cover.jpg", // non-empty: skips the cover-art network call
		}, nil
	})

	g := New(cfg, parsedDiscOpener(issue9MBTOC), resolver)
	path, err := g.Generate(Options{})
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	// The disc id derived from the real TOC pipeline drives the cache path.
	want := utils.CachePlaylistPath(cache, issue9DiscID)
	if path != want {
		t.Fatalf("Generate() = %q, want %q", path, want)
	}

	// The resolver received the TOCs computed from the parsed disc.
	if gotData.id != issue9DiscID {
		t.Errorf("resolver disc id = %q, want %q", gotData.id, issue9DiscID)
	}
	if !strings.HasPrefix(gotData.gnuToc, issue9DiscID+" ") {
		t.Errorf("resolver gnu toc = %q, want prefix %q", gotData.gnuToc, issue9DiscID)
	}
	if gotData.mbToc != issue9MBTOC {
		t.Errorf("resolver mb toc = %q, want %q", gotData.mbToc, issue9MBTOC)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading sheet: %v", err)
	}
	for _, want := range []string{`TITLE "NRJ Hits 2003"`, `PERFORMER "Various"`, `TITLE "Hey Ho"`} {
		if !strings.Contains(string(content), want) {
			t.Errorf("sheet missing %q:\n%s", want, content)
		}
	}
}

func TestGenerateOverwrite(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	cfg := &config.Config{CacheLocation: cache}

	calls := 0
	g := New(cfg, parsedDiscOpener(issue9MBTOC), withResolver(func(_ context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
		calls++
		return &types.DiscInfo{Artist: "A", Title: "T", Tracks: []string{"x"}, CoverArtPath: "/c.jpg"}, nil
	}))

	// First run populates the cache.
	if _, err := g.Generate(Options{}); err != nil {
		t.Fatalf("first Generate() error = %v", err)
	}
	// Without Overwrite the cached sheet is returned without resolving again.
	if _, err := g.Generate(Options{}); err != nil {
		t.Fatalf("cached Generate() error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("resolver called %d times, want 1 (cache hit on second run)", calls)
	}
	// With Overwrite it regenerates.
	if _, err := g.Generate(Options{Overwrite: true}); err != nil {
		t.Fatalf("overwrite Generate() error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("resolver called %d times, want 2 (overwrite forces resolve)", calls)
	}
}

func TestGenerateOpenDiscError(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{CacheLocation: t.TempDir()}
	g := New(cfg, withDiscOpener(func(string) (readableDisc, error) {
		return nil, errors.New("no drive")
	}))

	if _, err := g.Generate(Options{}); err == nil {
		t.Fatal("expected error when the drive cannot be opened, got nil")
	}
}

func TestResolveResult(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	cfg := &config.Config{CacheLocation: cache}

	want := &types.DiscInfo{Artist: "A", Title: "T", Tracks: []string{"x"}, CoverArtPath: "/c.jpg"}
	g := New(cfg, parsedDiscOpener(issue9MBTOC), withResolver(func(_ context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
		return want, nil
	}))

	res, err := g.Resolve(context.Background(), Options{})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if res.ID != issue9DiscID {
		t.Errorf("Result.ID = %q, want %q", res.ID, issue9DiscID)
	}
	if wantPath := utils.CachePlaylistPath(cache, issue9DiscID); res.CuePath != wantPath {
		t.Errorf("Result.CuePath = %q, want %q", res.CuePath, wantPath)
	}
	if res.Info != want {
		t.Errorf("Result.Info = %+v, want %+v", res.Info, want)
	}

	// A cache hit keeps ID and CuePath and reads the metadata back from the
	// sheet, without resolving again.
	resolved := 0
	g = New(cfg, parsedDiscOpener(issue9MBTOC), withResolver(func(_ context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
		resolved++
		return want, nil
	}))
	cached, err := g.Resolve(context.Background(), Options{})
	if err != nil {
		t.Fatalf("cached Resolve() error = %v", err)
	}
	if resolved != 0 {
		t.Errorf("resolver called %d times on a cache hit, want 0", resolved)
	}
	if cached.ID != res.ID || cached.CuePath != res.CuePath {
		t.Errorf("cached Result = %+v, want ID/CuePath of %+v", cached, res)
	}
	if !reflect.DeepEqual(cached.Info, want) {
		t.Errorf("cached Result.Info = %+v, want %+v", cached.Info, want)
	}
}

func TestResolveReplacesUnusableCachedSheet(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		mode    os.FileMode
	}{
		{"corrupt", "", 0o644},
		{"permission denied", "TITLE \"stale\"\n  TRACK 01 AUDIO\n", 0o000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.mode == 0 && os.Geteuid() == 0 {
				t.Skip("root reads files whatever their mode")
			}
			cache := t.TempDir()
			path := utils.CachePlaylistPath(cache, issue9DiscID)
			if err := utils.CreateFolderIfNeeded(path); err != nil {
				t.Fatalf("creating cache dir: %v", err)
			}
			if err := os.WriteFile(path, []byte(tt.content), tt.mode); err != nil {
				t.Fatalf("seeding sheet: %v", err)
			}

			want := &types.DiscInfo{Artist: "A", Title: "T", Tracks: []string{"x"}, CoverArtPath: "/c.jpg"}
			g := New(&config.Config{CacheLocation: cache}, parsedDiscOpener(issue9MBTOC), withResolver(func(_ context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
				return want, nil
			}))
			res, err := g.Resolve(context.Background(), Options{})
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			if res.Info != want {
				t.Errorf("Result.Info = %+v, want the fetched %+v", res.Info, want)
			}
			// The sheet was replaced, so the next call hits the cache.
			got, err := Read(path)
			if err != nil {
				t.Fatalf("Read() after Resolve error = %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("sheet on disk = %+v, want %+v", got, want)
			}
		})
	}
}

func TestResolveReturnsOtherReadErrors(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	// A folder in place of the sheet: fetching again could not replace it.
	if err := os.MkdirAll(utils.CachePlaylistPath(cache, issue9DiscID), 0o755); err != nil {
		t.Fatalf("creating folder: %v", err)
	}
	resolved := false
	g := New(&config.Config{CacheLocation: cache}, parsedDiscOpener(issue9MBTOC), withResolver(func(_ context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
		resolved = true
		return nil, errors.New("unexpected lookup")
	}))
	if _, err := g.Resolve(context.Background(), Options{}); err == nil {
		t.Fatal("Resolve() expected a read error, got nil")
	}
	if resolved {
		t.Error("the metadata should not be fetched when the sheet cannot be replaced")
	}
}

func TestResolveCancelledDuringLookup(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	cfg := &config.Config{CacheLocation: cache}
	g := New(cfg, parsedDiscOpener(issue9MBTOC), withResolver(func(ctx context.Context, _ Options, _ discData) (*types.DiscInfo, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}))

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	if _, err := g.Resolve(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Resolve() error = %v, want context.Canceled", err)
	}
	if utils.CheckIfPlaylistExists(utils.CachePlaylistPath(cache, issue9DiscID)) {
		t.Error("no sheet should be written after cancellation")
	}
}

func TestResolveAlreadyCancelled(t *testing.T) {
	t.Parallel()
	opened := false
	g := New(&config.Config{CacheLocation: t.TempDir()}, withDiscOpener(func(string) (readableDisc, error) {
		opened = true
		return discid.Parse(issue9MBTOC)
	}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Resolve(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Resolve() error = %v, want context.Canceled", err)
	}
	if opened {
		t.Error("the drive should not be read once ctx has ended")
	}
}

// closeSpy reports when the disc it wraps is closed.
type closeSpy struct {
	readableDisc
	closed chan struct{}
}

func (d closeSpy) Close() {
	d.readableDisc.Close()
	close(d.closed)
}

func TestResolveCancelledDuringDiscRead(t *testing.T) {
	t.Parallel()
	reading, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	g := New(&config.Config{CacheLocation: t.TempDir()}, withDiscOpener(func(string) (readableDisc, error) {
		close(reading)
		<-release // a drive that does not answer
		disc, err := discid.Parse(issue9MBTOC)
		return closeSpy{disc, closed}, err
	}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := g.Resolve(ctx, Options{})
		done <- err
	}()
	<-reading
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Resolve() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("Resolve() still waits for the drive after cancellation")
	}

	// The abandoned read ends later: its disc must still be released.
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the disc of an abandoned read was never closed")
	}
}
