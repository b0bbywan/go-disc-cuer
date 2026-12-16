package cue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"strings"

	"go.uploadedlobster.com/discid"

	"github.com/b0bbywan/go-disc-cuer/config"
	"github.com/b0bbywan/go-disc-cuer/musicbrainz"
	"github.com/b0bbywan/go-disc-cuer/types"
	"github.com/b0bbywan/go-disc-cuer/utils"
)

// Options controls a single CUE generation.
type Options struct {
	Device        string // drive to read when no DiscID is supplied
	DiscID        string // FreeDB disc id, requires MusicBrainzID
	MusicBrainzID string // release id, bypasses the TOC lookup
	Overwrite     bool   // regenerate even if a cached sheet exists
}

func (o Options) validate() error {
	if o.DiscID != "" && o.MusicBrainzID == "" {
		return errors.New("disc id requires a musicbrainz id")
	}
	return nil
}

// discData is what a single drive read yields.
type discData struct {
	id     string
	gnuToc string
	mbToc  string
}

// readableDisc is a disc the flow can read TOCs from and then release.
type readableDisc interface {
	utils.Disc
	Close()
}

// Generator writes CUE sheets for audio discs. Its hardware (drive) and network
// (metadata) dependencies are injected at construction via Option, so tests can
// run without a drive or network. Create one with New.
type Generator struct {
	cfg      *config.Config
	openDisc func(device string) (readableDisc, error)
	resolve  func(ctx context.Context, opts Options, disc discData) (*types.DiscInfo, error)
}

// Option customises a Generator. The injection points exist mainly for testing;
// production code uses New's defaults (read the physical drive, query the network).
type Option func(*Generator)

// New returns a Generator that reads the physical drive via discid.Read and
// resolves metadata from GNUDB/MusicBrainz. Options override those defaults.
func New(cfg *config.Config, opts ...Option) *Generator {
	g := &Generator{
		cfg: cfg,
		openDisc: func(device string) (readableDisc, error) {
			return discid.Read(device)
		},
	}
	g.resolve = func(ctx context.Context, opts Options, disc discData) (*types.DiscInfo, error) {
		return resolveInfo(ctx, g.cfg, opts, disc)
	}
	for _, opt := range opts {
		opt(g)
	}
	return g
}

// Result describes the outcome of a Resolve call.
type Result struct {
	ID      string          // FreeDB disc id, also the cache directory name
	CuePath string          // path of the CUE sheet in the cache
	Info    *types.DiscInfo // metadata, read back from the sheet when it was cached
}

