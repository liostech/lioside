//! Native cross-platform I2S audio (Speaker output + Mic input via `cpal` CoreAudio/ALSA/WASAPI)
//! with resampling, test-tone/noise synthesis, and WAV playback for Lioslab's `AUDIO_CFG/TX/RX`.

use cpal::traits::{DeviceTrait, HostTrait, StreamTrait};
use std::collections::VecDeque;
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering};
use std::sync::{mpsc, Arc, Mutex};

pub const MIC_OFF: u32 = 0;
pub const MIC_TONE: u32 = 1;
pub const MIC_NOISE: u32 = 2;
pub const MIC_LIVE: u32 = 3;
pub const MIC_WAV: u32 = 4;

const MAX_RING_SAMPLES: usize = 48_000; // ~1s @ 48 kHz mono

struct WavData {
    samples: Vec<f32>,
    pos: f64,
    rate: u32,
}

enum StreamCmd {
    EnsureSpeaker,
    EnsureMic,
    StopMic,
    StopAll,
}

pub struct AudioEngine {
    pub tx_rate: AtomicU32,
    pub tx_bits: AtomicU32,
    pub tx_ch: AtomicU32,
    pub rx_rate: AtomicU32,
    pub rx_bits: AtomicU32,
    pub rx_ch: AtomicU32,

    pub speaker_muted: AtomicBool,
    pub speaker_vol: AtomicU32, // 0..100
    pub speaker_vu: AtomicU32,  // 0..1000
    pub mic_mode: AtomicU32,
    pub mic_freq: AtomicU32,
    pub mic_vu: AtomicU32, // 0..1000

    spk_ring: Arc<Mutex<VecDeque<f32>>>,
    mic_ring: Arc<Mutex<VecDeque<f32>>>,
    spk_out_rate: Arc<AtomicU32>,
    mic_in_rate: Arc<AtomicU32>,

    cmd_tx: Mutex<mpsc::Sender<StreamCmd>>,

    wav: Mutex<WavData>,
    phase: Mutex<f64>,
    rng: AtomicU32,
}

impl AudioEngine {
    pub fn new() -> Self {
        let spk_ring = Arc::new(Mutex::new(VecDeque::with_capacity(8192)));
        let mic_ring = Arc::new(Mutex::new(VecDeque::with_capacity(8192)));
        let spk_out_rate = Arc::new(AtomicU32::new(48000));
        let mic_in_rate = Arc::new(AtomicU32::new(48000));
        let (cmd_tx, cmd_rx) = mpsc::channel::<StreamCmd>();

        let sr = Arc::clone(&spk_ring);
        let mr = Arc::clone(&mic_ring);
        let srate = Arc::clone(&spk_out_rate);
        let mrate = Arc::clone(&mic_in_rate);
        std::thread::Builder::new()
            .name("liosim-audio".to_string())
            .spawn(move || {
                let mut spk_stream: Option<cpal::Stream> = None;
                let mut mic_stream: Option<cpal::Stream> = None;
                while let Ok(cmd) = cmd_rx.recv() {
                    match cmd {
                        StreamCmd::EnsureSpeaker => {
                            if spk_stream.is_none() {
                                spk_stream = open_speaker_stream(Arc::clone(&sr), Arc::clone(&srate));
                            }
                        }
                        StreamCmd::EnsureMic => {
                            if mic_stream.is_none() {
                                mic_stream = open_mic_stream(Arc::clone(&mr), Arc::clone(&mrate));
                            }
                        }
                        StreamCmd::StopMic => {
                            mic_stream = None;
                        }
                        StreamCmd::StopAll => {
                            spk_stream = None;
                            mic_stream = None;
                        }
                    }
                }
            })
            .ok();

        Self {
            tx_rate: AtomicU32::new(16000),
            tx_bits: AtomicU32::new(16),
            tx_ch: AtomicU32::new(1),
            rx_rate: AtomicU32::new(16000),
            rx_bits: AtomicU32::new(16),
            rx_ch: AtomicU32::new(1),
            speaker_muted: AtomicBool::new(false),
            speaker_vol: AtomicU32::new(80),
            speaker_vu: AtomicU32::new(0),
            mic_mode: AtomicU32::new(MIC_TONE),
            mic_freq: AtomicU32::new(440),
            mic_vu: AtomicU32::new(0),
            spk_ring,
            mic_ring,
            spk_out_rate,
            mic_in_rate,
            cmd_tx: Mutex::new(cmd_tx),
            wav: Mutex::new(WavData { samples: Vec::new(), pos: 0.0, rate: 16000 }),
            phase: Mutex::new(0.0),
            rng: AtomicU32::new(0x1337_BEEF),
        }
    }

