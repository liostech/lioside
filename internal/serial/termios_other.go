//go:build !darwin && !linux && !windows

package serial

import (
	"fmt"
	"os"
)

func openNativePort(path string, baud int) (*os.File, error) {
	return nil, fmt.Errorf("native serial port %s unsupported on this OS; falling back to PlatformIO monitor", path)
}

func setNativeModemLines(f *os.File, dtr, rts bool) error {
	return nil
}
