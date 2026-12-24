package cdrom

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The kernel writes struct cdrom_tocentry into tocEntry: its layout must match
// on every architecture. Run on arm with GOARCH=arm and qemu-user.
func TestTOCEntryLayout(t *testing.T) {
	t.Parallel()
	var e tocEntry
	if got := unsafe.Sizeof(e); got != 12 {
		t.Errorf("size = %d, want 12", got)
	}
	if got := unsafe.Offsetof(e.lba); got != 4 {
		t.Errorf("lba offset = %d, want 4", got)
	}
	if got := unsafe.Offsetof(e.datamode); got != 8 {
		t.Errorf("datamode offset = %d, want 8", got)
	}
	if got := unsafe.Sizeof(tocHeader{}); got != 2 {
		t.Errorf("header size = %d, want 2", got)
	}
}

func TestTOCEntryCtrl(t *testing.T) {
	t.Parallel()
	// adr 1, ctrl 4 (data track), as the kernel packs them.
	adrCtrl := uint8(0x41)
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		adrCtrl = 0x14
	}
	e := tocEntry{adrCtrl: adrCtrl}
	if got := e.ctrl(); got != ctrlData {
		t.Errorf("ctrl() = %#x, want %#x", got, ctrlData)
	}
}

// sgIoHdr is handed to the kernel as is, so it must match struct sg_io_hdr
// on every target, 32-bit ARM included.
func TestSgIoHdrSize(t *testing.T) {
	t.Parallel()
	want := uintptr(88)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 64
	}
	if got := unsafe.Sizeof(sgIoHdr{}); got != want {
		t.Errorf("sizeof(sgIoHdr) = %d, want %d", got, want)
	}
}

// notADrive returns a regular file, on which every drive ioctl fails.
func notADrive(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sr0")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDriveErrors(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	for _, dev := range []string{missing, notADrive(t)} {
		if _, err := Read(dev); err == nil {
			t.Errorf("Read(%s) error = nil", dev)
		}
		// Both the CD-ROM ioctl and the SCSI fallback fail.
		if err := Eject(dev); err == nil {
			t.Errorf("Eject(%s) error = nil", dev)
		}
		if err := SetSpeed(dev, 12); err == nil {
			t.Errorf("SetSpeed(%s) error = nil", dev)
		}
	}
}

func TestOpenForEjectFallsBackToReadOnly(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can open read-only files for writing")
	}
	path := notADrive(t)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	fd, err := openForEject(path)
	if err != nil {
		t.Fatalf("openForEject() error = %v", err)
	}
	_ = unix.Close(fd)
}

func TestWithDrive(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	called := false
	if err := withDrive(missing, openReadOnly, func(int) error { called = true; return nil }); err == nil || called {
		t.Errorf("withDrive() on a missing device = %v, fn called = %v", err, called)
	}

	errFn := errors.New("ioctl failed")
	var gotFd int
	err := withDrive(notADrive(t), openReadOnly, func(fd int) error {
		gotFd = fd
		return errFn
	})
	if !errors.Is(err, errFn) {
		t.Errorf("withDrive() error = %v, want the error of fn", err)
	}
	if gotFd <= 0 {
		t.Errorf("fn got fd %d", gotFd)
	}
}