    fn send_cmd(&self, cmd: StreamCmd) {
        if let Ok(tx) = self.cmd_tx.lock() {
            let _ = tx.send(cmd);
        }
    }

    pub fn stop_streams(&self) {
        self.send_cmd(StreamCmd::StopAll);
        if let Ok(mut r) = self.spk_ring.lock() {
            r.clear();
        }
        if let Ok(mut r) = self.mic_ring.lock() {
            r.clear();
        }
        self.speaker_vu.store(0, Ordering::Relaxed);
        self.mic_vu.store(0, Ordering::Relaxed);
    }

    pub fn set_speaker(&self, muted: bool, vol: u32) {
        self.speaker_muted.store(muted, Ordering::Relaxed);
        self.speaker_vol.store(vol.min(100), Ordering::Relaxed);
        if muted {
            if let Ok(mut r) = self.spk_ring.lock() {
                r.clear();
            }
        }
    }

    pub fn set_mic_mode(&self, mode: u32, freq_hz: u32) {
        self.mic_mode.store(mode, Ordering::Relaxed);
        if freq_hz >= 50 && freq_hz <= 8000 {
            self.mic_freq.store(freq_hz, Ordering::Relaxed);
        }
        if mode == MIC_LIVE {
            self.send_cmd(StreamCmd::EnsureMic);
        } else {
            self.send_cmd(StreamCmd::StopMic);
        }
    }

    pub fn load_wav_i16(&self, pcm: &[i16], rate: u32) {
        if let Ok(mut w) = self.wav.lock() {
            w.samples = pcm.iter().map(|&s| (s as f32) / 32768.0).collect();
            w.pos = 0.0;
            w.rate = rate.max(8000);
        }
    }

    /// Handle `AUDIO_CFG`: 7 little-endian u32 words `[rx, rate, bits, ch, sck, ws, sd]`.
    pub fn on_cfg(&self, raw: &[u8]) {
        if raw.len() < 16 {
            return;
        }
        let w = |i: usize| u32::from_le_bytes([raw[i * 4], raw[i * 4 + 1], raw[i * 4 + 2], raw[i * 4 + 3]]);
        let rx = w(0) != 0;
        let rate = w(1).clamp(4000, 96000);
        let bits = match w(2) {
            8 | 16 | 24 | 32 => w(2),
            _ => 16,
        };
        let ch = w(3).clamp(1, 2);
        if rx {
            self.rx_rate.store(rate, Ordering::Relaxed);
            self.rx_bits.store(bits, Ordering::Relaxed);
            self.rx_ch.store(ch, Ordering::Relaxed);
        } else {
            self.tx_rate.store(rate, Ordering::Relaxed);
            self.tx_bits.store(bits, Ordering::Relaxed);
            self.tx_ch.store(ch, Ordering::Relaxed);
        }
    }

