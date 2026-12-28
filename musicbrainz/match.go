package musicbrainz

import (
	"math"
	"time"

	"github.com/b0bbywan/go-disc-cuer/cdrom"
)

// unknownGap ranks a medium without any track length after the others.
const unknownGap = time.Duration(math.MaxInt64)

// bestMatch returns the index of the release, and of the medium in it, whose
// track lengths are the closest to the ones of toc. Only the media with as many
// tracks are compared: without any, it is the first medium of the first release.
func bestMatch(releases []mbRelease, toc *cdrom.TOC) (release, medium int) {
	lengths := trackLengths(toc)
	best, found := unknownGap, false
	for r := range releases {
		for m, candidate := range releases[r].Media {
			if len(candidate.Tracks) != len(lengths) {
				continue
			}
			if gap := lengthGap(candidate.Tracks, lengths); !found || gap < best {
				release, medium, best, found = r, m, gap, true
			}
		}
	}
	return release, medium
}

// lengthGap is the mean gap between the known lengths of tracks and lengths,
// unknownGap when none is known.
func lengthGap(tracks []mbTrack, lengths []time.Duration) time.Duration {
	var sum time.Duration
	known := 0
	for i, track := range tracks {
		if track.Length <= 0 {
			continue
		}
		sum += (time.Duration(track.Length)*time.Millisecond - lengths[i]).Abs()
		known++
	}
	if known == 0 {
		return unknownGap
	}
	return sum / time.Duration(known)
}

// trackLengths returns how long each track of toc lasts, up to the next one.
func trackLengths(toc *cdrom.TOC) []time.Duration {
	lengths := make([]time.Duration, len(toc.Offsets))
	for i, start := range toc.Offsets {
		end := toc.LeadOut
		if i+1 < len(toc.Offsets) {
			end = toc.Offsets[i+1]
		}
		lengths[i] = time.Duration(end-start) * time.Second / cdrom.SectorsPerSecond
	}
	return lengths
}
