package musicbrainz

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/types"
)

// stubServer points mbURL at a local handler for the duration of a test.
func stubServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prev := mbURL
	mbURL = srv.URL
	t.Cleanup(func() { mbURL = prev })
}

const releaseJSON = `{
	"id": "mb-123",
	"title": "The Album",
	"date": "2020-05-01",
	"artist-credit": [{"name": "The Artist"}],
	"media": [{"tracks": [{"title": "First"}, {"title": "Second"}]}]
}`

func assertSampleRelease(t *testing.T, info *types.DiscInfo) {
	t.Helper()
	if info.ID != "mb-123" || info.Title != "The Album" || info.Artist != "The Artist" || info.ReleaseDate != "2020-05-01" {
		t.Errorf("unexpected disc info: %+v", info)
	}
	if len(info.Tracks) != 2 || info.Tracks[0] != "First" || info.Tracks[1] != "Second" {
		t.Errorf("unexpected tracks: %v", info.Tracks)
	}
}

func TestFetchReleaseByID(t *testing.T) {
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/release/mb-123") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if _, err := w.Write([]byte(releaseJSON)); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	info, err := FetchReleaseByID(context.Background(), &config.Config{}, "mb-123")
	if err != nil {
		t.Fatalf("FetchReleaseByID() error = %v", err)
	}
	assertSampleRelease(t, info)
}

func TestFetchReleaseByToc(t *testing.T) {
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte(`{"releases": [` + releaseJSON + `]}`)); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	info, err := FetchReleaseByToc(context.Background(), &config.Config{}, "1+2+3")
	if err != nil {
		t.Fatalf("FetchReleaseByToc() error = %v", err)
	}
	assertSampleRelease(t, info)
}

func TestFetchJSONUserAgent(t *testing.T) {
	cfg := &config.Config{AppName: "my-player", AppVersion: "1.2.0", GnuHelloEmail: "me@example.com"}
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.UserAgent(), cfg.GetUserAgent(); got != want {
			t.Errorf("User-Agent = %q, want %q", got, want)
		}
		if _, err := w.Write([]byte(releaseJSON)); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	if _, err := FetchReleaseByID(context.Background(), cfg, "mb-123"); err != nil {
		t.Fatalf("FetchReleaseByID() error = %v", err)
	}
}

func TestFetchReleaseByTocNoMatch(t *testing.T) {
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write([]byte(`{"releases": []}`)); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	if _, err := FetchReleaseByToc(context.Background(), &config.Config{}, "1+2+3"); err == nil {
		t.Fatal("expected error when no releases are returned, got nil")
	}
}

func TestFetchJSONStatusError(t *testing.T) {
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})

	if _, err := FetchReleaseByID(context.Background(), &config.Config{}, "mb-123"); err == nil {
		t.Fatal("expected error on non-200 status, got nil")
	}
}

// busyServer points mbURL at a handler that answers 503 with the given
// Retry-After to the first busy requests, then the release. It returns the
// number of requests received.
func busyServer(t *testing.T, busy int32, retryAfter string) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) <= busy {
			w.Header().Set("Retry-After", retryAfter)
			http.Error(w, `{"error": "busy"}`, http.StatusServiceUnavailable)
			return
		}
		if _, err := w.Write([]byte(releaseJSON)); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})
	return &requests
}

func TestFetchJSONBusy(t *testing.T) {
	for _, tt := range []struct {
		name         string
		busy         int32
		retryAfter   string
		wantRequests int32
		wantErr      bool
	}{
		{name: "answers on the last attempt", busy: maxAttempts - 1, retryAfter: "0", wantRequests: maxAttempts},
		{name: "still busy", busy: maxAttempts, retryAfter: "0", wantRequests: maxAttempts, wantErr: true},
		{name: "asks for too long a wait", busy: 1, retryAfter: "3600", wantRequests: 1, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := busyServer(t, tt.busy, tt.retryAfter)
			info, err := FetchReleaseByID(context.Background(), &config.Config{}, "mb-123")
			if (err != nil) != tt.wantErr {
				t.Fatalf("FetchReleaseByID() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil {
				assertSampleRelease(t, info)
			}
			if got := requests.Load(); got != tt.wantRequests {
				t.Errorf("%d requests, want %d", got, tt.wantRequests)
			}
		})
	}
}

