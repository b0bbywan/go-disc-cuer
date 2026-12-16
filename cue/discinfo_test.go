package cue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/b0bbywan/go-disc-cuer/types"
)

func TestSelectDiscInfo(t *testing.T) {
	gnudb := &types.DiscInfo{ID: "gnudb-id", Artist: "GNUDB Artist", Title: "GNUDB Title"}
	mb := &types.DiscInfo{ID: "mb-id", Artist: "MB Artist", Title: "MB Title"}

	t.Run("both fail returns error", func(t *testing.T) {
		info, err := selectDiscInfo(nil, errors.New("gnudb down"), nil, errors.New("mb down"))
		if err == nil {
			t.Fatal("expected error when both sources fail")
		}
		if info != nil {
			t.Errorf("expected nil info on dual failure, got %+v", info)
		}
	})

	t.Run("gnudb preferred for body, mb id kept", func(t *testing.T) {
		info, err := selectDiscInfo(gnudb, nil, mb, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info.Artist != "GNUDB Artist" || info.Title != "GNUDB Title" {
			t.Errorf("expected GNUDB body, got artist=%q title=%q", info.Artist, info.Title)
		}
		if info.ID != "mb-id" {
			t.Errorf("expected MusicBrainz id %q for cover lookup, got %q", "mb-id", info.ID)
		}
	})

	t.Run("falls back to musicbrainz when gnudb fails", func(t *testing.T) {
		info, err := selectDiscInfo(nil, errors.New("gnudb down"), mb, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info.Artist != "MB Artist" || info.ID != "mb-id" {
			t.Errorf("expected MusicBrainz fallback, got %+v", info)
		}
	})

	t.Run("uses gnudb when musicbrainz fails", func(t *testing.T) {
		info, err := selectDiscInfo(gnudb, nil, nil, errors.New("mb down"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info.Artist != "GNUDB Artist" {
			t.Errorf("expected GNUDB body, got %+v", info)
		}
		// MusicBrainz failed, so its id must not clobber the existing one.
		if info.ID != "gnudb-id" {
			t.Errorf("expected gnudb id retained when mb fails, got %q", info.ID)
		}
	})
}

// answer is a lookup that returns info at once.
func answer(info *types.DiscInfo) lookup {
	return func(context.Context) (*types.DiscInfo, error) { return info, nil }
}

func TestLookupConcurrentlyRunsInParallel(t *testing.T) {
	t.Parallel()
	// Each lookup waits for the other to start: run one after the other, they
	// would never both answer.
	gnudbStarted, mbStarted := make(chan struct{}), make(chan struct{})
	waitFor := func(started, other chan struct{}, info *types.DiscInfo) lookup {
		return func(context.Context) (*types.DiscInfo, error) {
			close(started)
			select {
			case <-other:
				return info, nil
			case <-time.After(5 * time.Second):
				return nil, errors.New("the other lookup never started")
			}
		}
	}

	got, err := lookupConcurrently(context.Background(),
		waitFor(gnudbStarted, mbStarted, &types.DiscInfo{ID: "gnudb-id", Title: "From GNUDB"}),
		waitFor(mbStarted, gnudbStarted, &types.DiscInfo{ID: "mb-id", Title: "From MB"}),
	)
	if err != nil {
		t.Fatalf("lookupConcurrently() error = %v", err)
	}
	// selectDiscInfo's choice: the GNUDB body with the MusicBrainz id.
	if got.Title != "From GNUDB" || got.ID != "mb-id" {
		t.Errorf("lookupConcurrently() = %+v, want GNUDB body with MusicBrainz id", got)
	}
}

// TestLookupConcurrentlyCancelledAfterOneAnswer checks that an answer from one
// source is dropped when ctx ends before the other returns, and that the call
// waits for the slow lookup instead of leaving it running.
func TestLookupConcurrentlyCancelledAfterOneAnswer(t *testing.T) {
	t.Parallel()
	info := &types.DiscInfo{ID: "id", Title: "T", Tracks: []string{"x"}}
	for _, tt := range []struct {
		name string
		fast string // the source that answers before ctx ends
	}{
		{name: "gnudb answers", fast: "gnudb"},
		{name: "musicbrainz answers", fast: "musicbrainz"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			answered := make(chan struct{})
			fast := func(context.Context) (*types.DiscInfo, error) {
				defer close(answered)
				return info, nil
			}
			var slowReturned atomic.Bool
			slow := func(ctx context.Context) (*types.DiscInfo, error) {
				<-ctx.Done()
				defer slowReturned.Store(true)
				return nil, ctx.Err()
			}
			go func() {
				<-answered
				cancel()
			}()

			gnudbLookup, mbLookup := lookup(fast), lookup(slow)
			if tt.fast == "musicbrainz" {
				gnudbLookup, mbLookup = slow, fast
			}
			got, err := lookupConcurrently(ctx, gnudbLookup, mbLookup)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("lookupConcurrently() = %+v, %v; want context.Canceled", got, err)
			}
			if !slowReturned.Load() {
				t.Error("lookupConcurrently returned before the slow lookup did")
			}
		})
	}
}

func TestLookupConcurrentlyOneSourceFails(t *testing.T) {
	t.Parallel()
	fail := func(context.Context) (*types.DiscInfo, error) { return nil, errors.New("down") }

	got, err := lookupConcurrently(context.Background(), fail, answer(&types.DiscInfo{ID: "mb-id", Title: "From MB"}))
	if err != nil {
		t.Fatalf("one failed source must not be fatal, got %v", err)
	}
	if got.Title != "From MB" || got.ID != "mb-id" {
		t.Errorf("lookupConcurrently() = %+v, want the MusicBrainz answer", got)
	}
}
