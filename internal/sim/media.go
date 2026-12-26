package sim

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// ---------------------------------------------------------------------------
// VirtualAudio: I2S Mic (INMP441) + Speaker (MAX98357A) + WAV Loader
// ---------------------------------------------------------------------------

// AudioSnapshot holds UI-safe audio telemetry for the Simulator Audio popover.
type AudioSnapshot struct {
	SpeakerMuted bool
	SpeakerVol   uint32 // 0..100
	SpeakerVU    uint32 // 0..1000
	MicMode      uint32 // MicMode*
	MicFreqHz    uint32
	MicVU        uint32 // 0..1000
	TxRate       uint32
	RxRate       uint32
	WavName      string
	WavDuration  float64
}

// VirtualAudio coordinates I2S mic/speaker config across native Rust cpal and wazero-wasm fallback.
type VirtualAudio struct {
	mu           sync.Mutex
	speakerMuted bool
	speakerVol   uint32
	speakerVU    uint32
	micMode      uint32
	micFreqHz    uint32
	micVU        uint32
	txRate       uint32
	txBits       uint32
	txCh         uint32
	rxRate       uint32
	rxBits       uint32
	rxCh         uint32
	wavName      string
	wavSamples   []int16
	wavRate      uint32
	wavPos       float64
	phase        float64
}

// NewVirtualAudio constructs a default VirtualAudio controller.
func NewVirtualAudio() *VirtualAudio {
	return &VirtualAudio{
		speakerMuted: false,
		speakerVol:   80,
		micMode:      MicModeTone,
		micFreqHz:    440,
		txRate:       16000,
		txBits:       16,
		txCh:         1,
		rxRate:       16000,
		rxBits:       16,
		rxCh:         1,
	}
}

// ApplyToEngine syncs current speaker, mic, and WAV settings into the active Engine.
func (a *VirtualAudio) ApplyToEngine(eng *Engine) {
	if eng == nil {
		return
	}
	a.mu.Lock()
	muted, vol := a.speakerMuted, a.speakerVol
	mode, freq := a.micMode, a.micFreqHz
	wav, rate := a.wavSamples, a.wavRate
	a.mu.Unlock()

	eng.SetAudioSpeaker(muted, vol)
	eng.SetAudioMicMode(mode, freq)
	if len(wav) > 0 {
		eng.LoadAudioWAV(wav, rate)
	}
}

// SetSpeaker updates mute/volume and pushes to eng if attached.
func (a *VirtualAudio) SetSpeaker(eng *Engine, muted bool, vol uint32) {
	if vol > 100 {
		vol = 100
	}
	a.mu.Lock()
	a.speakerMuted = muted
	a.speakerVol = vol
	a.mu.Unlock()
	if eng != nil {
		eng.SetAudioSpeaker(muted, vol)
	}
}

// SetMicMode updates virtual mic mode/frequency and pushes to eng if attached.
func (a *VirtualAudio) SetMicMode(eng *Engine, mode, freqHz uint32) {
	if freqHz < 50 {
		freqHz = 440
	}
	a.mu.Lock()
	a.micMode = mode
	a.micFreqHz = freqHz
	a.mu.Unlock()
	if eng != nil {
		eng.SetAudioMicMode(mode, freqHz)
	}
}

// LoadWAVFile parses an uncompressed PCM RIFF/WAVE file (.wav) into mono 16-bit PCM for the virtual mic.
func (a *VirtualAudio) LoadWAVFile(eng *Engine, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	samples, rate, err := ParseWAVPCM16(raw)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.wavName = filepath.Base(path)
	a.wavSamples = samples
	a.wavRate = rate
	a.wavPos = 0
	a.micMode = MicModeWAV
	a.mu.Unlock()
	if eng != nil {
		eng.LoadAudioWAV(samples, rate)
		eng.SetAudioMicMode(MicModeWAV, a.micFreqHz)
	}
	return nil
}