    /// Handle `AUDIO_TX`: MCU sends raw PCM bytes to speaker (`max98357a`).
    pub fn on_tx(&self, raw: &[u8]) {
        let bits = self.tx_bits.load(Ordering::Relaxed);
        let ch = self.tx_ch.load(Ordering::Relaxed).max(1) as usize;
        let in_rate = self.tx_rate.load(Ordering::Relaxed).max(4000) as f32;
        let bps = ((bits + 7) / 8).max(1) as usize;
        let frame_bytes = bps * ch;
        if frame_bytes == 0 || raw.len() < frame_bytes {
            return;
        }

        let frames = raw.len() / frame_bytes;
        let mut mono = Vec::with_capacity(frames);
        let mut peak = 0.0f32;
        for f in 0..frames {
            let mut acc = 0.0f32;
            for c in 0..ch {
                let off = f * frame_bytes + c * bps;
                let s = decode_pcm_sample(&raw[off..off + bps], bits);
                acc += s;
            }
            let m = acc / (ch as f32);
            let a = m.abs();
            if a > peak {
                peak = a;
            }
            mono.push(m);
        }
        self.speaker_vu.store((peak.min(1.0) * 1000.0) as u32, Ordering::Relaxed);

        if self.speaker_muted.load(Ordering::Relaxed) {
            return;
        }
        self.ensure_speaker_stream();

        let out_rate = self.spk_out_rate.load(Ordering::Relaxed).max(8000) as f32;
        let vol = (self.speaker_vol.load(Ordering::Relaxed) as f32) / 100.0;
        let ratio = out_rate / in_rate;
        let out_count = ((mono.len() as f32) * ratio).round().max(1.0) as usize;

        if let Ok(mut ring) = self.spk_ring.lock() {
            if ring.len() + out_count > MAX_RING_SAMPLES {
                let drop_n = (ring.len() + out_count).saturating_sub(MAX_RING_SAMPLES);
                let actual = drop_n.min(ring.len());
                ring.drain(..actual);
            }
            for i in 0..out_count {
                let src = (i as f32) / ratio;
                let idx = (src as usize).min(mono.len() - 1);
                let next = (idx + 1).min(mono.len() - 1);
                let frac = src - (idx as f32);
                let sample = (mono[idx] * (1.0 - frac) + mono[next] * frac) * vol;
                ring.push_back(sample.clamp(-1.0, 1.0));
            }
        }
    }

    /// Synthesize a short buzzer tone slice into the speaker output ring (for PWM piezo buzzers).
    pub fn push_buzzer_slice(&self, freq_hz: f32, duration_ms: f32) {
        if freq_hz < 40.0 || freq_hz > 12000.0 || self.speaker_muted.load(Ordering::Relaxed) {
            return;
        }
        self.ensure_speaker_stream();
        let out_rate = self.spk_out_rate.load(Ordering::Relaxed).max(8000) as f32;
        let count = ((out_rate * duration_ms) / 1000.0).clamp(64.0, 2400.0) as usize;
        let vol = (self.speaker_vol.load(Ordering::Relaxed) as f32) / 100.0 * 0.25;
        let mut phase = self.phase.lock().unwrap_or_else(|e| e.into_inner());
        let step = (2.0 * std::f64::consts::PI * (freq_hz as f64)) / (out_rate as f64);
        if let Ok(mut ring) = self.spk_ring.lock() {
            if ring.len() > count * 3 {
                return; // already buffered
            }
            for _ in 0..count {
                // Soft square-ish piezo timbre (fundamental + light 3rd harmonic)
                let s = ((*phase).sin() + 0.25 * (3.0 * *phase).sin()) as f32 * vol;
                *phase = (*phase + step) % (2.0 * std::f64::consts::PI);
                ring.push_back(s.clamp(-1.0, 1.0));
            }
        }
        self.speaker_vu.store((vol.min(1.0) * 1000.0) as u32, Ordering::Relaxed);
    }

