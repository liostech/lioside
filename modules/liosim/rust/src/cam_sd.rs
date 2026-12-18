//! Native OV2640 SCCB (I2C 0x30) sensor registers + SPI microSD Card (FAT16 sparse sectors)
//! matching Lioslab's `packages/sdk/src/library/{pixels.ts,drivers.ts}`.

use std::collections::{HashMap, VecDeque};

/// OV2640 SCCB I2C register bank responder at 7-bit address 0x30.
pub struct Ov2640Sccb {
    pub enabled: bool,
    selected: bool,
    first: bool,
    bank: u8,
    reg: u8,
    bank0: [u8; 256],
    bank1: [u8; 256],
}

impl Ov2640Sccb {
    pub const fn new() -> Self {
        let mut bank1 = [0u8; 256];
        bank1[0x0A] = 0x26; // PID
        bank1[0x0B] = 0x42; // VER
        bank1[0x1C] = 0x7F; // MIDH
        bank1[0x1D] = 0xA2; // MIDL
        Self {
            enabled: false,
            selected: false,
            first: true,
            bank: 0,
            reg: 0,
            bank0: [0u8; 256],
            bank1,
        }
    }

    pub fn reset(&mut self) {
        let en = self.enabled;
        *self = Self::new();
        self.enabled = en;
    }

    pub fn on_start(&mut self, addr7: u8) -> bool {
        if self.enabled && addr7 == 0x30 {
            self.selected = true;
            self.first = true;
            true
        } else {
            self.selected = false;
            false
        }
    }

    pub fn is_selected(&self) -> bool {
        self.enabled && self.selected
    }

    pub fn on_stop(&mut self) {
        self.selected = false;
        self.first = true;
    }

    pub fn on_write(&mut self, b: u8) -> u32 {
        if !self.is_selected() {
            return 0;
        }
        if self.first {
            self.reg = b;
            self.first = false;
        } else {
            if self.reg == 0xFF {
                self.bank = b & 1;
            } else if self.bank != 0 {
                self.bank1[self.reg as usize] = b;
            } else {
                self.bank0[self.reg as usize] = b;
            }
            self.reg = self.reg.wrapping_add(1);
        }
        1
    }

    pub fn on_read(&mut self) -> u32 {
        if !self.is_selected() {
            return 0xFF;
        }
        let v = if self.bank != 0 {
            self.bank1[self.reg as usize]
        } else {
            self.bank0[self.reg as usize]
        };
        self.reg = self.reg.wrapping_add(1);
        v as u32
    }
}

/// 16 MB sparse-sector SPI microSD Card state machine (SDHC, 512-byte sectors).
pub const SD_SECTOR_COUNT: u32 = 32768;

pub struct SpiSdCard {
    pub enabled: bool,
    pub cs_pad: i32, // < 0 means ignore CS pin, >= 0 means active when pads[cs_pad].level == 0
    sectors: HashMap<u32, [u8; 512]>,
    dirty: VecDeque<u32>,
    cmd: Vec<u8>,
    out: VecDeque<u8>,
    idle: bool,
    app: bool,
    stream: i64,
    write_at: i64,
    many: bool,
    block: Option<Vec<u8>>,
}

impl SpiSdCard {
    pub fn new() -> Self {
        Self {
            enabled: false,
            cs_pad: -1,
            sectors: HashMap::new(),
            dirty: VecDeque::new(),
            cmd: Vec::with_capacity(6),
            out: VecDeque::with_capacity(520),
            idle: true,
            app: false,
            stream: -1,
            write_at: -1,
            many: false,
            block: None,
        }
    }

    pub fn reset_protocol(&mut self) {
        self.cmd.clear();
        self.out.clear();
        self.idle = true;
        self.app = false;
        self.stream = -1;
        self.write_at = -1;
        self.many = false;
        self.block = None;
    }

    pub fn clear_sectors(&mut self) {
        self.sectors.clear();
        self.dirty.clear();
        self.reset_protocol();
    }

    pub fn put_sector(&mut self, lba: u32, data: &[u8]) {
        if lba >= SD_SECTOR_COUNT || data.len() < 512 {
            return;
        }
        let mut s = [0u8; 512];
        s.copy_from_slice(&data[..512]);
        self.sectors.insert(lba, s);
    }

    pub fn get_sector(&self, lba: u32) -> [u8; 512] {
        self.sectors.get(&lba).copied().unwrap_or([0u8; 512])
    }

    pub fn pop_dirty(&mut self) -> Option<(u32, [u8; 512])> {
        let lba = self.dirty.pop_front()?;
        Some((lba, self.get_sector(lba)))
    }

