package cdrom

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unsafe"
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
	}
}