// ParseWAVPCM16 decodes an 8-bit or 16-bit uncompressed PCM WAV file into mono int16 samples.
func ParseWAVPCM16(raw []byte) ([]int16, uint32, error) {
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, 0, fmt.Errorf("not a valid RIFF/WAVE file")
	}
	var (
		audioFmt   uint16
		channels   uint16
		sampleRate uint32
		bitsPerSmp uint16
		dataChunk  []byte
	)
	off := 12
	for off+8 <= len(raw) {
		id := string(raw[off : off+4])
		sz := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		off += 8
		if off+sz > len(raw) {
			sz = len(raw) - off
		}
		chunk := raw[off : off+sz]
		switch id {
		case "fmt ":
			if len(chunk) >= 16 {
				audioFmt = binary.LittleEndian.Uint16(chunk[0:2])
				channels = binary.LittleEndian.Uint16(chunk[2:4])
				sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
				bitsPerSmp = binary.LittleEndian.Uint16(chunk[14:16])
			}
		case "data":
			dataChunk = chunk
		}
		off += sz
		if sz&1 == 1 {
			off++
		}
	}
	if audioFmt != 1 || len(dataChunk) == 0 || channels == 0 || sampleRate == 0 {
		return nil, 0, fmt.Errorf("unsupported WAV format (need uncompressed PCM)")
	}
	ch := int(channels)
	switch bitsPerSmp {
	case 16:
		frameBytes := ch * 2
		frames := len(dataChunk) / frameBytes
		out := make([]int16, frames)
		for i := 0; i < frames; i++ {
			var sum int32
			for c := 0; c < ch; c++ {
				o := i*frameBytes + c*2
				sum += int32(int16(binary.LittleEndian.Uint16(dataChunk[o : o+2])))
			}
			out[i] = int16(sum / int32(ch))
		}
		return out, sampleRate, nil
	case 8:
		frames := len(dataChunk) / ch
		out := make([]int16, frames)
		for i := 0; i < frames; i++ {
			var sum int32
			for c := 0; c < ch; c++ {
				sum += (int32(dataChunk[i*ch+c]) - 128) * 256
			}
			out[i] = int16(sum / int32(ch))
		}
		return out, sampleRate, nil
	default:
		return nil, 0, fmt.Errorf("unsupported WAV bit depth %d (need 8 or 16-bit PCM)", bitsPerSmp)
	}
}

// HandleAudio handles wazero-wasm fallback AUDIO_CFG / AUDIO_TX / AUDIO_RX callbacks.
func (a *VirtualAudio) HandleAudio(op, _ uint32, buf []byte) uint32 {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch op {
	case AudioOpCFG:
		if len(buf) >= 16 {
			rx := binary.LittleEndian.Uint32(buf[0:4]) != 0
			rate := binary.LittleEndian.Uint32(buf[4:8])
			bits := binary.LittleEndian.Uint32(buf[8:12])
			ch := binary.LittleEndian.Uint32(buf[12:16])
			if rate < 4000 {
				rate = 16000
			}
			if bits == 0 {
				bits = 16
			}
			if ch == 0 {
				ch = 1
			}
			if rx {
				a.rxRate, a.rxBits, a.rxCh = rate, bits, ch
			} else {
				a.txRate, a.txBits, a.txCh = rate, bits, ch
			}
		}
		return 0
	case AudioOpTX:
		var peak float64
		for i := 0; i+1 < len(buf); i += 2 {
			v := math.Abs(float64(int16(binary.LittleEndian.Uint16(buf[i:i+2])))) / 32768.0
			if v > peak {
				peak = v
			}
		}
		a.speakerVU = uint32(math.Min(1.0, peak) * 1000.0)
		return uint32(len(buf))
	case AudioOpRX:
		if a.micMode == MicModeOff {
			clear(buf)
			a.micVU = 0
			return uint32(len(buf))
		}
		rate := float64(max(uint32(4000), a.rxRate))
		step := 2 * math.Pi * float64(max(uint32(50), a.micFreqHz)) / rate
		var peak float64
		for i := 0; i+1 < len(buf); i += 2 {
			var s float64
			if a.micMode == MicModeWAV && len(a.wavSamples) > 0 {
				idx := int(a.wavPos) % len(a.wavSamples)
				s = float64(a.wavSamples[idx]) / 32768.0
				a.wavPos += float64(max(uint32(8000), a.wavRate)) / rate
			} else {
				s = math.Sin(a.phase) * 0.65
				a.phase = math.Mod(a.phase+step, 2*math.Pi)
			}
			if math.Abs(s) > peak {
				peak = math.Abs(s)
			}
			binary.LittleEndian.PutUint16(buf[i:i+2], uint16(int16(s*32767.0)))
		}
		a.micVU = uint32(math.Min(1.0, peak) * 1000.0)
		return uint32(len(buf))
	}
	return 0
}

