//go:build darwin

package serial

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const iossiospeed = 0x80045402 // _IOW('T', 2, speed_t) on macOS

func openNativePort(path string, baud int) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}

	// Switch back to blocking I/O for clean reads with VMIN/VTIME
	if err := unix.SetNonblock(fd, false); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}

	t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("tcgetattr %s: %w", path, err)
	}

	// Raw 8N1 mode
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.CSTOPB
	t.Cflag |= unix.CS8 | unix.CREAD | unix.CLOCAL
	t.Cc[unix.VMIN] = 0
	t.Cc[unix.VTIME] = 1 // 100ms read timeout so close is responsive

	// Set a baseline standard speed first, then exact speed via IOSSIOSPEED.
	t.Ispeed = unix.B115200
	t.Ospeed = unix.B115200

	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, t); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("tcsetattr %s: %w", path, err)
	}

	speed := uint64(baud)
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(iossiospeed), uintptr(unsafe.Pointer(&speed)))
	if errno != 0 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("set baud %d on %s: %w", baud, path, errno)
	}

	return os.NewFile(uintptr(fd), path), nil
}

func setNativeModemLines(f *os.File, dtr, rts bool) error {
	fd := int(f.Fd())
	bits, err := unix.IoctlGetInt(fd, unix.TIOCMGET)
	if err != nil {
		return err
	}
	if dtr {
		bits |= unix.TIOCM_DTR
	} else {
		bits &^= unix.TIOCM_DTR
	}
	if rts {
		bits |= unix.TIOCM_RTS
	} else {
		bits &^= unix.TIOCM_RTS
	}
	return unix.IoctlSetPointerInt(fd, unix.TIOCMSET, bits)
}