    /// Handle `AUDIO_RX`: fill `dst` with PCM samples from Mic (`inmp441`).
    pub fn on_rx(&self, dst: &mut [u8]) -> usize {
        let bits = self.rx_bits.load(Ordering::Relaxed);
        let ch = self.rx_ch.load(Ordering::Relaxed).max(1) as usize;
        let rate = self.rx_rate.load(Ordering::Relaxed).max(4000);
        let bps = ((bits + 7) / 8).max(1) as usize;
        let frame_bytes = bps * ch;
        if frame_bytes == 0 || dst.len() < frame_bytes {
            dst.fill(0);
            return dst.len();
        }
        let frames = dst.len() / frame_bytes;
        let mode = self.mic_mode.load(Ordering::Relaxed);
        let mut peak = 0.0f32;

        match mode {
            MIC_OFF => {
                dst.fill(0);
                self.mic_vu.store(0, Ordering::Relaxed);
                return dst.len();
            }
            MIC_TONE => {
                let freq = self.mic_freq.load(Ordering::Relaxed).max(50) as f64;
                let step = 2.0 * std::f64::consts::PI * freq / (rate as f64);
                let mut ph = self.phase.lock().unwrap_or_else(|e| e.into_inner());
                for f in 0..frames {
                    let s = ((*ph).sin() as f32) * 0.65;
                    *ph = (*ph + step) % (2.0 * std::f64::consts::PI);
                    peak = peak.max(s.abs());
                    for c in 0..ch {
                        let off = f * frame_bytes + c * bps;
                        encode_pcm_sample(&mut dst[off..off + bps], bits, s);
                    }
                }
            }
            MIC_NOISE => {
                let mut x = self.rng.load(Ordering::Relaxed);
                if x == 0 {
                    x = 0xACE1_u32;
                }
                for f in 0..frames {
                    x ^= x << 13;
                    x ^= x >> 17;
                    x ^= x << 5;
                    let s = ((x as i32) as f32 / (i32::MAX as f32)) * 0.35;
                    peak = peak.max(s.abs());
                    for c in 0..ch {
                        let off = f * frame_bytes + c * bps;
                        encode_pcm_sample(&mut dst[off..off + bps], bits, s);
                    }
                }
                self.rng.store(x, Ordering::Relaxed);
            }
            MIC_LIVE => {
                self.ensure_mic_stream();
                let in_rate = self.mic_in_rate.load(Ordering::Relaxed).max(8000) as f64;
                let step = in_rate / (rate as f64);
                let mut ring = self.mic_ring.lock().unwrap_or_else(|e| e.into_inner());
                let mut acc = 0.0f64;
                for f in 0..frames {
                    let s = ring.front().copied().unwrap_or(0.0);
                    acc += step;
                    while acc >= 1.0 && !ring.is_empty() {
                        ring.pop_front();
                        acc -= 1.0;
                    }
                    peak = peak.max(s.abs());
                    for c in 0..ch {
                        let off = f * frame_bytes + c * bps;
                        encode_pcm_sample(&mut dst[off..off + bps], bits, s);
                    }
                }
            }
            MIC_WAV => {
                let mut w = self.wav.lock().unwrap_or_else(|e| e.into_inner());
                if w.samples.is_empty() {
                    dst.fill(0);
                } else {
                    let step = (w.rate as f64) / (rate as f64);
                    let len = w.samples.len() as f64;
                    for f in 0..frames {
                        let idx = (w.pos as usize) % w.samples.len();
                        let s = w.samples[idx];
                        w.pos = (w.pos + step) % len;
                        peak = peak.max(s.abs());
                        for c in 0..ch {
                            let off = f * frame_bytes + c * bps;
                            encode_pcm_sample(&mut dst[off..off + bps], bits, s);
                        }
                    }
                }
            }
            _ => dst.fill(0),
        }

        self.mic_vu.store((peak.min(1.0) * 1000.0) as u32, Ordering::Relaxed);
        dst.len()
    }

    fn ensure_speaker_stream(&self) {
        self.send_cmd(StreamCmd::EnsureSpeaker);
    }

    fn ensure_mic_stream(&self) {
        self.send_cmd(StreamCmd::EnsureMic);
    }
}

fn open_speaker_stream(ring: Arc<Mutex<VecDeque<f32>>>, out_rate_out: Arc<AtomicU32>) -> Option<cpal::Stream> {
    let host = cpal::default_host();
    let dev = host.default_output_device()?;
    let cfg = dev.default_output_config().ok()?;
    let out_rate = cfg.sample_rate().0;
    let out_ch = cfg.channels() as usize;
    out_rate_out.store(out_rate, Ordering::Relaxed);

    let stream_cfg: cpal::StreamConfig = cfg.clone().into();
    let err_fn = |_| {};
    let res = match cfg.sample_format() {
        cpal::SampleFormat::F32 => dev.build_output_stream(
            &stream_cfg,
            move |data: &mut [f32], _| {
                let mut r = ring.lock().unwrap_or_else(|e| e.into_inner());
                for frame in data.chunks_mut(out_ch) {
                    let s = r.pop_front().unwrap_or(0.0);
                    for ch in frame.iter_mut() {
                        *ch = s;
                    }
                }
            },
            err_fn,
            None,
        ),
        cpal::SampleFormat::I16 => dev.build_output_stream(
            &stream_cfg,
            move |data: &mut [i16], _| {
                let mut r = ring.lock().unwrap_or_else(|e| e.into_inner());
                for frame in data.chunks_mut(out_ch) {
                    let s = (r.pop_front().unwrap_or(0.0) * 32767.0) as i16;
                    for ch in frame.iter_mut() {
                        *ch = s;
                    }
                }
            },
            err_fn,
            None,
        ),
        _ => return None,
    };
    let stream = res.ok()?;
    stream.play().ok()?;
    Some(stream)
}

