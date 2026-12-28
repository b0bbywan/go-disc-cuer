package cdrom

import (
	"testing"
)

// Expected TOCs and ids below were produced by libdiscid 0.6.5, through
// discid.Parse for parsed TOCs and through discid.Read on a fake drive for the
// TOCs the drive reports.

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		toc, freedbID string
		last, seconds int
	}{
		// The disc of issue #9.
		{"1 21 347590 150 15947 29333 47188 62249 81995 99079 118776 131854 146350 163525 182410 195995 209445 227574 243154 257085 272920 292952 308907 327349", "23121815", 21, 4634},
		{"1 1 60150 150", "02032001", 1, 802},
		// The id does not fit in the int of a 32-bit platform.
		{"1 17 247911 150 3958 18625 39689 56553 57500 74255 94065 113249 114196 129120 149437 167943 171253 186437 210296 231186", "ed0ce711", 17, 3305},
		// The first track is not 1: libdiscid counts tracks 1 to Last anyway.
		{"2 4 60150 250 20150 40150", "20032204", 4, 802},
		// Offsets libdiscid accepts: equal, negative, at the lead-out.
		{"1 2 40150 150 40150", "0f021502", 2, 535},
		{"1 2 1000 -5 1000", "04000d02", 2, 13},
	}
	for _, tt := range tests {
		toc, err := Parse(tt.toc)
		if err != nil {
			t.Errorf("Parse(%q) error = %v", tt.toc, err)
			continue
		}
		if got := toc.String(); got != tt.toc {
			t.Errorf("Parse(%q).String() = %q", tt.toc, got)
		}
		if got := toc.FreedbID(); got != tt.freedbID {
			t.Errorf("Parse(%q).FreedbID() = %q, want %q", tt.toc, got, tt.freedbID)
		}
		if got := toc.Last(); got != tt.last {
			t.Errorf("Parse(%q).Last() = %d, want %d", tt.toc, got, tt.last)
		}
		if got := toc.Seconds(); got != tt.seconds {
			t.Errorf("Parse(%q).Seconds() = %d, want %d", tt.toc, got, tt.seconds)
		}
	}
}

func TestGnuTOC(t *testing.T) {
	t.Parallel()
	// The disc of issue #9, as GNUDB found it.
	toc, err := Parse("1 21 347590 150 15947 29333 47188 62249 81995 99079 118776 131854 146350 163525 182410 195995 209445 227574 243154 257085 272920 292952 308907 327349")
	if err != nil {
		t.Fatal(err)
	}
	want := "23121815 21 150 15947 29333 47188 62249 81995 99079 118776 131854 146350 163525 182410 195995 209445 227574 243154 257085 272920 292952 308907 327349 4634"
	if got := toc.GnuTOC(); got != want {
		t.Errorf("GnuTOC() =\n%q\nwant\n%q", got, want)
	}
}

func TestParseInvalid(t *testing.T) {
	t.Parallel()
	for _, toc := range []string{
		"",
		"1 1 1000",
		"1 1 1000 x",
		"0 1 1000 150",
		"1 100 1000 150",
		"3 2 1000 150",
		"1 2 1000 150",     // too few offsets
		"1 1 1000 150 300", // too many offsets
		"1 2 1000 500 300", // out of order
		"1 1 100 150",      // after the lead-out
		"2 3 1000 -5 300",  // track 2 before a missing track 1 at 0
		"1 1 405001 150",   // longer than 90 min
	} {
		if _, err := Parse(toc); err == nil {
			t.Errorf("Parse(%q) error = nil, want an error", toc)
		}
	}
}

func TestFromDrive(t *testing.T) {
	t.Parallel()
	audio := func(lba int) driveTrack { return driveTrack{lba: lba} }
	data := func(lba int) driveTrack { return driveTrack{lba: lba, data: true} }
	tests := []struct {
		name    string
		first   int
		tracks  []driveTrack
		leadOut int
		toc, id string
	}{
		{"audio", 1, []driveTrack{audio(0), audio(20000), audio(40000)}, 60000,
			"1 3 60150 150 20150 40150", "1f032003"},
		{"enhanced CD", 1, []driveTrack{audio(0), audio(20000), audio(40000), data(120000)}, 300000,
			"1 3 108750 150 20150 40150", "1f05a803"},
		{"two data tracks at the end", 1, []driveTrack{audio(0), audio(20000), audio(40000), data(120000), data(150000)}, 300000,
			"1 3 108750 150 20150 40150", "1f05a803"},
		{"data track first", 1, []driveTrack{data(0), audio(20000), audio(40000), audio(120000)}, 300000,
			"1 4 300150 150 20150 40150 120150", "280fa004"},
		{"data track in the middle", 1, []driveTrack{audio(0), data(40000), audio(20000)}, 30000,
			"1 3 30150 150 40150 20150", "1f019003"},
		{"negative start", 1, []driveTrack{audio(-50), audio(20000), audio(40000)}, 60000,
			"1 3 60150 150 20150 40150", "1f032003"},
		{"first track 2", 2, []driveTrack{audio(100), audio(20000), audio(40000)}, 60000,
			"2 4 60150 250 20150 40150", "20032204"},
		{"track at the lead-out", 1, []driveTrack{audio(0), audio(40000)}, 40000,
			"1 2 40150 150 40150", "0f021502"},
		{"track after the lead-out", 1, []driveTrack{audio(0), audio(20000), audio(40000), audio(70000)}, 50000,
			"1 3 58750 150 20150 40150", "1f030d03"},
		{"tracks after the lead-out", 1, []driveTrack{audio(0), audio(40000), audio(50000)}, 30000,
			"1 1 28750 150", "02017d01"},
		{"data track then a track after the lead-out", 1, []driveTrack{audio(0), audio(20000), data(120000), audio(400000)}, 300000,
			"1 3 388750 150 20150 120150", "1b143d03"},
		{"data track too close", 1, []driveTrack{audio(0), audio(20000), data(20005)}, 300000,
			"1 1 8750 150", "02007201"},
	}
	for _, tt := range tests {
		toc, err := fromDrive(tt.first, tt.tracks, tt.leadOut)
		if err != nil {
			t.Errorf("%s: fromDrive() error = %v", tt.name, err)
			continue
		}
		if got := toc.String(); got != tt.toc {
			t.Errorf("%s: TOC = %q, want %q", tt.name, got, tt.toc)
		}
		if got := toc.FreedbID(); got != tt.id {
			t.Errorf("%s: FreedbID() = %q, want %q", tt.name, got, tt.id)
		}
	}
}

// Where libdiscid errors, or returns a TOC of no track, fromDrive errors.
func TestFromDriveNoAudio(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		tracks  []driveTrack
		leadOut int
	}{
		{"only data", []driveTrack{{lba: 0, data: true}, {lba: 20000, data: true}}, 300000},
		{"only track after the lead-out", []driveTrack{{lba: 5000}}, 1000},
		{"all tracks after the lead-out", []driveTrack{{lba: 0}, {lba: 5000}}, 1000},
		{"data track before the first audio one ends", []driveTrack{{lba: 0}, {lba: 5000, data: true}}, 300000},
	}
	for _, tt := range tests {
		if toc, err := fromDrive(1, tt.tracks, tt.leadOut); err == nil {
			t.Errorf("%s: fromDrive() = %q, want an error", tt.name, toc)
		}
	}
}
