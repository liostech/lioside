package sim

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestVirtualAudioWAVParserAndFallback(t *testing.T) {
	// Build a minimal 16-bit mono PCM WAV (16000 Hz, 32 samples)
	var wav bytes.Buffer
	samples := make([]int16, 32)
	for i := range samples {
		samples[i] = int16((i - 16) * 1000)
	}
	dataSize := uint32(len(samples) * 2)
	wav.WriteString("RIFF")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(36+dataSize))
	wav.WriteString("WAVE")
	wav.WriteString("fmt ")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(16))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&wav, binary.LittleEndian, uint16(1)) // Mono
	_ = binary.Write(&wav, binary.LittleEndian, uint32(16000))
	_ = binary.Write(&wav, binary.LittleEndian, uint32(32000))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(2))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(16))
	wav.WriteString("data")
	_ = binary.Write(&wav, binary.LittleEndian, dataSize)
	for _, s := range samples {
		_ = binary.Write(&wav, binary.LittleEndian, s)
	}

	parsed, rate, err := ParseWAVPCM16(wav.Bytes())
	if err != nil {
		t.Fatalf("ParseWAVPCM16 failed: %v", err)
	}
	if rate != 16000 || len(parsed) != 32 || parsed[0] != -16000 {
		t.Fatalf("unexpected parsed WAV: rate=%d len=%d s0=%d", rate, len(parsed), parsed[0])
	}

	va := NewVirtualAudio()
	// Configure TX 22050 Hz 16-bit mono
	cfg := make([]byte, 28)
	binary.LittleEndian.PutUint32(cfg[0:4], 0)
	binary.LittleEndian.PutUint32(cfg[4:8], 22050)
	binary.LittleEndian.PutUint32(cfg[8:12], 16)
	binary.LittleEndian.PutUint32(cfg[12:16], 1)
	va.HandleAudio(AudioOpCFG, 0, cfg)

	// Send TX PCM -> speaker VU should become non-zero
	txBuf := make([]byte, 64)
	for i := 0; i < 32; i++ {
		binary.LittleEndian.PutUint16(txBuf[i*2:], uint16(16000))
	}
	va.HandleAudio(AudioOpTX, 0, txBuf)

	// Pull RX PCM in Tone mode -> mic VU & output samples should be non-zero
	rxBuf := make([]byte, 64)
	va.HandleAudio(AudioOpRX, 0, rxBuf)

	snap := va.Snapshot(nil)
	if snap.TxRate != 22050 || snap.SpeakerVU < 400 || snap.MicVU < 400 {
		t.Fatalf("unexpected VirtualAudio snapshot: %+v", snap)
	}
}

func TestVirtualCameraSCCBAndJPEGFrame(t *testing.T) {
	vc := NewVirtualCamera()
	vc.SetEnabled(nil, true)

	// Select OV2640 at 0x30, switch to Bank 1 (reg 0xFF = 1), read PID (0x0A -> 0x26) and VER (0x0B -> 0x42)
	if v, ok := vc.HandleI2C(I2COpStart, 0x30<<1); !ok || v != 1 {
		t.Fatalf("expected OV2640 ACK on 0x30, got v=%d ok=%v", v, ok)
	}
	vc.HandleI2C(I2COpWrite, 0xFF)
	vc.HandleI2C(I2COpWrite, 0x01)
	vc.HandleI2C(I2COpStop, 0)

	vc.HandleI2C(I2COpStart, 0x30<<1)
	vc.HandleI2C(I2COpWrite, 0x0A)
	vc.HandleI2C(I2COpStart, (0x30<<1)|1)
	pid, ok1 := vc.HandleI2C(I2COpRead, 0)
	ver, ok2 := vc.HandleI2C(I2COpRead, 0)
	vc.HandleI2C(I2COpStop, 0)
	if !ok1 || !ok2 || pid != 0x26 || ver != 0x42 {
		t.Fatalf("expected OV2640 PID=0x26 VER=0x42, got 0x%02x 0x%02x", pid, ver)
	}

	if err := vc.GenerateGradientFrame(nil, 2); err != nil {
		t.Fatalf("GenerateGradientFrame failed: %v", err)
	}
	snap := vc.Snapshot()
	if snap.FrameBytes == 0 || snap.FrameBytes > 65536 {
		t.Fatalf("expected valid JPEG frame <= 64 KB, got %d bytes", snap.FrameBytes)
	}
}

func TestVirtualSDCardFolderMountAndFAT16Roundtrip(t *testing.T) {
	dir := t.TempDir()
	wantA := "sensor=esp32s3\ninterval=1000\n"
	wantB := "10,20,30\n40,50,60\n"
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(wantA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.csv"), []byte(wantB), 0o644); err != nil {
		t.Fatal(err)
	}

	sd := NewVirtualSDCard()
	if err := sd.MountFolder(nil, dir, -1); err != nil {
		t.Fatalf("MountFolder failed: %v", err)
	}
	files := sd.ExtractFiles()
	if len(files) != 2 {
		t.Fatalf("expected 2 FAT16 files, got %d (%+v)", len(files), files)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.Name] = string(f.Data)
	}
	if got["CONFIG.TXT"] != wantA || got["DATA.CSV"] != wantB {
		t.Fatalf("FAT16 roundtrip content mismatch: %+v", got)
	}
}