fn open_mic_stream(ring: Arc<Mutex<VecDeque<f32>>>, in_rate_out: Arc<AtomicU32>) -> Option<cpal::Stream> {
    let host = cpal::default_host();
    let dev = host.default_input_device()?;
    let cfg = dev.default_input_config().ok()?;
    let in_rate = cfg.sample_rate().0;
    let in_ch = cfg.channels().max(1) as usize;
    in_rate_out.store(in_rate, Ordering::Relaxed);

    let stream_cfg: cpal::StreamConfig = cfg.clone().into();
    let err_fn = |_| {};
    let res = match cfg.sample_format() {
        cpal::SampleFormat::F32 => dev.build_input_stream(
            &stream_cfg,
            move |data: &[f32], _| {
                let mut r = ring.lock().unwrap_or_else(|e| e.into_inner());
                for frame in data.chunks(in_ch) {
                    let s = frame[0];
                    if r.len() >= MAX_RING_SAMPLES {
                        r.pop_front();
                    }
                    r.push_back(s);
                }
            },
            err_fn,
            None,
        ),
        cpal::SampleFormat::I16 => dev.build_input_stream(
            &stream_cfg,
            move |data: &[i16], _| {
                let mut r = ring.lock().unwrap_or_else(|e| e.into_inner());
                for frame in data.chunks(in_ch) {
                    let s = (frame[0] as f32) / 32768.0;
                    if r.len() >= MAX_RING_SAMPLES {
                        r.pop_front();
                    }
                    r.push_back(s);
                }
            },
            err_fn,
            None,
        ),
        _ => return None,
    };
    let stream = res.ok()?;
    stream.play().ok()?;
    Some(stream)
}

fn decode_pcm_sample(b: &[u8], bits: u32) -> f32 {
    match bits {
        8 => ((b[0] as i8) as f32) / 128.0,
        16 if b.len() >= 2 => (i16::from_le_bytes([b[0], b[1]]) as f32) / 32768.0,
        24 if b.len() >= 3 => {
            let v = ((b[0] as i32) | ((b[1] as i32) << 8) | ((b[2] as i32) << 16)) << 8;
            (v as f32) / (i32::MAX as f32)
        }
        32 if b.len() >= 4 => (i32::from_le_bytes([b[0], b[1], b[2], b[3]]) as f32) / (i32::MAX as f32),
        _ => 0.0,
    }
}

fn encode_pcm_sample(dst: &mut [u8], bits: u32, s: f32) {
    let clamped = s.clamp(-1.0, 1.0);
    match bits {
        8 => dst[0] = (clamped * 127.0) as i8 as u8,
        16 if dst.len() >= 2 => {
            let v = (clamped * 32767.0) as i16;
            dst[..2].copy_from_slice(&v.to_le_bytes());
        }
        24 if dst.len() >= 3 => {
            let v = (clamped * 8_388_607.0) as i32;
            dst[0] = (v & 0xFF) as u8;
            dst[1] = ((v >> 8) & 0xFF) as u8;
            dst[2] = ((v >> 16) & 0xFF) as u8;
        }
        32 if dst.len() >= 4 => {
            let v = (clamped * (i32::MAX as f32)) as i32;
            dst[..4].copy_from_slice(&v.to_le_bytes());
        }
        _ => {}
    }
}
