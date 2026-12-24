package cdrom

import (
	"encoding/binary"
	"fmt"
	"log"
	"unsafe"

	"golang.org/x/sys/unix"
)

// From linux/cdrom.h. These request numbers are plain constants, not built
// with _IOR, so they are the same on every architecture.
const (
	cdromReadTOCHeader = 0x5305
	cdromReadTOCEntry  = 0x5306
	cdromEject         = 0x5309
	cdromSelectSpeed   = 0x5322
	cdromLBA           = 0x01
	leadOutTrack       = 0xAA
	ctrlData           = 0x04
)

// tocHeader is struct cdrom_tochdr.
type tocHeader struct {
	first, last uint8
}

// tocEntry is struct cdrom_tocentry. Fixed-size fields keep the C layout on
// 32- and 64-bit targets alike: 3 bytes, the union cdrom_addr aligned on 4,
// then datamode, 12 bytes in all.
type tocEntry struct {
	track    uint8
	adrCtrl  uint8 // bitfields adr:4 then ctrl:4
	format   uint8
	_        uint8
	lba      int32
	datamode uint8
}

// ctrl extracts the ctrl bitfield. C bitfields fill a byte from its least
// significant bit on little-endian targets and from its most significant one
// on big-endian targets.
func (e *tocEntry) ctrl() uint8 {
	if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 {
		return e.adrCtrl >> 4
	}
	return e.adrCtrl & 0x0f
}

// DefaultDevice is the drive used when given no device.
const DefaultDevice = "/dev/cdrom"

// Read reads the TOC of the disc in device, or in DefaultDevice if device is
// empty. It blocks until the drive answers.
func Read(device string) (*TOC, error) {
	var toc *TOC
	err := withDrive(device, openNonBlocking, func(fd int) error {
		var err error
		toc, err = readTOC(fd)
		return err
	})
	return toc, err
}

func readTOC(fd int) (*TOC, error) {
	var hdr tocHeader
	if err := ioctl(fd, cdromReadTOCHeader, unsafe.Pointer(&hdr)); err != nil {
		return nil, fmt.Errorf("read TOC header: %w", err)
	}
	first, last := int(hdr.first), int(hdr.last)
	if first < 1 || last > maxTrack || last < first {
		return nil, fmt.Errorf("read TOC: invalid tracks %d to %d", first, last)
	}

	tracks := make([]driveTrack, 0, last-first+1)
	for n := first; n <= last; n++ {
		e, err := readEntry(fd, n)
		if err != nil {
			return nil, fmt.Errorf("read TOC entry %d: %w", n, err)
		}
		tracks = append(tracks, driveTrack{lba: int(e.lba), data: e.ctrl()&ctrlData != 0})
	}
	lo, err := readEntry(fd, leadOutTrack)
	if err != nil {
		return nil, fmt.Errorf("read lead-out: %w", err)
	}

	toc, err := fromDrive(first, tracks, int(lo.lba))
	if err != nil {
		return nil, fmt.Errorf("read TOC: %w", err)
	}
	return toc, nil
}

func readEntry(fd, track int) (tocEntry, error) {
	e := tocEntry{track: uint8(track), format: cdromLBA}
	err := ioctl(fd, cdromReadTOCEntry, unsafe.Pointer(&e))
	return e, err
}

// SetSpeed sets the read speed of the drive in device, or in DefaultDevice if
// device is empty, as a multiple of the audio speed. 0 asks for the highest.
func SetSpeed(device string, speed int) error {
	return withDrive(device, openReadOnly, func(fd int) error {
		if err := unix.IoctlSetInt(fd, cdromSelectSpeed, speed); err != nil {
			return fmt.Errorf("set speed: %w", err)
		}
		return nil
	})
}

// withDrive opens device, or DefaultDevice if device is empty, with open, runs
// fn on its file descriptor, then closes it.
func withDrive(device string, open func(string) (int, error), fn func(fd int) error) error {
	if device == "" {
		device = DefaultDevice
	}
	fd, err := open(device)
	if err != nil {
		return fmt.Errorf("open %s: %w", device, err)
	}
	defer func() {
		if err := unix.Close(fd); err != nil {
			log.Printf("close %s: %v", device, err)
		}
	}()
	if err := fn(fd); err != nil {
		return fmt.Errorf("%s: %w", device, err)
	}
	return nil
}

func openReadOnly(device string) (int, error) {
	return unix.Open(device, unix.O_RDONLY|unix.O_CLOEXEC, 0)
}

// openNonBlocking opens the drive even without a readable disc.
func openNonBlocking(device string) (int, error) {
	return unix.Open(device, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
}

// openForEject opens the drive even without a readable disc. SCSI eject
// commands need write access, so read-only is only a fallback.
func openForEject(device string) (int, error) {
	fd, err := unix.Open(device, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == nil {
		return fd, nil
	}
	return openNonBlocking(device)
}

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}
