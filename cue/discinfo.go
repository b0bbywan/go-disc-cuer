package cue

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/gnudb"
	"github.com/b0bbywan/go-disc-cuer/musicbrainz"
	"github.com/b0bbywan/go-disc-cuer/types"
	"github.com/b0bbywan/go-disc-cuer/utils"
)

// coverArtURL is the Cover Art Archive base. It is a var rather than a const so
// tests can redirect it to a local stub server.
var coverArtURL = "https://coverartarchive.org/release"

// ensureCoverArt downloads the front cover into the cache when info has none.
// A failed download is logged, not fatal: a sheet without cover is still valid.
// The end of ctx is the exception and is returned: the sheet would otherwise be
// cached without a cover only because the download was cut short.
func ensureCoverArt(ctx context.Context, cfg *config.Config, info *types.DiscInfo, id string) error {
	if info.CoverArtPath != "" {
		return nil
	}
	dst := utils.CacheCoverArtPath(cfg.GetCacheLocation(), id)
	if err := fetchCoverArt(ctx, cfg, info.ID, dst); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("cover art: %w", ctxErr)
		}
		log.Printf("cover art: %v", err)
		return nil
	}
	info.CoverArtPath = dst
	return nil
}

// fetchCoverArt saves the Cover Art Archive front image for a MusicBrainz id.
// The request is bound to ctx and limited to cfg.GetCoverArtTimeout(), download
// included. dst is replaced only by a complete image: a failed download leaves
// nothing behind.
func fetchCoverArt(ctx context.Context, cfg *config.Config, mbID, dst string) error {
	url := fmt.Sprintf("%s/%s/front", coverArtURL, mbID)
	log.Printf("cover art: GET %s", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", cfg.GetUserAgent())
	client := &http.Client{Timeout: cfg.GetCoverArtTimeout()}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Printf("cover art: closing response body: %v", err)
		}
	}()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return writeAtomic(dst, resp.Body)
}

// writeAtomic writes r to path through a temporary file in the same folder,
// renamed into place only once complete, so path never holds a partial file:
// an interrupted write must not leave a truncated sheet or cover in the cache.
func writeAtomic(path string, r io.Reader) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// lookup fetches disc metadata from one source.
type lookup func(ctx context.Context) (*types.DiscInfo, error)

// fetchDiscInfoConcurrently queries GNUDB and MusicBrainz in parallel by TOC.
func fetchDiscInfoConcurrently(ctx context.Context, cfg *config.Config, gnuToc, mbToc string) (*types.DiscInfo, error) {
	return lookupConcurrently(ctx,
		func(ctx context.Context) (*types.DiscInfo, error) {
			return gnudb.FetchDiscInfo(ctx, cfg, strings.ReplaceAll(gnuToc, " ", "+"))
		},
		func(ctx context.Context) (*types.DiscInfo, error) {
			return musicbrainz.FetchReleaseByToc(ctx, cfg, strings.ReplaceAll(mbToc, " ", "+"))
		},
	)
}

// lookupConcurrently runs both lookups in parallel and keeps what
// selectDiscInfo picks. It returns only once both lookups have returned, so no
// goroutine outlives it; each lookup is expected to return soon after ctx ends.
// When ctx ends, it returns ctx's error even if one lookup already answered.
func lookupConcurrently(ctx context.Context, gnudbLookup, mbLookup lookup) (*types.DiscInfo, error) {
	var wg sync.WaitGroup
	var gnudbInfo, mbInfo *types.DiscInfo
	var gnudbErr, mbErr error

	wg.Add(2)
	go func() {
		defer wg.Done()
		gnudbInfo, gnudbErr = gnudbLookup(ctx)
	}()
	go func() {
		defer wg.Done()
		mbInfo, mbErr = mbLookup(ctx)
	}()
	wg.Wait()

	// One lookup may have answered before ctx ended. Settling for it would
	// cache a sheet the caller gave up on, possibly without the MusicBrainz id.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return selectDiscInfo(gnudbInfo, gnudbErr, mbInfo, mbErr)
}

// selectDiscInfo prefers the GNUDB body but always keeps the MusicBrainz id,
// which the cover art lookup needs. It fails only when both sources fail.
func selectDiscInfo(gnudbInfo *types.DiscInfo, gnudbErr error, mbInfo *types.DiscInfo, mbErr error) (*types.DiscInfo, error) {
	// Log each source's outcome: a failure here is non-fatal as long as the
	// other source succeeds, so it would otherwise be swallowed silently.
	if gnudbErr != nil {
		log.Printf("gnudb lookup failed: %v", gnudbErr)
	}
	if mbErr != nil {
		log.Printf("musicbrainz lookup failed: %v", mbErr)
	}
	if gnudbErr != nil && mbErr != nil {
		return nil, fmt.Errorf("gnudb: %w; musicbrainz: %w", gnudbErr, mbErr)
	}

	info := &types.DiscInfo{}
	switch {
	case gnudbErr == nil:
		log.Printf("metadata source: gnudb")
		*info = *gnudbInfo
	case mbErr == nil:
		log.Printf("metadata source: musicbrainz")
		*info = *mbInfo
	}
	if mbErr == nil {
		info.ID = mbInfo.ID
	}
	return info, nil
}
