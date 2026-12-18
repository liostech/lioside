//go:build windows

package serial

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winSetDTR = 5
	winClrDTR = 6
	winSetRTS = 3
	winClrRTS = 4
)

var (
	kernel32DLL        = windows.NewLazySystemDLL("kernel32.dll")
	procGetCommState   = kernel32DLL.NewProc("GetCommState")
	procSetCommState   = kernel32DLL.NewProc("SetCommState")
	procSetCommTimeOut = kernel32DLL.NewProc("SetCommTimeouts")
	procEscapeCommFunc = kernel32DLL.NewProc("EscapeCommFunction")
	procPurgeComm      = kernel32DLL.NewProc("PurgeComm")
)

// winDCB mirrors the Win32 DCB struct for SetCommState.
type winDCB struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

type winCommTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

func openNativePort(path string, baud int) (*os.File, error) {
	devPath := path
	if !strings.HasPrefix(devPath, `\\.\`) {
		devPath = `\\.\` + devPath
	}
	namePtr, err := windows.UTF16PtrFromString(devPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		namePtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}

	var dcb winDCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if r1, _, e1 := procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r1 == 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("GetCommState(%s): %w", path, e1)
	}
	dcb.BaudRate = uint32(baud)
	dcb.ByteSize = 8
	dcb.Parity = 0   // NOPARITY
	dcb.StopBits = 0 // ONESTOPBIT
	// fBinary=1, fDtrControl=ENABLE(1<<4), fRtsControl=ENABLE(1<<12)
	dcb.Flags = 0x00000001 | (1 << 4) | (1 << 12)
	if r1, _, e1 := procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&dcb))); r1 == 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("SetCommState(%s, %d): %w", path, baud, e1)
	}

	timeouts := winCommTimeouts{
		ReadIntervalTimeout:         50,
		ReadTotalTimeoutMultiplier:  0,
		ReadTotalTimeoutConstant:    100,
		WriteTotalTimeoutMultiplier: 0,
		WriteTotalTimeoutConstant:   500,
	}
	_, _, _ = procSetCommTimeOut.Call(uintptr(h), uintptr(unsafe.Pointer(&timeouts)))
	_, _, _ = procPurgeComm.Call(uintptr(h), 0x000F)

	return os.NewFile(uintptr(h), path), nil
}

func setNativeModemLines(f *os.File, dtr, rts bool) error {
	if f == nil {
		return nil
	}
	h := syscall.Handle(f.Fd())
	dtrOp := uintptr(winClrDTR)
	if dtr {
		dtrOp = winSetDTR
	}
	rtsOp := uintptr(winClrRTS)
	if rts {
		rtsOp = winSetRTS
	}
	if r1, _, e1 := procEscapeCommFunc.Call(uintptr(h), dtrOp); r1 == 0 {
		return fmt.Errorf("EscapeCommFunction(DTR): %w", e1)
	}
	if r1, _, e1 := procEscapeCommFunc.Call(uintptr(h), rtsOp); r1 == 0 {
		return fmt.Errorf("EscapeCommFunction(RTS): %w", e1)
	}
	return nil
}