// Snapshot returns current audio levels and configuration (reading live native Rust metrics when available).
func (a *VirtualAudio) Snapshot(eng *Engine) AudioSnapshot {
	a.mu.Lock()
	snap := AudioSnapshot{
		SpeakerMuted: a.speakerMuted,
		SpeakerVol:   a.speakerVol,
		SpeakerVU:    a.speakerVU,
		MicMode:      a.micMode,
		MicFreqHz:    a.micFreqHz,
		MicVU:        a.micVU,
		TxRate:       a.txRate,
		RxRate:       a.rxRate,
		WavName:      a.wavName,
	}
	if len(a.wavSamples) > 0 && a.wavRate > 0 {
		snap.WavDuration = float64(len(a.wavSamples)) / float64(a.wavRate)
	}
	a.mu.Unlock()
	if eng != nil {
		if txR, rxR, spkV, micV, ok := eng.NativeAudioStatus(); ok {
			snap.TxRate = txR
			snap.RxRate = rxR
			snap.SpeakerVU = spkV
			snap.MicVU = micV
		}
	}
	return snap
}

// ---------------------------------------------------------------------------
// VirtualCamera: OV2640 SCCB (I2C 0x30) + JPEG Frame Bridge (<= 64 KB)
// ---------------------------------------------------------------------------

// CameraSnapshot holds UI-safe camera state for the Simulator Camera popover.
type CameraSnapshot struct {
	Enabled    bool
	SourceName string // "SMPTE Test Pattern", filename, or "Color Bars (Custom)"
	FrameBytes int
	Width      int
	Height     int
	Preview    *image.RGBA
}

// VirtualCamera manages OV2640 SCCB registers (for WASM fallback) and JPEG frames (for native + WASM).
type VirtualCamera struct {
	mu         sync.Mutex
	enabled    bool
	sourceName string
	frameJPEG  []byte
	preview    *image.RGBA
	// OV2640 SCCB I2C state (wazero fallback)
	selected bool
	first    bool
	bank     byte
	reg      byte
	bank0    [256]byte
	bank1    [256]byte
}

// NewVirtualCamera constructs a VirtualCamera defaulting to Lioslab's built-in 320x240 SMPTE test pattern.
func NewVirtualCamera() *VirtualCamera {
	vc := &VirtualCamera{
		sourceName: "Built-in SMPTE 320×240",
	}
	vc.resetSCCBLocked()
	vc.preview = renderColorBarsRGBA(160, 120, 0)
	return vc
}

func (c *VirtualCamera) resetSCCBLocked() {
	clear(c.bank0[:])
	clear(c.bank1[:])
	c.bank1[0x0A] = 0x26 // PID
	c.bank1[0x0B] = 0x42 // VER
	c.bank1[0x1C] = 0x7F // MIDH
	c.bank1[0x1D] = 0xA2 // MIDL
	c.selected = false
	c.first = true
	c.bank = 0
	c.reg = 0
}

