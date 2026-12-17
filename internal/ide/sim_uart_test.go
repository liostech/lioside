package ide

import "testing"

func TestSimUARTFilterAndPartialFlush(t *testing.T) {
	a := &App{
		Sim:             newSimState(),
		SerialConnected: true,
		SerialSimMode:   true,
	}

	// Interleaved uart=1 bytes must be ignored (only UART0 captured)
	for _, b := range []byte("ready\r\n") {
		a.handleSimUARTByte(0, b)
		a.handleSimUARTByte(1, 'X')
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 1 || a.SerialLines[0].Text != "[sim] ready" {
		t.Fatalf("unexpected UART0 line: %+v", a.SerialLines)
	}

	// Partial print without '\n' must appear immediately on flush
	for _, b := range []byte("[tick 1] LED ON ") {
		a.handleSimUARTByte(0, b)
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 2 || a.SerialLines[1].Text != "[sim] [tick 1] LED ON " {
		t.Fatalf("expected immediate partial line, got %+v", a.SerialLines)
	}

	// Follow-up chunk appends to the same partial line until '\n'
	for _, b := range []byte("SimpleEsp\nnext") {
		a.handleSimUARTByte(0, b)
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 3 {
		t.Fatalf("expected 3 lines, got %+v", a.SerialLines)
	}
	if a.SerialLines[1].Text != "[sim] [tick 1] LED ON SimpleEsp" {
		t.Fatalf("expected combined line, got %q", a.SerialLines[1].Text)
	}
	if a.SerialLines[2].Text != "[sim] next" {
		t.Fatalf("expected new trailing partial line, got %q", a.SerialLines[2].Text)
	}

	// Disconnecting Serial Monitor must stop appending simulator UART lines
	a.ToggleSerial()
	for _, b := range []byte("should-not-appear\n") {
		a.handleSimUARTByte(0, b)
	}
	a.appendSimUARTChunk(a.takeSimUARTChunk())
	if len(a.SerialLines) != 3 {
		t.Fatalf("expected no new lines while disconnected, got %d", len(a.SerialLines))
	}
}