    pub fn transfer_byte(&mut self, b: u8) -> u8 {
        if self.out.is_empty() && self.stream >= 0 && (self.stream as u32) < SD_SECTOR_COUNT {
            let s = self.get_sector(self.stream as u32);
            self.stream += 1;
            push_data_packet(&mut self.out, &s);
        }
        let reply = self.out.pop_front().unwrap_or(0xFF);

        if let Some(ref mut blk) = self.block {
            blk.push(b);
            if blk.len() == 514 {
                if self.write_at >= 0 && (self.write_at as u32) < SD_SECTOR_COUNT {
                    let lba = self.write_at as u32;
                    let mut s = [0u8; 512];
                    s.copy_from_slice(&blk[..512]);
                    self.sectors.insert(lba, s);
                    if self.dirty.len() < 4096 {
                        self.dirty.push_back(lba);
                    }
                }
                self.block = None;
                if self.many {
                    self.write_at += 1;
                } else {
                    self.write_at = -1;
                }
                self.out.clear();
                self.out.push_back(0xE5); // Data accepted
            }
            return reply;
        }

        if self.write_at >= 0 && self.cmd.is_empty() {
            let token = if self.many { 0xFC } else { 0xFE };
            if b == token {
                self.block = Some(Vec::with_capacity(514));
                return reply;
            }
            if self.many && b == 0xFD {
                self.write_at = -1;
                return reply;
            }
        }

        if !self.cmd.is_empty() || (b & 0xC0) == 0x40 {
            self.cmd.push(b);
            if self.cmd.len() == 6 {
                let c = self.cmd[0] & 63;
                let arg = u32::from_be_bytes([self.cmd[1], self.cmd[2], self.cmd[3], self.cmd[4]]);
                self.cmd.clear();
                self.run_cmd(c, arg);
            }
        }
        reply
    }

    fn run_cmd(&mut self, c: u8, arg: u32) {
        let r1 = if self.idle { 1u8 } else { 0u8 };
        let is_app = self.app;
        self.app = false;
        self.out.clear();
        self.out.push_back(0xFF);

        match (is_app, c) {
            (_, 12) => {
                self.stream = -1;
                self.out.push_back(0xFF);
                self.out.push_back(r1);
            }
            (_, 0) => {
                self.idle = true;
                self.stream = -1;
                self.write_at = -1;
                self.block = None;
                self.out.push_back(1);
            }
            (_, 8) => {
                self.out.extend([r1, 0, 0, 1, (arg & 0xFF) as u8]);
            }
            (_, 55) => {
                self.app = true;
                self.out.push_back(r1);
            }
            (true, 41) => {
                self.idle = false;
                self.out.push_back(0);
            }
            (true, 13) => {
                self.out.push_back(r1);
                self.out.push_back(0);
                push_data_packet(&mut self.out, &[0u8; 64]);
            }
            (true, 51) => {
                self.out.push_back(r1);
                push_data_packet(&mut self.out, &[2, 0x35, 0x80, 0, 0, 0, 0, 0]);
            }
            (_, 58) => {
                let ocr0 = if self.idle { 0x40 } else { 0xC0 }; // SDHC CCS=1
                self.out.extend([r1, ocr0, 0xFF, 0x80, 0]);
            }
            (_, 59) | (_, 16) | (true, 23) | (true, 42) => {
                self.out.push_back(r1);
            }
            (_, 13) => {
                self.out.extend([r1, 0]);
            }
            (_, 9) => {
                // CSD v2.0 for 16 MB card
                let n = SD_SECTOR_COUNT / 1024 - 1;
                self.out.push_back(r1);
                push_data_packet(
                    &mut self.out,
                    &[
                        0x40, 0x0E, 0, 0x32, 0x5B, 0x59, 0,
                        ((n >> 16) & 63) as u8, ((n >> 8) & 255) as u8, (n & 255) as u8,
                        0x7F, 0x80, 0x0A, 0x40, 0, 1,
                    ],
                );
            }
            (_, 10) => {
                self.out.push_back(r1);
                push_data_packet(
                    &mut self.out,
                    &[1, b'L', b'I', b'L', b'I', b'O', b'S', b'D', 0x10, 0, 0, 0, 1, 1, 0xA1, 1],
                );
            }
            (_, 17) => {
                if self.idle || arg >= SD_SECTOR_COUNT {
                    self.out.push_back(if self.idle { 5 } else { 0x40 });
                } else {
                    self.out.push_back(0);
                    let s = self.get_sector(arg);
                    push_data_packet(&mut self.out, &s);
                }
            }
            (_, 18) => {
                if self.idle || arg >= SD_SECTOR_COUNT {
                    self.out.push_back(if self.idle { 5 } else { 0x40 });
                } else {
                    self.out.push_back(0);
                    let s = self.get_sector(arg);
                    self.stream = (arg as i64) + 1;
                    push_data_packet(&mut self.out, &s);
                }
            }
            (_, 24) | (_, 25) => {
                if self.idle || arg >= SD_SECTOR_COUNT {
                    self.out.push_back(if self.idle { 5 } else { 0x40 });
                } else {
                    self.write_at = arg as i64;
                    self.many = c == 25;
                    self.block = None;
                    self.out.push_back(0);
                }
            }
            _ => {
                self.out.push_back(4); // Illegal command
            }
        }
    }
}

fn crc16_ccitt(d: &[u8]) -> [u8; 2] {
    let mut c: u16 = 0;
    for &b in d {
        c ^= (b as u16) << 8;
        for _ in 0..8 {
            if (c & 0x8000) != 0 {
                c = (c << 1) ^ 0x1021;
            } else {
                c <<= 1;
            }
        }
    }
    [(c >> 8) as u8, (c & 0xFF) as u8]
}

fn push_data_packet(out: &mut VecDeque<u8>, data: &[u8]) {
    out.push_back(0xFF);
    out.push_back(0xFE);
    out.extend(data);
    out.extend(crc16_ccitt(data));
}