// HandleI2C handles OV2640 SCCB (0x30) transactions in wazero-wasm mode.
func (c *VirtualCamera) HandleI2C(op, data uint32) (uint32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return 0, false
	}
	switch op {
	case I2COpStart:
		addr7 := uint8((data >> 1) & 0x7F)
		c.selected = (addr7 == 0x30)
		c.first = true
		if c.selected {
			return 1, true
		}
		return 0, false
	case I2COpStop:
		if c.selected {
			c.selected = false
			return 0, true
		}
		return 0, false
	case I2COpWrite:
		if !c.selected {
			return 0, false
		}
		b := byte(data & 0xFF)
		if c.first {
			c.reg = b
			c.first = false
		} else {
			if c.reg == 0xFF {
				c.bank = b & 1
			} else if c.bank != 0 {
				c.bank1[c.reg] = b
			} else {
				c.bank0[c.reg] = b
			}
			c.reg++
		}
		return 1, true
	case I2COpRead:
		if !c.selected {
			return 0xFF, false
		}
		var v byte
		if c.bank != 0 {
			v = c.bank1[c.reg]
		} else {
			v = c.bank0[c.reg]
		}
		c.reg++
		return uint32(v), true
	}
	return 0, false
}

// SetEnabled marks whether the active board/diagram has an OV2640 camera and syncs with Engine.
func (c *VirtualCamera) SetEnabled(eng *Engine, enabled bool) {
	c.mu.Lock()
	c.enabled = enabled
	frame := append([]byte(nil), c.frameJPEG...)
	c.mu.Unlock()
	if eng != nil {
		eng.SetCameraEnabled(enabled)
		if len(frame) > 0 {
			eng.SetCameraFrame(nil, frame, 0)
		}
	}
}

// ResetPattern reverts the camera frame to Lioslab's built-in 320x240 SMPTE test pattern.
func (c *VirtualCamera) ResetPattern(eng *Engine) {
	c.mu.Lock()
	c.sourceName = "Built-in SMPTE 320×240"
	c.frameJPEG = nil
	c.preview = renderColorBarsRGBA(160, 120, 0)
	c.mu.Unlock()
	if eng != nil {
		eng.SetCameraFrame(nil, nil, 0)
	}
}

// LoadImageFile loads any PNG/JPEG file, resizes to 320x240, encodes baseline JPEG <= 64 KB, and pushes to Engine.
func (c *VirtualCamera) LoadImageFile(eng *Engine, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return fmt.Errorf("decode image: %w", err)
	}
	resized := resizeRGBA(src, 320, 240)
	jpegBytes, err := encodeBoundedJPEG(resized, 62000)
	if err != nil {
		return err
	}
	prev := resizeRGBA(resized, 160, 120)

	c.mu.Lock()
	c.sourceName = filepath.Base(path)
	c.frameJPEG = jpegBytes
	c.preview = prev
	c.mu.Unlock()
	if eng != nil {
		eng.SetCameraFrame(nil, jpegBytes, 0)
	}
	return nil
}

// GenerateGradientFrame generates a fresh synthetic 320x240 test frame (useful for testing live frame changes).
func (c *VirtualCamera) GenerateGradientFrame(eng *Engine, shift int) error {
	img := renderColorBarsRGBA(320, 240, shift)
	jpegBytes, err := encodeBoundedJPEG(img, 62000)
	if err != nil {
		return err
	}
	prev := resizeRGBA(img, 160, 120)
	c.mu.Lock()
	c.sourceName = fmt.Sprintf("Test Pattern #%d (320×240)", shift)
	c.frameJPEG = jpegBytes
	c.preview = prev
	c.mu.Unlock()
	if eng != nil {
		eng.SetCameraFrame(nil, jpegBytes, 0)
	}
	return nil
}

