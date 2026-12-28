// Package cdrom drives a CD drive and reads the table of contents of an audio
// CD, in pure Go. It reads the TOC, ejects the disc and sets the read speed on
// Linux, and computes the MusicBrainz TOC and FreeDB id as libdiscid does.
package cdrom

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// pregap is the 2 s before track 1. MusicBrainz and FreeDB count it in
	// every offset, the drive does not.
	pregap     = 150
	maxTrack   = 99
	maxLeadOut = 90 * 60 * SectorsPerSecond // libdiscid's limit
)

// SectorsPerSecond is how many sectors of the TOC offsets last a second.
const SectorsPerSecond = 75

// TOC is the table of contents of the audio session of a CD. Offsets are in
// sectors from the start of the disc, pregap included.
type TOC struct {
	First   int   // number of the first track
	LeadOut int   // offset of the lead-out, which is the disc length
	Offsets []int // Offsets[i] is where track First+i starts
}

// Last returns the number of the last track.
func (t *TOC) Last() int {
	return t.First + len(t.Offsets) - 1
}

// Seconds returns the disc length in whole seconds.
func (t *TOC) Seconds() int {
	return t.LeadOut / SectorsPerSecond
}

// String returns the TOC as MusicBrainz takes it: first and last track
// numbers, lead-out, then the track offsets, separated by spaces.
func (t *TOC) String() string {
	parts := make([]string, 0, len(t.Offsets)+3)
	parts = append(parts, strconv.Itoa(t.First), strconv.Itoa(t.Last()), strconv.Itoa(t.LeadOut))
	for _, o := range t.Offsets {
		parts = append(parts, strconv.Itoa(o))
	}
	return strings.Join(parts, " ")
}

// GnuTOC returns the TOC as a CDDB query takes it, for GNUDB: FreeDB id, track
// count, track offsets and disc length in seconds, separated by spaces.
func (t *TOC) GnuTOC() string {
	parts := make([]string, 0, len(t.Offsets)+3)
	parts = append(parts, t.FreedbID(), strconv.Itoa(len(t.Offsets)))
	for _, o := range t.Offsets {
		parts = append(parts, strconv.Itoa(o))
	}
	parts = append(parts, strconv.Itoa(t.Seconds()))
	return strings.Join(parts, " ")
}

// FreedbID returns the FreeDB disc id as 8 lowercase hex digits.
//
// It follows libdiscid rather than the CDDB specification for a disc whose
// first track is not 1: libdiscid sums tracks 1 to Last, counting the missing
// ones as offset 0, and stores Last where CDDB stores the track count. Matching
// it keeps the ids, and so the cache directories, of discs read before.
func (t *TOC) FreedbID() string {
	offset := func(track int) int {
		if track < t.First {
			return 0
		}
		return t.Offsets[track-t.First]
	}
	n := 0
	for track := 1; track <= t.Last(); track++ {
		n += digitSum(offset(track) / SectorsPerSecond)
	}
	length := t.LeadOut/SectorsPerSecond - offset(1)/SectorsPerSecond
	// The first byte overflows the int of a 32-bit platform from 0x80 on.
	return fmt.Sprintf("%08x", uint32(n%0xff)<<24|uint32(length)<<8|uint32(t.Last()))
}

func digitSum(n int) int {
	sum := 0
	for ; n > 0; n /= 10 {
		sum += n % 10
	}
	return sum
}

// Parse reads a TOC in the format of TOC.String.
func Parse(s string) (*TOC, error) {
	fields := strings.Fields(s)
	nums := make([]int, len(fields))
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("invalid TOC %q: %w", s, err)
		}
		nums[i] = n
	}
	if len(nums) < 4 {
		return nil, fmt.Errorf("invalid TOC %q: too few fields", s)
	}
	first, last := nums[0], nums[1]
	if first < 1 || last > maxTrack || last < first {
		return nil, fmt.Errorf("invalid TOC %q: tracks %d to %d", s, first, last)
	}
	if want := last - first + 1; len(nums)-3 != want {
		return nil, fmt.Errorf("invalid TOC %q: %d offsets for %d tracks", s, len(nums)-3, want)
	}
	t := &TOC{First: first, LeadOut: nums[2], Offsets: nums[3:]}
	if err := t.validate(); err != nil {
		return nil, fmt.Errorf("invalid TOC %q: %w", s, err)
	}
	return t, nil
}

// validate applies the checks of libdiscid's discid_put, so Parse accepts the
// TOCs it did.
func (t *TOC) validate() error {
	if t.LeadOut > maxLeadOut {
		return fmt.Errorf("disc too long: %d sectors, at most %d", t.LeadOut, maxLeadOut)
	}
	for i, o := range t.Offsets {
		if o > t.LeadOut {
			return fmt.Errorf("track %d starts after the lead-out", t.First+i)
		}
		// Like libdiscid, compare every track but track 1 with the one before,
		// taking a missing track before First as starting at 0.
		prev := 0
		if i > 0 {
			prev = t.Offsets[i-1]
		}
		if t.First+i > 1 && o < prev {
			return fmt.Errorf("track %d starts before track %d", t.First+i, t.First+i-1)
		}
	}
	return nil
}

// driveTrack is a TOC entry as the drive reports it.
type driveTrack struct {
	lba  int  // start sector, counted without the pregap
	data bool // a data track, not audio
}

// dataTrackGap is the gap, in sectors, between the audio session of an
// Enhanced CD and its data session.
const dataTrackGap = 11400

// fromDrive keeps the audio session of a disc as the drive reports it, the way
// libdiscid 0.6.5 does: data tracks after the last audio track are dropped, and
// the first of them, less the session gap, stands in for the lead-out. A track
// that starts after the lead-out, as on some copy-protected discs, is handled
// the same way, until the lead-out comes after the last track kept. Data tracks
// before the last audio track are kept. tracks[i] is track first+i.
func fromDrive(first int, tracks []driveTrack, leadOut int) (*TOC, error) {
	last := -1
	for i, tr := range tracks {
		if !tr.data {
			last = i
		}
	}
	if last < 0 {
		return nil, errors.New("no audio track on the disc")
	}

	offsets := make([]int, last+1)
	for i := range offsets {
		// Copy-protected discs may report a negative start.
		offsets[i] = pregap + max(tracks[i].lba, 0)
	}
	t := &TOC{First: first, LeadOut: leadOut + pregap, Offsets: offsets}
	if last < len(tracks)-1 {
		t.LeadOut = tracks[last+1].lba - dataTrackGap + pregap
	}
	for n := len(t.Offsets); t.LeadOut < t.Offsets[n-1]; n-- {
		if n == 1 {
			// libdiscid returns a TOC of no track here.
			return nil, errors.New("no audio track before the lead-out")
		}
		t.LeadOut = t.Offsets[n-1] - dataTrackGap
		t.Offsets = t.Offsets[:n-1]
	}
	return t, nil
}