func TestFetchJSONCancelledWhileWaiting(t *testing.T) {
	requests := busyServer(t, maxAttempts, "5")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	if _, err := FetchReleaseByID(ctx, &config.Config{}, "mb-123"); !errors.Is(err, context.Canceled) {
		t.Errorf("FetchReleaseByID() error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("returned after %v, the wait was not cancelled", elapsed)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	for _, tt := range []struct {
		header string
		want   time.Duration
	}{
		{"", defaultRetryAfter},
		{"2", 2 * time.Second},
		{"0", 0},
		{"-1", defaultRetryAfter},
		{"Fri, 31 Dec 9999 23:59:59 GMT", defaultRetryAfter},
	} {
		if got := parseRetryAfter(tt.header); got != tt.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tt.header, got, tt.want)
		}
	}
}

func TestConvertReleaseToDiscInfo(t *testing.T) {
	release := types.MBRelease{
		ID:    "id-1",
		Title: "Title",
		Date:  "1999",
	}
	release.ArtistCredit = append(release.ArtistCredit, struct{ Name string }{Name: "Artist"})
	release.Media = append(release.Media, struct {
		Tracks []struct{ Title string }
	}{Tracks: []struct{ Title string }{{Title: "Only"}}})

	info, err := convertReleaseToDiscInfo(release)
	if err != nil {
		t.Fatalf("convertReleaseToDiscInfo() error = %v", err)
	}
	if info.Artist != "Artist" || len(info.Tracks) != 1 || info.Tracks[0] != "Only" {
		t.Errorf("unexpected disc info: %+v", info)
	}
}

func TestConvertReleaseToDiscInfoMissingData(t *testing.T) {
	withArtist := types.MBRelease{ID: "id-1"}
	withArtist.ArtistCredit = append(withArtist.ArtistCredit, struct{ Name string }{Name: "Artist"})

	withMedia := types.MBRelease{ID: "id-2"}
	withMedia.Media = append(withMedia.Media, struct {
		Tracks []struct{ Title string }
	}{})

	tests := []struct {
		name    string
		release types.MBRelease
	}{
		{name: "no media", release: withArtist},
		{name: "no artist credit", release: withMedia},
		{name: "empty release", release: types.MBRelease{ID: "id-3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := convertReleaseToDiscInfo(tt.release); err == nil {
				t.Errorf("convertReleaseToDiscInfo(%s) expected error, got nil", tt.name)
			}
		})
	}
}

// hangingServer points mbURL at a handler that sends nothing until the client
// gives up, or that stalls mid-body when partial is set.
func hangingServer(t *testing.T, partial bool) {
	t.Helper()
	done := make(chan struct{})
	stubServer(t, func(w http.ResponseWriter, r *http.Request) {
		if partial {
			_, _ = w.Write([]byte(`{"id": "mb-`))
			w.(http.Flusher).Flush()
		}
		select {
		case <-r.Context().Done():
		case <-done:
		}
	})
	// Registered after stubServer, so it runs first and unblocks srv.Close.
	t.Cleanup(func() { close(done) })
}

func TestFetchJSONCancelled(t *testing.T) {
	hangingServer(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	_, err := FetchReleaseByID(ctx, &config.Config{}, "mb-123")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FetchReleaseByID() error = %v, want context.Canceled", err)
	}
}

func TestFetchJSONTimeout(t *testing.T) {
	for _, tt := range []struct {
		name    string
		partial bool
	}{
		{name: "no response", partial: false},
		{name: "stalled body", partial: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hangingServer(t, tt.partial)
			cfg := &config.Config{HTTPTimeout: 50 * time.Millisecond}

			start := time.Now()
			if _, err := FetchReleaseByToc(context.Background(), cfg, "1+2+3"); err == nil {
				t.Fatal("expected a timeout error, got nil")
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("request took %v, the 50ms timeout was not applied", elapsed)
			}
		})
	}
}