// SetLiveJPEGFrame injects an already-encoded JPEG frame (e.g. from the optional 3D Studio <Camera>)
// directly into the emulated OV2640 / ESP32-CAM peripheral.
func (c *VirtualCamera) SetLiveJPEGFrame(eng *Engine, jpegBytes []byte, source string) {
	if len(jpegBytes) == 0 || len(jpegBytes) > 65536 {
		return
	}
	cp := make([]byte, len(jpegBytes))
	copy(cp, jpegBytes)
	if source == "" {
		source = "3D Studio Camera"
	}
	c.mu.Lock()
	c.enabled = true
	c.sourceName = source
	c.frameJPEG = cp
	c.mu.Unlock()
	if eng != nil {
		eng.SetCameraEnabled(true)
		eng.SetCameraFrame(nil, cp, 0)
	}
}

// Snapshot returns a UI-safe camera snapshot.
func (c *VirtualCamera) Snapshot() CameraSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CameraSnapshot{
		Enabled:    c.enabled,
		SourceName: c.sourceName,
		FrameBytes: len(c.frameJPEG),
		Width:      320,
		Height:     240,
		Preview:    c.preview,
	}
}

func encodeBoundedJPEG(img image.Image, maxBytes int) ([]byte, error) {
	for _, q := range []int{78, 62, 45, 30, 18} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		if buf.Len() <= maxBytes || q == 18 {
			return buf.Bytes(), nil
		}
	}
	return nil, fmt.Errorf("failed to encode JPEG under %d bytes", maxBytes)
}

