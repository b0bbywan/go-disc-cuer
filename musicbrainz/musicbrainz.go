package musicbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/b0bbywan/go-disc-cuer/cdrom"
	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/types"
)

// mbURL is the MusicBrainz web service base. It is a var rather than a const so
// tests can redirect it to a local stub server.
var mbURL = "https://musicbrainz.org/ws/2"

// MusicBrainz answers 503 to anyone while its global rate limit is reached, and
// says when to come back, usually a second later. The waits are kept short: the
// disc does not play until the lookup returns.
const (
	maxAttempts       = 3
	defaultRetryAfter = time.Second     // when the answer does not say
	maxRetryAfter     = 5 * time.Second // asked to wait longer, the lookup fails at once
)

// busyError is a 503 from MusicBrainz.
type busyError struct {
	url        string
	retryAfter time.Duration
}

func (e *busyError) Error() string {
	return fmt.Sprintf("server busy: status code %d from %s", http.StatusServiceUnavailable, e.url)
}

type mbRelease struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Date         string `json:"date"`
	ArtistCredit []struct {
		Name string
	} `json:"artist-credit"`
	Media []mbMedium `json:"media"`
}

type mbMedium struct {
	Tracks []mbTrack `json:"tracks"`
}

type mbTrack struct {
	Title  string `json:"title"`
	Length int64  `json:"length"` // in milliseconds, 0 when MusicBrainz does not know it
}

type mbReleaseResult struct {
	Releases []mbRelease `json:"releases"`
}

// FetchReleaseByID fetches a MusicBrainz release's information based on its release ID.
//
// Parameters:
//   - ctx: Cancels the request; its error is returned, wrapped, when it does.
//   - cfg: Supplies the request timeout (Config.GetHTTPTimeout).
//   - releaseID (string): The MusicBrainz release ID (e.g., `ab123456-7890-1234-5678-abcdef123456`).
//
// Returns:
//   - *types.DiscInfo: A struct containing the release's metadata (artist, title, tracks, etc.).
//   - error: An error if the release data cannot be fetched or parsed.
func FetchReleaseByID(ctx context.Context, cfg *config.Config, releaseID string) (*types.DiscInfo, error) {
	url := fmt.Sprintf("%s/release/%s?inc=artists+recordings&fmt=json", mbURL, releaseID)
	var release mbRelease
	if err := fetchJSON(ctx, cfg, url, &release); err != nil {
		return nil, err
	}
	return convertReleaseToDiscInfo(release, 0)

}

// FetchReleaseByToc fetches a MusicBrainz release's information based on its TOC (Table of Contents).
//
// MusicBrainz also returns discs that merely look like it. The one whose track
// lengths are the closest is kept, however far they are.
//
// Parameters:
//   - ctx: Cancels the request; its error is returned, wrapped, when it does.
//   - cfg: Supplies the request timeout (Config.GetHTTPTimeout).
//   - mbToc (string): The TOC of the disc in MusicBrainz format, its fields separated by "+" (e.g., `1+2+30150+150+15150`).
//
// Returns:
//   - *types.DiscInfo: A struct containing the release's metadata (artist, title, tracks, etc.).
//   - error: An error if the TOC is invalid, no release data is found or the request fails.
func FetchReleaseByToc(ctx context.Context, cfg *config.Config, mbToc string) (*types.DiscInfo, error) {
	toc, err := cdrom.Parse(strings.ReplaceAll(mbToc, "+", " "))
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/discid/-?toc=%s&inc=artists+recordings&fmt=json", mbURL, mbToc)
	var result mbReleaseResult
	if err := fetchJSON(ctx, cfg, url, &result); err != nil {
		return nil, err
	}

	if len(result.Releases) == 0 {
		return nil, errors.New("no release data found")
	}

	release, medium := bestMatch(result.Releases, toc)
	return convertReleaseToDiscInfo(result.Releases[release], medium)
}

// convertReleaseToDiscInfo converts a MusicBrainz release object to a DiscInfo object.
//
// Parameters:
//   - release (mbRelease): A MusicBrainz release object containing the metadata.
//   - medium (int): The index of the disc in the media of the release.
//
// Returns:
//   - *types.DiscInfo: A struct with the converted disc information (artist, title, release date, tracks).
//   - error: An error if any data is missing or cannot be converted.
func convertReleaseToDiscInfo(release mbRelease, medium int) (*types.DiscInfo, error) {
	if medium >= len(release.Media) {
		return nil, fmt.Errorf("release %s has no medium %d", release.ID, medium+1)
	}
	if len(release.ArtistCredit) == 0 {
		return nil, fmt.Errorf("release %s has no artist credit", release.ID)
	}

	tracks := make([]string, len(release.Media[medium].Tracks))
	for i, track := range release.Media[medium].Tracks {
		tracks[i] = track.Title
	}

	return &types.DiscInfo{
		ID:          release.ID,
		Title:       release.Title,
		Artist:      release.ArtistCredit[0].Name,
		ReleaseDate: release.Date,
		Tracks:      tracks,
	}, nil
}

// fetchJSON performs an HTTP GET request to fetch JSON data from a URL and decodes it into the target structure.
//
// Each request is bound to ctx and limited to cfg.GetHTTPTimeout(), response body included.
// When MusicBrainz is busy, it is sent again, up to maxAttempts in all.
//
// Parameters:
//   - ctx: Cancels the request, and the wait before the next one.
//   - cfg: Supplies the request timeout and the User-Agent.
//   - url (string): The URL to fetch the JSON data from.
//   - target (interface{}): A pointer to the target structure where the JSON response will be decoded.
//
// Returns:
//   - error: An error if the request fails or if the response cannot be parsed.
func fetchJSON(ctx context.Context, cfg *config.Config, url string, target interface{}) error {
	client := &http.Client{Timeout: cfg.GetHTTPTimeout()}
	for attempt := 1; ; attempt++ {
		err := getJSON(ctx, client, cfg.GetUserAgent(), url, target)
		var busy *busyError
		if !errors.As(err, &busy) || attempt == maxAttempts || busy.retryAfter > maxRetryAfter {
			return err
		}
		log.Printf("musicbrainz: busy, trying again in %v", busy.retryAfter)
		select {
		case <-time.After(busy.retryAfter):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// getJSON is one request of fetchJSON. It fails with a *busyError on a 503.
func getJSON(ctx context.Context, client *http.Client, userAgent, url string, target interface{}) error {
	log.Printf("musicbrainz: GET %s", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Printf("musicbrainz: closing response body: %v", err)
		}
	}()

	if resp.StatusCode == http.StatusServiceUnavailable {
		return &busyError{url: url, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("error: failed to fetch from URL %s, status code: %d", url, resp.StatusCode)
	}

	return json.NewDecoder(resp.Body).Decode(target)
}

// parseRetryAfter reads a Retry-After header given in seconds, as MusicBrainz
// does. Anything else counts as missing.
func parseRetryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(header)
	if err != nil || seconds < 0 {
		return defaultRetryAfter
	}
	return time.Duration(seconds) * time.Second
}