// Resolve resolves disc metadata and writes a CUE sheet to the cache. A cached
// sheet is reused unless Overwrite is set; in that case no network call is made
// and Result.Info is read back from the sheet. A cached sheet that is corrupt (a
// *ParseError) or not readable by this user is fetched again and replaced; any
// other read error is returned. Metadata comes from MusicBrainzID when given,
// otherwise from a concurrent GNUDB/MusicBrainz lookup by TOC. The drive is read
// only when no DiscID is supplied.
//
// ctx cancels the network requests. Once it ends, Resolve returns its error
// (errors.Is matches context.Canceled or context.DeadlineExceeded) and writes
// nothing to the cache: no sheet, and no sheet missing a cover because the
// download was cut short. It also returns while the drive is being read, but the
// libdiscid call itself cannot be interrupted: it finishes in the background and
// keeps the drive busy until then. Each request is also limited on its own by the
// config's timeouts, whether or not ctx carries a deadline.
func (g *Generator) Resolve(ctx context.Context, opts Options) (*Result, error) {
	if g.cfg == nil {
		return nil, errors.New("nil config")
	}
	if err := opts.validate(); err != nil {
		return nil, err
	}

	disc := discData{id: opts.DiscID}
	if disc.id == "" {
		var err error
		if disc, err = g.readDisc(ctx, opts.Device); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	res := &Result{
		ID:      disc.id,
		CuePath: utils.CachePlaylistPath(g.cfg.GetCacheLocation(), disc.id),
	}
	if !opts.Overwrite && utils.CheckIfPlaylistExists(res.CuePath) {
		info, err := Read(res.CuePath)
		if err == nil {
			res.Info = info
			return res, nil
		}
		if !replaceable(err) {
			return nil, err
		}
		log.Printf("cached sheet unusable, fetching it again: %v", err)
	}

	info, err := g.resolve(ctx, opts, disc)
	if err != nil {
		return nil, err
	}
	if _, err := write(ctx, g.cfg, info, disc.id, res.CuePath); err != nil {
		return nil, err
	}
	res.Info = info
	return res, nil
}

// replaceable reports whether a new sheet can fix the error Read returned for a
// cached one: its content or its permissions are wrong. An I/O error or a folder
// in its place would not be.
func replaceable(err error) bool {
	var parseErr *ParseError
	return errors.As(err, &parseErr) || errors.Is(err, fs.ErrPermission)
}

// Generate is GenerateContext with a context that never ends: requests are
// still limited by the config's timeouts.
func (g *Generator) Generate(opts Options) (string, error) {
	return g.GenerateContext(context.Background(), opts)
}

// GenerateContext is Resolve returning only the CUE sheet path.
func (g *Generator) GenerateContext(ctx context.Context, opts Options) (string, error) {
	res, err := g.Resolve(ctx, opts)
	if err != nil {
		return "", err
	}
	return res.CuePath, nil
}

// readDisc reads the drive once and computes the cache id and both TOCs.
func (g *Generator) readDisc(ctx context.Context, device string) (discData, error) {
	disc, err := g.openDiscContext(ctx, device)
	if err != nil {
		return discData{}, err
	}
	defer disc.Close()

	gnuToc, id, err := utils.GetTocAndDiscID(disc)
	if err != nil {
		return discData{}, err
	}
	mbToc, err := utils.GetMusicBrainzTOC(disc)
	if err != nil {
		return discData{}, fmt.Errorf("get musicbrainz toc: %w", err)
	}
	return discData{id: id, gnuToc: gnuToc, mbToc: mbToc}, nil
}

// openDiscContext is openDisc returning as soon as ctx ends. The blocking
// libdiscid call cannot be interrupted: once abandoned, it goes on in its
// goroutine, which then closes the disc nobody is waiting for.
func (g *Generator) openDiscContext(ctx context.Context, device string) (readableDisc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		disc readableDisc
		err  error
	}
	opened := make(chan result)
	go func() {
		disc, err := g.openDisc(device)
		select {
		case opened <- result{disc, err}:
		case <-ctx.Done():
			if err == nil {
				disc.Close()
			}
		}
	}()
	select {
	case res := <-opened:
		return res.disc, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// resolveInfo returns metadata from MusicBrainzID when set, else from a TOC lookup.
func resolveInfo(ctx context.Context, cfg *config.Config, opts Options, disc discData) (*types.DiscInfo, error) {
	if opts.MusicBrainzID != "" {
		info, err := musicbrainz.FetchReleaseByID(ctx, cfg, opts.MusicBrainzID)
		if err != nil {
			return nil, fmt.Errorf("fetch musicbrainz release %s: %w", opts.MusicBrainzID, err)
		}
		return info, nil
	}
	info, err := fetchDiscInfoConcurrently(ctx, cfg, disc.gnuToc, disc.mbToc)
	if err != nil {
		return nil, fmt.Errorf("fetch disc metadata: %w", err)
	}
	return info, nil
}

// write fetches cover art if missing, renders the sheet and persists it. It
// writes nothing once ctx has ended.
func write(ctx context.Context, cfg *config.Config, info *types.DiscInfo, id, path string) (string, error) {
	if err := utils.CreateFolderIfNeeded(path); err != nil {
		return "", fmt.Errorf("create cache dir for %s: %w", path, err)
	}
	if err := ensureCoverArt(ctx, cfg, info, id); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := writeAtomic(path, bytes.NewReader(renderCue(info))); err != nil {
		return "", fmt.Errorf("write cue %s: %w", path, err)
	}
	log.Printf("playlist generated at %s", path)
	return path, nil
}

// withDiscOpener injects a drive opener, letting tests parse a disc from a TOC
// string (discid.Parse) instead of reading physical hardware.
func withDiscOpener(fn func(device string) (readableDisc, error)) Option {
	return func(g *Generator) { g.openDisc = fn }
}

// withResolver injects a metadata source, letting tests bypass the network.
func withResolver(fn func(ctx context.Context, opts Options, disc discData) (*types.DiscInfo, error)) Option {
	return func(g *Generator) { g.resolve = fn }
}

// renderCue builds the CUE sheet body. Pure: no I/O, no network.
func renderCue(info *types.DiscInfo) []byte {
	var b strings.Builder
	if info.ReleaseDate != "" {
		fmt.Fprintf(&b, "REM DATE \"%s\"\n", info.ReleaseDate)
	}
	if info.Genre != "" {
		fmt.Fprintf(&b, "REM GENRE \"%s\"\n", info.Genre)
	}
	if info.CoverArtPath != "" {
		fmt.Fprintf(&b, "REM COVER \"%s\"\n", info.CoverArtPath)
	}
	fmt.Fprintf(&b, "PERFORMER \"%s\"\nTITLE \"%s\"\n", info.Artist, info.Title)
	for i, track := range info.Tracks {
		fmt.Fprintf(&b, "FILE \"cdda:///%d\" WAVE\n  TRACK %02d AUDIO\n    TITLE \"%s\"\n", i+1, i+1, track)
	}
	return []byte(b.String())
}