func resizeRGBA(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if sw <= 0 || sh <= 0 {
		return dst
	}
	for y := 0; y < dstH; y++ {
		sy := sb.Min.Y + (y*sh)/dstH
		for x := 0; x < dstW; x++ {
			sx := sb.Min.X + (x*sw)/dstW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

func renderColorBarsRGBA(w, h, shift int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bars := []color.RGBA{
		{220, 220, 220, 255},
		{230, 210, 40, 255},
		{40, 210, 220, 255},
		{50, 200, 70, 255},
		{200, 60, 210, 255},
		{215, 50, 50, 255},
		{50, 80, 220, 255},
		{24, 28, 36, 255},
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := (((x * len(bars)) / w) + shift) % len(bars)
			c := bars[idx]
			if y > (h*3)/4 {
				g := uint8((x * 255) / w)
				c = color.RGBA{g, g, g, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

// ---------------------------------------------------------------------------
// VirtualSDCard: FAT16 16 MB Image Mounted Directly From Any Host Folder
// ---------------------------------------------------------------------------

const (
	sdSectorBytes  = 512
	sdSectorCount  = 32768
	sdPerCluster   = 4
	sdFatSectors   = 32
	sdRootEntries  = 512
	sdRootStart    = 1 + 2*sdFatSectors
	sdDataStart    = sdRootStart + (sdRootEntries*32)/sdSectorBytes
	sdClusterBytes = sdPerCluster * sdSectorBytes
	sdMaxClusters  = (sdSectorCount - sdDataStart) / sdPerCluster
)

// SDCardFile represents one 8.3 root file stored on the virtual FAT16 microSD card.
type SDCardFile struct {
	Name string
	Data []byte
}

// SDSnapshot holds UI-safe SD Card state for the Simulator SD Card popover.
type SDSnapshot struct {
	Enabled    bool
	MountedDir string
	Files      []SDCardFileInfo
	Writes     int
}

// SDCardFileInfo summarizes one file on the virtual SD card.
type SDCardFileInfo struct {
	Name string
	Size int
}

// VirtualSDCard maintains a sparse 16 MB FAT16 microSD image linked optionally to a host directory.
type VirtualSDCard struct {
	mu         sync.Mutex
	enabled    bool
	mountedDir string
	sectors    map[uint32][sdSectorBytes]byte
	writes     int
	dirtyBuf   [sdSectorBytes]byte
}

// NewVirtualSDCard builds a default 16 MB FAT16 virtual SD card with a starter HELLO.TXT.
func NewVirtualSDCard() *VirtualSDCard {
	sd := &VirtualSDCard{
		sectors: make(map[uint32][sdSectorBytes]byte),
	}
	sd.loadFilesLocked([]SDCardFile{
		{Name: "HELLO.TXT", Data: []byte("Hello from lioside virtual SD card!\n")},
	})
	return sd
}

// ShortFATName formats any filename into an 11-byte uppercase FAT16 8.3 directory entry name.
func ShortFATName(name string) [11]byte {
	clean := func(s string, maxLen int) string {
		s = strings.ToUpper(s)
		var out strings.Builder
		for _, r := range s {
			if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("_~!#$%&'()@^{}-", r) {
				out.WriteRune(r)
			} else {
				out.WriteByte('_')
			}
			if out.Len() >= maxLen {
				break
			}
		}
		for out.Len() < maxLen {
			out.WriteByte(' ')
		}
		return out.String()
	}
	base := filepath.Base(name)
	var res [11]byte
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		copy(res[0:8], clean(base[:dot], 8))
		copy(res[8:11], clean(base[dot+1:], 3))
	} else {
		if base == "" {
			base = "FILE"
		}
		copy(res[0:11], clean(base, 11))
	}
	return res
}

func formatFATName(raw []byte) string {
	base := strings.TrimRight(string(raw[0:8]), " ")
	ext := strings.TrimRight(string(raw[8:11]), " ")
	if ext != "" {
		return base + "." + ext
	}
	return base
}

func (sd *VirtualSDCard) loadFilesLocked(files []SDCardFile) {
	sd.sectors = make(map[uint32][sdSectorBytes]byte)
	sd.writes = 0

	// Boot sector (LBA 0)
	var boot [sdSectorBytes]byte
	boot[0], boot[1], boot[2] = 0xEB, 0x3C, 0x90
	copy(boot[3:11], "LIOSLAB ")
	binary.LittleEndian.PutUint16(boot[11:13], sdSectorBytes)
	boot[13] = sdPerCluster
	binary.LittleEndian.PutUint16(boot[14:16], 1)
	boot[16] = 2
	binary.LittleEndian.PutUint16(boot[17:19], sdRootEntries)
	binary.LittleEndian.PutUint16(boot[19:21], sdSectorCount)
	boot[21] = 0xF8
	binary.LittleEndian.PutUint16(boot[22:24], sdFatSectors)
	binary.LittleEndian.PutUint16(boot[24:26], 63)
	binary.LittleEndian.PutUint16(boot[26:28], 255)
	boot[36] = 0x80
	boot[38] = 0x29
	binary.LittleEndian.PutUint32(boot[39:43], 0x4C494F53)
	copy(boot[43:62], "LIOSLAB    FAT16   ")
	boot[510], boot[511] = 0x55, 0xAA
	sd.sectors[0] = boot

	fat := make([]byte, sdFatSectors*sdSectorBytes)
	binary.LittleEndian.PutUint16(fat[0:2], 0xFFF8)
	binary.LittleEndian.PutUint16(fat[2:4], 0xFFFF)

	dir := make([]byte, sdRootEntries*32)
	copy(dir[0:11], "LIOSLAB    ")
	dir[11] = 0x08 // Volume label

	entry := 1
	nextCluster := 2
	seen := make(map[[11]byte]bool)

	for _, f := range files {
		sn := ShortFATName(f.Name)
		clusters := (len(f.Data) + sdClusterBytes - 1) / sdClusterBytes
		if seen[sn] || entry >= sdRootEntries || nextCluster+clusters > sdMaxClusters {
			continue
		}
		seen[sn] = true
		at := entry * 32
		entry++
		copy(dir[at:at+11], sn[:])
		dir[at+11] = 0x20 // Archive
		binary.LittleEndian.PutUint16(dir[at+24:at+26], ((2026-1980)<<9)|(1<<5)|1)
		startCluster := uint16(0)
		if clusters > 0 {
			startCluster = uint16(nextCluster)
		}
		binary.LittleEndian.PutUint16(dir[at+26:at+28], startCluster)
		binary.LittleEndian.PutUint32(dir[at+28:at+32], uint32(len(f.Data)))

		for i := 0; i < clusters; i++ {
			val := uint16(0xFFFF)
			if i+1 < clusters {
				val = uint16(nextCluster + i + 1)
			}
			binary.LittleEndian.PutUint16(fat[(nextCluster+i)*2:], val)
		}
		for s := 0; s*sdSectorBytes < len(f.Data); s++ {
			var sec [sdSectorBytes]byte
			end := min((s+1)*sdSectorBytes, len(f.Data))
			copy(sec[:], f.Data[s*sdSectorBytes:end])
			lba := uint32(sdDataStart + (nextCluster-2)*sdPerCluster + s)
			sd.sectors[lba] = sec
		}
		nextCluster += clusters
	}

	for s := 0; s < sdFatSectors; s++ {
		var sec [sdSectorBytes]byte
		copy(sec[:], fat[s*sdSectorBytes:(s+1)*sdSectorBytes])
		sd.sectors[uint32(1+s)] = sec
		sd.sectors[uint32(1+sdFatSectors+s)] = sec
	}
	for s := 0; s < (sdRootEntries*32)/sdSectorBytes; s++ {
		var sec [sdSectorBytes]byte
		copy(sec[:], dir[s*sdSectorBytes:(s+1)*sdSectorBytes])
		sd.sectors[uint32(sdRootStart+s)] = sec
	}
}

// ExtractFiles reads all root-directory files from the current FAT16 sector map.
func (sd *VirtualSDCard) ExtractFiles() []SDCardFile {
	sd.mu.Lock()
	defer sd.mu.Unlock()
	return sd.extractFilesLocked()
}

func (sd *VirtualSDCard) extractFilesLocked() []SDCardFile {
	boot := sd.sectors[0]
	perCluster := int(boot[13])
	if perCluster == 0 {
		perCluster = sdPerCluster
	}
	reserved := int(binary.LittleEndian.Uint16(boot[14:16]))
	if reserved == 0 {
		reserved = 1
	}
	fats := int(boot[16])
	if fats == 0 {
		fats = 2
	}
	rootEntries := int(binary.LittleEndian.Uint16(boot[17:19]))
	if rootEntries == 0 {
		rootEntries = sdRootEntries
	}
	fatSectors := int(binary.LittleEndian.Uint16(boot[22:24]))
	if fatSectors == 0 {
		fatSectors = sdFatSectors
	}
	rootStart := reserved + fats*fatSectors
	dataStart := rootStart + (rootEntries*32+sdSectorBytes-1)/sdSectorBytes

	fatEntry := func(c int) int {
		sec := sd.sectors[uint32(reserved+(c*2)/sdSectorBytes)]
		o := (c * 2) % sdSectorBytes
		return int(sec[o]) | (int(sec[o+1]) << 8)
	}

	var out []SDCardFile
	for i := 0; i < rootEntries; i++ {
		sec := sd.sectors[uint32(rootStart+(i*32)/sdSectorBytes)]
		at := (i * 32) % sdSectorBytes
		if sec[at] == 0 {
			break
		}
		attr := sec[at+11]
		if sec[at] == 0xE5 || attr == 0x0F || (attr&0x18) != 0 {
			continue
		}
		size := int(binary.LittleEndian.Uint32(sec[at+28 : at+32]))
		if size > 16<<20 {
			continue
		}
		body := make([]byte, size)
		cluster := int(binary.LittleEndian.Uint16(sec[at+26 : at+28]))
		got := 0
		for guard := 0; got < size && cluster >= 2 && cluster < 0xFFF8 && guard < sdMaxClusters; guard++ {
			for s := 0; s < perCluster && got < size; s++ {
				part := sd.sectors[uint32(dataStart+(cluster-2)*perCluster+s)]
				n := min(sdSectorBytes, size-got)
				copy(body[got:got+n], part[:n])
				got += n
			}
			cluster = fatEntry(cluster)
		}
		out = append(out, SDCardFile{Name: formatFATName(sec[at : at+11]), Data: body})
	}
	return out
}

// MountFolder reads all regular files from dir into the virtual FAT16 SD card and pushes them to Engine.
func (sd *VirtualSDCard) MountFolder(eng *Engine, dir string, csPad int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var files []SDCardFile
	var totalBytes int
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() > 8<<20 {
			continue
		}
		if totalBytes+int(info.Size()) > 14<<20 {
			break
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		files = append(files, SDCardFile{Name: e.Name(), Data: raw})
		totalBytes += len(raw)
	}
	sd.mu.Lock()
	sd.mountedDir = dir
	sd.enabled = true
	sd.loadFilesLocked(files)
	sd.mu.Unlock()
	sd.PushToEngine(eng, true, csPad)
	return nil
}

// UnmountFolder unlinks the host directory and resets to the default in-memory card.
func (sd *VirtualSDCard) UnmountFolder(eng *Engine, keepEnabled bool, csPad int) {
	sd.mu.Lock()
	sd.mountedDir = ""
	sd.enabled = keepEnabled
	sd.loadFilesLocked([]SDCardFile{{Name: "HELLO.TXT", Data: []byte("Hello from lioside virtual SD card!\n")}})
	sd.mu.Unlock()
	sd.PushToEngine(eng, keepEnabled, csPad)
}

// PushToEngine uploads all populated FAT16 sectors into the native Rust SD card controller.
func (sd *VirtualSDCard) PushToEngine(eng *Engine, enabled bool, csPad int) {
	if eng == nil {
		return
	}
	sd.mu.Lock()
	sd.enabled = enabled
	eng.SDClear()
	eng.SetSDConfig(enabled, csPad)
	if enabled {
		for lba, sec := range sd.sectors {
			eng.SDPutSector(lba, sec[:])
		}
	}
	sd.mu.Unlock()
}

// PullDirtyAndSync drains any sectors written by firmware from Engine and writes updated files back to MountedDir.
func (sd *VirtualSDCard) PullDirtyAndSync(eng *Engine) int {
	if eng == nil {
		return 0
	}
	sd.mu.Lock()
	changed := 0
	for i := 0; i < 128; i++ {
		lba, ok := eng.SDPopDirty(sd.dirtyBuf[:])
		if !ok {
			break
		}
		sd.sectors[lba] = sd.dirtyBuf
		sd.writes++
		changed++
	}
	dir := sd.mountedDir
	var files []SDCardFile
	if changed > 0 && dir != "" {
		files = sd.extractFilesLocked()
	}
	sd.mu.Unlock()

	if len(files) > 0 && dir != "" {
		for _, f := range files {
			if f.Name == "" || strings.ContainsAny(f.Name, `/\`) {
				continue
			}
			_ = os.WriteFile(filepath.Join(dir, f.Name), f.Data, 0o644)
		}
	}
	return changed
}

// Snapshot returns a UI-safe summary of the SD card's mounted folder and root files.
func (sd *VirtualSDCard) Snapshot() SDSnapshot {
	sd.mu.Lock()
	defer sd.mu.Unlock()
	files := sd.extractFilesLocked()
	infos := make([]SDCardFileInfo, 0, len(files))
	for _, f := range files {
		infos = append(infos, SDCardFileInfo{Name: f.Name, Size: len(f.Data)})
	}
	slices.SortFunc(infos, func(a, b SDCardFileInfo) int {
		return strings.Compare(a.Name, b.Name)
	})
	return SDSnapshot{
		Enabled:    sd.enabled,
		MountedDir: sd.mountedDir,
		Files:      infos,
		Writes:     sd.writes,
	}
}
