//! Native LLVM -O3 Rust cdylib wrapping Lioslab's 5 embedded MCU SoC families
//! (AVR, ESP32/C3/S3/C6/H2/P4, RP2040/RP2350, STM32F1/F4, nRF52) for MyGo FFI (CGO_ENABLED=0).
//!
//! Eliminates WASM compilation, linear-memory bounds checks, and JIT overhead completely.
#![allow(clippy::missing_safety_doc, dead_code)]

mod audio;
mod cam_sd;

use audio::AudioEngine;
use cam_sd::{Ov2640Sccb, SpiSdCard};
use core::ptr::addr_of_mut;
use std::collections::VecDeque;
use std::sync::OnceLock;
use lio_core::{
    Host, Machine, PinState, ABI_VERSION,
    AUDIO_CFG, AUDIO_RX, AUDIO_TX,
    BT_RECV, BT_RESET, BT_SEND,
    I2C_READ, I2C_START, I2C_STOP, I2C_WRITE,
    NET_LINK, NET_NAME, NET_RECV, NET_SEND,
};
use soc_avr::chip::{MAX_EEPROM as AVR_MAX_EEPROM, MAX_FLASH as AVR_MAX_FLASH, MAX_SRAM as AVR_MAX_SRAM};
use soc_avr::Avr;
use soc_esp::{
    c3::Esp32C3,
    clamp_flash_size,
    rv_next::{EspRvNext, NextChip},
    sys::Mem as EspMem,
    xtensa::EspXtensa,
    Chip as EspChip, FLASH_SIZE as ESP_DEFAULT_FLASH, MAX_FLASH_SIZE as ESP_MAX_FLASH,
    REG_WORDS as ESP_REG_WORDS,
};
use soc_nrf52::{Nrf52, FLASH_BASE as NRF_FLASH_BASE, FLASH_SIZE as NRF_FLASH_SIZE, SRAM_BASE as NRF_SRAM_BASE, SRAM_SIZE as NRF_SRAM_SIZE};
use soc_rp2040::{
    Rp2040, FLASH_BASE as RP_FLASH_BASE, FLASH_SIZE as RP_FLASH_SIZE,
    FLASH_SIZE_2350 as RP_FLASH_SIZE_2350, ROM_SIZE as RP_ROM_SIZE,
    SRAM_SIZE as RP_SRAM_SIZE, SRAM_SIZE_2350 as RP_SRAM_SIZE_2350,
};
use soc_stm32f1::{
    Stm32, FLASH_BASE as STM_FLASH_BASE, FLASH_SIZE as STM_FLASH_SIZE,
    FLASH_SIZE_F4 as STM_FLASH_SIZE_F4, SRAM_BASE as STM_SRAM_BASE,
    SRAM_SIZE as STM_SRAM_SIZE, SRAM_SIZE_F4 as STM_SRAM_SIZE_F4,
};

pub const FAMILY_AVR: u32 = 0;
pub const FAMILY_ESP: u32 = 1;
pub const FAMILY_RP2040: u32 = 2;
pub const FAMILY_STM32: u32 = 3;
pub const FAMILY_NRF52: u32 = 4;

pub const EV_PIN: u32 = 1;
pub const EV_UART: u32 = 2;
pub const EV_I2C: u32 = 3;
pub const EV_SPI: u32 = 4;

const ESP_ROM_SIZE: usize = 0x70000;
const ESP_PSRAM_SIZE: usize = 8 << 20;
const MMAP_THRESHOLD: usize = 256 << 10; // >= 256 KB uses mmap/munmap for zero-on-demand & instant OS return

#[cfg(unix)]
mod os_mem {
    use core::ffi::c_void;

    const PROT_READ: i32 = 1;
    const PROT_WRITE: i32 = 2;
    const MAP_PRIVATE: i32 = 0x02;
    const MAP_FIXED: i32 = 0x10;
    #[cfg(any(target_os = "macos", target_os = "ios", target_os = "freebsd", target_os = "openbsd", target_os = "netbsd"))]
    const MAP_ANON: i32 = 0x1000;
    #[cfg(target_os = "linux")]
    const MAP_ANON: i32 = 0x20;

    extern "C" {
        fn mmap(addr: *mut c_void, len: usize, prot: i32, flags: i32, fd: i32, offset: isize) -> *mut c_void;
        fn munmap(addr: *mut c_void, len: usize) -> i32;
    }

    pub unsafe fn alloc_anon(len: usize) -> Option<*mut u8> {
        let ptr = mmap(core::ptr::null_mut(), len, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
        if ptr.is_null() || ptr as usize == usize::MAX {
            None
        } else {
            Some(ptr as *mut u8)
        }
    }

    /// Atomically replaces an anonymous mapping with fresh copy-on-write zero pages at the exact same address,
    /// returning dirty physical pages to the OS while keeping the pointer & &'static slice 100% valid.
    pub unsafe fn reclaim_zeroed(ptr: *mut u8, len: usize) {
        if !ptr.is_null() && len >= super::MMAP_THRESHOLD {
            let _ = mmap(ptr as *mut c_void, len, PROT_READ | PROT_WRITE, MAP_FIXED | MAP_PRIVATE | MAP_ANON, -1, 0);
        }
    }

    pub unsafe fn free_anon(ptr: *mut u8, len: usize) {
        if !ptr.is_null() && len > 0 {
            let _ = munmap(ptr as *mut c_void, len);
        }
    }
}

enum OwnedBuf {
    Heap(Box<[u8]>),
    #[cfg(unix)]
    Mmap {
        ptr: *mut u8,
        len: usize,
    },
}

impl OwnedBuf {
    fn new_zeroed(len: usize) -> Self {
        #[cfg(unix)]
        if len >= MMAP_THRESHOLD {
            if let Some(ptr) = unsafe { os_mem::alloc_anon(len) } {
                return OwnedBuf::Mmap { ptr, len };
            }
        }
        OwnedBuf::Heap(vec![0u8; len].into_boxed_slice())
    }

    fn new_filled(len: usize, fill: u8) -> Self {
        if fill == 0 {
            return Self::new_zeroed(len);
        }
        let mut buf = Self::new_zeroed(len);
        unsafe {
            core::ptr::write_bytes(buf.as_mut_ptr(), fill, len);
        }
        buf
    }

    fn as_mut_ptr(&mut self) -> *mut u8 {
        match self {
            OwnedBuf::Heap(b) => b.as_mut_ptr(),
            #[cfg(unix)]
            OwnedBuf::Mmap { ptr, .. } => *ptr,
        }
    }

    fn len(&self) -> usize {
        match self {
            OwnedBuf::Heap(b) => b.len(),
            #[cfg(unix)]
            OwnedBuf::Mmap { len, .. } => *len,
        }
    }
}

impl Drop for OwnedBuf {
    fn drop(&mut self) {
        #[cfg(unix)]
        if let OwnedBuf::Mmap { ptr, len } = *self {
            unsafe {
                os_mem::free_anon(ptr, len);
            }
        }
    }
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NativeEvent {
    pub cycle: u64,
    pub kind: u32,
    pub port_or_pin: u32,
    pub value: u32,
    pub _pad: u32,
}

#[derive(Clone, Copy)]
struct Region {
    ptr: *mut u8,
    len: usize,
    base: u32,
}

#[allow(clippy::large_enum_variant)]
enum ActiveSoc {
    Avr {
        soc: Box<Avr>,
        variant: u32,
        flash_ptr: *mut u8,
        sram_ptr: *mut u8,
        eeprom_ptr: *mut u8,
    },
    EspC3 {
        soc: Box<Esp32C3>,
        variant: u32,
        flash_ptr: *mut u8,
        flash_len: usize,
        flash_cap: usize,
        flash_idx: usize,
        ram_ptr: *mut u8,
        ram_cap: usize,
        rom_ptr: *mut u8,
        rtc_ptr: *mut u8,
        regs_ptr: *mut u32,
    },
    EspXtensa {
        soc: Box<EspXtensa>,
        variant: u32,
        flash_ptr: *mut u8,
        flash_len: usize,
        flash_cap: usize,
        flash_idx: usize,
        ram_ptr: *mut u8,
        ram_cap: usize,
        rom_ptr: *mut u8,
        rtc_ptr: *mut u8,
        psram_ptr: *mut u8,
        psram_len: usize,
        regs_ptr: *mut u32,
    },
    EspNext {
        soc: Box<EspRvNext>,
        variant: u32,
        flash_ptr: *mut u8,
        flash_len: usize,
        flash_cap: usize,
        flash_idx: usize,
        ram_ptr: *mut u8,
        ram_cap: usize,
        rom_ptr: *mut u8,
        rtc_ptr: *mut u8,
    },
    Rp2040 {
        soc: Box<Rp2040>,
        variant: u32,
        flash_ptr: *mut u8,
        flash_len: usize,
        sram_ptr: *mut u8,
        sram_len: usize,
        rom_ptr: *mut u8,
    },
    Stm32 {
        soc: Box<Stm32>,
        variant: u32,
        flash_ptr: *mut u8,
        flash_len: usize,
        sram_ptr: *mut u8,
        sram_len: usize,
    },
    Nrf52 {
        soc: Box<Nrf52>,
        flash_ptr: *mut u8,
        sram_ptr: *mut u8,
    },
}

impl ActiveSoc {
    fn as_machine(&mut self) -> &mut dyn Machine {
        match self {
            ActiveSoc::Avr { soc, .. } => soc.as_mut(),
            ActiveSoc::EspC3 { soc, .. } => soc.as_mut(),
            ActiveSoc::EspXtensa { soc, .. } => soc.as_mut(),
            ActiveSoc::EspNext { soc, .. } => soc.as_mut(),
            ActiveSoc::Rp2040 { soc, .. } => soc.as_mut(),
            ActiveSoc::Stm32 { soc, .. } => soc.as_mut(),
            ActiveSoc::Nrf52 { soc, .. } => soc.as_mut(),
        }
    }

    fn as_machine_ref(&self) -> &dyn Machine {
        match self {
            ActiveSoc::Avr { soc, .. } => soc.as_ref(),
            ActiveSoc::EspC3 { soc, .. } => soc.as_ref(),
            ActiveSoc::EspXtensa { soc, .. } => soc.as_ref(),
            ActiveSoc::EspNext { soc, .. } => soc.as_ref(),
            ActiveSoc::Rp2040 { soc, .. } => soc.as_ref(),
            ActiveSoc::Stm32 { soc, .. } => soc.as_ref(),
            ActiveSoc::Nrf52 { soc, .. } => soc.as_ref(),
        }
    }

    fn regions(&self) -> Vec<Region> {
        match self {
            ActiveSoc::Avr { variant, flash_ptr, sram_ptr, eeprom_ptr, .. } => {
                let (flash, ram_base, ram, ee) = match variant {
                    1 => (256 << 10, 0x200u32, 8192, 4096),
                    2 => (8 << 10, 0x60, 512, 512),
                    _ => (32 << 10, 0x100, 2048, 1024),
                };
                vec![
                    Region { ptr: *flash_ptr, len: flash, base: 0 },
                    Region { ptr: *sram_ptr, len: ram, base: 0x80_0000 + ram_base },
                    Region { ptr: *eeprom_ptr, len: ee, base: 0x81_0000 },
                ]
            }
            ActiveSoc::EspC3 { variant, flash_ptr, flash_len, ram_ptr, rom_ptr, .. }
            | ActiveSoc::EspXtensa { variant, flash_ptr, flash_len, ram_ptr, rom_ptr, .. }
            | ActiveSoc::EspNext { variant, flash_ptr, flash_len, ram_ptr, rom_ptr, .. } => {
                let (skip, base, total) = match variant {
                    0 => (0x30000usize, 0x3FFA_E000u32, EspChip::Esp32.ram_size()),
                    1 => (0x4000, 0x3FC8_0000, EspChip::C3.ram_size()),
                    2 => (0x18000, 0x3FC8_8000, EspChip::S3.ram_size()),
                    3 => (0, NextChip::C6.ram_base(), NextChip::C6.ram_size()),
                    4 => (0, NextChip::H2.ram_base(), NextChip::H2.ram_size()),
                    _ => (0, NextChip::P4.ram_base(), NextChip::P4.ram_size()),
                };
                let flash_base = match variant {
                    3 => NextChip::C6.flash_base(),
                    4 => NextChip::H2.flash_base(),
                    5 => NextChip::P4.flash_base(),
                    _ => 0xFFC0_0000,
                };
                unsafe {
                    vec![
                        Region { ptr: *flash_ptr, len: *flash_len, base: flash_base },
                        Region { ptr: ram_ptr.add(skip), len: total - skip, base },
                        Region { ptr: *rom_ptr, len: ESP_ROM_SIZE, base: 0x4000_0000 },
                    ]
                }
            }
            ActiveSoc::Rp2040 { flash_ptr, flash_len, sram_ptr, sram_len, rom_ptr, .. } => vec![
                Region { ptr: *flash_ptr, len: *flash_len, base: RP_FLASH_BASE },
                Region { ptr: *sram_ptr, len: *sram_len, base: 0x2000_0000 },
                Region { ptr: *rom_ptr, len: RP_ROM_SIZE, base: 0 },
            ],
            ActiveSoc::Stm32 { flash_ptr, flash_len, sram_ptr, sram_len, .. } => vec![
                Region { ptr: *flash_ptr, len: *flash_len, base: STM_FLASH_BASE },
                Region { ptr: *sram_ptr, len: *sram_len, base: STM_SRAM_BASE },
            ],
            ActiveSoc::Nrf52 { flash_ptr, sram_ptr, .. } => vec![
                Region { ptr: *flash_ptr, len: NRF_FLASH_SIZE, base: NRF_FLASH_BASE },
                Region { ptr: *sram_ptr, len: NRF_SRAM_SIZE, base: NRF_SRAM_BASE },
            ],
        }
    }

    fn set_flash_size(&mut self, owned_u8: &mut [OwnedBuf], bytes: u32) -> u32 {
        let next = clamp_flash_size(bytes as usize).min(ESP_MAX_FLASH);
        match self {
            ActiveSoc::EspC3 { soc, flash_ptr, flash_len, flash_cap, flash_idx, .. } => {
                if next != *flash_len {
                    unsafe {
                        if next > *flash_cap {
                            let mut new_buf = OwnedBuf::new_filled(next, 0xFF);
                            let new_ptr = new_buf.as_mut_ptr();
                            core::ptr::copy_nonoverlapping(*flash_ptr, new_ptr, *flash_len);
                            // Point SoC to new flash BEFORE dropping old mapping!
                            soc.set_flash(core::slice::from_raw_parts_mut(new_ptr, next));
                            owned_u8[*flash_idx] = new_buf;
                            *flash_ptr = new_ptr;
                            *flash_cap = next;
                            *flash_len = next;
                        } else {
                            if next > *flash_len {
                                core::slice::from_raw_parts_mut(flash_ptr.add(*flash_len), next - *flash_len).fill(0xFF);
                            }
                            *flash_len = next;
                            soc.set_flash(core::slice::from_raw_parts_mut(*flash_ptr, next));
                        }
                    }
                }
                *flash_len as u32
            }
            ActiveSoc::EspXtensa { soc, flash_ptr, flash_len, flash_cap, flash_idx, .. } => {
                if next != *flash_len {
                    unsafe {
                        if next > *flash_cap {
                            let mut new_buf = OwnedBuf::new_filled(next, 0xFF);
                            let new_ptr = new_buf.as_mut_ptr();
                            core::ptr::copy_nonoverlapping(*flash_ptr, new_ptr, *flash_len);
                            soc.set_flash(core::slice::from_raw_parts_mut(new_ptr, next));
                            owned_u8[*flash_idx] = new_buf;
                            *flash_ptr = new_ptr;
                            *flash_cap = next;
                            *flash_len = next;
                        } else {
                            if next > *flash_len {
                                core::slice::from_raw_parts_mut(flash_ptr.add(*flash_len), next - *flash_len).fill(0xFF);
                            }
                            *flash_len = next;
                            soc.set_flash(core::slice::from_raw_parts_mut(*flash_ptr, next));
                        }
                    }
                }
                *flash_len as u32
            }
            ActiveSoc::EspNext { soc, flash_ptr, flash_len, flash_cap, flash_idx, .. } => {
                if next != *flash_len {
                    unsafe {
                        if next > *flash_cap {
                            let mut new_buf = OwnedBuf::new_filled(next, 0xFF);
                            let new_ptr = new_buf.as_mut_ptr();
                            core::ptr::copy_nonoverlapping(*flash_ptr, new_ptr, *flash_len);
                            soc.set_flash(core::slice::from_raw_parts_mut(new_ptr, next));
                            owned_u8[*flash_idx] = new_buf;
                            *flash_ptr = new_ptr;
                            *flash_cap = next;
                            *flash_len = next;
                        } else {
                            if next > *flash_len {
                                core::slice::from_raw_parts_mut(flash_ptr.add(*flash_len), next - *flash_len).fill(0xFF);
                            }
                            *flash_len = next;
                            soc.set_flash(core::slice::from_raw_parts_mut(*flash_ptr, next));
                        }
                    }
                }
                *flash_len as u32
            }
            _ => self.regions().first().map_or(0, |r| r.len as u32),
        }
    }

    fn reclaim_zeroed_psram(&self) {
        #[cfg(unix)]
        if let ActiveSoc::EspXtensa { psram_ptr, psram_len, .. } = *self {
            if !psram_ptr.is_null() && psram_len > 0 {
                unsafe {
                    os_mem::reclaim_zeroed(psram_ptr, psram_len);
                }
            }
        }
    }
}

struct Session {
    soc: core::mem::ManuallyDrop<ActiveSoc>,
    owned_u8: Vec<OwnedBuf>,
    owned_u32: Vec<Box<[u32]>>,
}

impl Drop for Session {
    fn drop(&mut self) {
        unsafe {
            // Strictly drop the SoC before releasing its &'static backing slices!
            core::mem::ManuallyDrop::drop(&mut self.soc);
        }
        self.owned_u8.clear();
        self.owned_u32.clear();
    }
}

struct NetPacket {
    op: u32,
    port: u32,
    data: Vec<u8>,
}

struct BtPacket {
    op: u32,
    data: Vec<u8>,
}

static mut ACTIVE_SESSION: Option<Session> = None;
static mut EVENT_QUEUE: Vec<NativeEvent> = Vec::new();
static mut I2C_ACK_MASK: [u64; 2] = [0, 0];
static mut I2C_SELECTED: bool = false;
static mut NET_TX_QUEUE: VecDeque<NetPacket> = VecDeque::new();
static mut NET_RX_QUEUE: VecDeque<NetPacket> = VecDeque::new();
static mut NET_WIFI_SSID: [u8; 32] = *b"lioslab-wpa\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0";
static mut NET_WIFI_SSID_LEN: usize = 11;
static mut BT_TX_QUEUE: VecDeque<BtPacket> = VecDeque::new();
static mut BT_RX_QUEUE: VecDeque<Vec<u8>> = VecDeque::new();
static mut OV2640: Ov2640Sccb = Ov2640Sccb::new();
static mut CAM_FRAME_BUF: [u8; 65536] = [0u8; 65536];
static mut SD_CARD: Option<SpiSdCard> = None;
static AUDIO_ENGINE: OnceLock<AudioEngine> = OnceLock::new();

fn audio_engine() -> &'static AudioEngine {
    AUDIO_ENGINE.get_or_init(AudioEngine::new)
}

fn sd_card_mut() -> &'static mut SpiSdCard {
    unsafe { (*addr_of_mut!(SD_CARD)).get_or_insert_with(SpiSdCard::new) }
}

fn sd_cs_selected(cs_pad: i32) -> bool {
    if cs_pad < 0 {
        return true;
    }
    if let Some(s) = session_mut() {
        let pads = s.as_machine().pads();
        let idx = cs_pad as usize;
        if idx < pads.count {
            return pads.pins[idx].level == 0;
        }
    }
    true
}

fn i2c_has_addr(addr7: u8) -> bool {
    let a = (addr7 & 0x7F) as usize;
    unsafe {
        let m = &*addr_of_mut!(I2C_ACK_MASK);
        (m[a >> 6] & (1u64 << (a & 63))) != 0
    }
}

fn push_event(ev: NativeEvent) {
    unsafe {
        let q = &mut *addr_of_mut!(EVENT_QUEUE);
        if q.len() < 32768 {
            q.push(ev);
        }
    }
}

const NATIVE_HOST: Host = Host {
    pin: |pin, state, cycle| {
        push_event(NativeEvent { cycle, kind: EV_PIN, port_or_pin: pin, value: state, _pad: 0 });
    },
    wake: |_| {},
    i2c: |bus, op, data, cycle| {
        push_event(NativeEvent {
            cycle,
            kind: EV_I2C,
            port_or_pin: (bus << 16) | (op & 0xFFFF),
            value: data,
            _pad: 0,
        });
        unsafe {
            let cam = &mut *addr_of_mut!(OV2640);
            match op {
                I2C_START => {
                    let addr7 = ((data >> 1) & 0x7F) as u8;
                    if cam.on_start(addr7) {
                        *addr_of_mut!(I2C_SELECTED) = false;
                        return 1;
                    }
                    let hit = i2c_has_addr(addr7);
                    *addr_of_mut!(I2C_SELECTED) = hit;
                    if hit { 1 } else { 0 }
                }
                I2C_STOP => {
                    cam.on_stop();
                    *addr_of_mut!(I2C_SELECTED) = false;
                    0
                }
                I2C_WRITE => {
                    if cam.is_selected() {
                        return cam.on_write((data & 0xFF) as u8);
                    }
                    if *addr_of_mut!(I2C_SELECTED) { 1 } else { 0 }
                }
                I2C_READ => {
                    if cam.is_selected() {
                        return cam.on_read();
                    }
                    if *addr_of_mut!(I2C_SELECTED) { 0x00 } else { 0xFF }
                }
                _ => 0,
            }
        }
    },
    spi: |bus, mosi, bits, cycle| {
        let sd = sd_card_mut();
        if sd.enabled && sd_cs_selected(sd.cs_pad) {
            if bits <= 8 {
                return sd.transfer_byte((mosi & 0xFF) as u8) as u32;
            } else if bits == 16 {
                let hi = sd.transfer_byte(((mosi >> 8) & 0xFF) as u8) as u32;
                let lo = sd.transfer_byte((mosi & 0xFF) as u8) as u32;
                return (hi << 8) | lo;
            }
        }
        push_event(NativeEvent {
            cycle,
            kind: EV_SPI,
            port_or_pin: (bus << 16) | (bits & 0xFFFF),
            value: mosi,
            _pad: 0,
        });
        if bits >= 32 { u32::MAX } else { (1 << bits) - 1 }
    },
    uart: |uart, byte, cycle| {
        push_event(NativeEvent { cycle, kind: EV_UART, port_or_pin: uart, value: byte, _pad: 0 });
    },
    block: |_, _, _, _| 0,
    net: |op, port, buf, len| unsafe {
        match op {
            NET_SEND | NET_LINK => {
                if !buf.is_null() && len > 0 && len <= 2048 {
                    let q = &mut *addr_of_mut!(NET_TX_QUEUE);
                    if q.len() < 128 {
                        let slice = core::slice::from_raw_parts(buf, len as usize);
                        q.push_back(NetPacket { op, port, data: slice.to_vec() });
                    }
                }
                0
            }
            NET_RECV => {
                if buf.is_null() || len == 0 {
                    return 0;
                }
                let q = &mut *addr_of_mut!(NET_RX_QUEUE);
                if let Some(pos) = q.iter().position(|p| p.port == port) {
                    if let Some(pkt) = q.remove(pos) {
                        let n = pkt.data.len().min(len as usize);
                        core::ptr::copy_nonoverlapping(pkt.data.as_ptr(), buf, n);
                        return n as u32;
                    }
                }
                0
            }
            NET_NAME => {
                if buf.is_null() || len == 0 {
                    return 0;
                }
                let n = (*addr_of_mut!(NET_WIFI_SSID_LEN)).min(len as usize).min(32);
                if n > 0 {
                    let ssid = &*addr_of_mut!(NET_WIFI_SSID);
                    core::ptr::copy_nonoverlapping(ssid.as_ptr(), buf, n);
                }
                n as u32
            }
            _ => 0,
        }
    },
    bt: |op, buf, len| unsafe {
        match op {
            BT_SEND => {
                if !buf.is_null() && len > 0 && len <= 2048 {
                    let q = &mut *addr_of_mut!(BT_TX_QUEUE);
                    if q.len() < 128 {
                        let slice = core::slice::from_raw_parts(buf, len as usize);
                        q.push_back(BtPacket { op: BT_SEND, data: slice.to_vec() });
                    }
                }
                0
            }
            BT_RESET => {
                (*addr_of_mut!(BT_RX_QUEUE)).clear();
                let q = &mut *addr_of_mut!(BT_TX_QUEUE);
                if q.len() < 128 {
                    q.push_back(BtPacket { op: BT_RESET, data: Vec::new() });
                }
                0
            }
            BT_RECV => {
                if buf.is_null() || len == 0 {
                    return 0;
                }
                let q = &mut *addr_of_mut!(BT_RX_QUEUE);
                if let Some(pkt) = q.pop_front() {
                    let n = pkt.len().min(len as usize);
                    core::ptr::copy_nonoverlapping(pkt.as_ptr(), buf, n);
                    return n as u32;
                }
                0
            }
            _ => 0,
        }
    },
    audio: |op, _bus, buf, len| unsafe {
        if buf.is_null() || len == 0 {
            return 0;
        }
        let eng = audio_engine();
        match op {
            AUDIO_CFG => {
                let slice = core::slice::from_raw_parts(buf, len as usize);
                eng.on_cfg(slice);
                0
            }
            AUDIO_TX => {
                let slice = core::slice::from_raw_parts(buf, len as usize);
                eng.on_tx(slice);
                len
            }
            AUDIO_RX => {
                let slice = core::slice::from_raw_parts_mut(buf, len as usize);
                eng.on_rx(slice) as u32
            }
            _ => 0,
        }
    },
};

fn alloc_u8_zeroed(owned: &mut Vec<OwnedBuf>, len: usize) -> (usize, *mut u8, &'static mut [u8]) {
    let mut b = OwnedBuf::new_zeroed(len);
    let ptr = b.as_mut_ptr();
    let idx = owned.len();
    owned.push(b);
    let slice = unsafe { core::slice::from_raw_parts_mut(ptr, len) };
    (idx, ptr, slice)
}

fn alloc_u8_filled(owned: &mut Vec<OwnedBuf>, len: usize, fill: u8) -> (usize, *mut u8, &'static mut [u8]) {
    let mut b = OwnedBuf::new_filled(len, fill);
    let ptr = b.as_mut_ptr();
    let idx = owned.len();
    owned.push(b);
    let slice = unsafe { core::slice::from_raw_parts_mut(ptr, len) };
    (idx, ptr, slice)
}

fn alloc_u32(owned: &mut Vec<Box<[u32]>>, len: usize) -> (*mut u32, &'static mut [u32]) {
    let mut b = vec![0u32; len].into_boxed_slice();
    let ptr = b.as_mut_ptr();
    owned.push(b);
    let slice = unsafe { core::slice::from_raw_parts_mut(ptr, len) };
    (ptr, slice)
}

fn session_mut() -> Option<&'static mut ActiveSoc> {
    unsafe { (*addr_of_mut!(ACTIVE_SESSION)).as_mut().map(|s| &mut *s.soc) }
}

fn session_ref() -> Option<&'static ActiveSoc> {
    unsafe { (*addr_of_mut!(ACTIVE_SESSION)).as_ref().map(|s| &*s.soc) }
}

#[no_mangle]
pub extern "C" fn liosim_abi_version() -> u32 {
    ABI_VERSION
}

#[no_mangle]
pub extern "C" fn liosim_init(family: u32, variant: u32) -> i32 {
    liosim_close();
    let mut owned_u8 = Vec::new();
    let mut owned_u32 = Vec::new();

    let mut soc = match family {
        FAMILY_AVR => {
            let (_, flash_ptr, flash) = alloc_u8_filled(&mut owned_u8, AVR_MAX_FLASH, 0xFF);
            let (_, sram_ptr, sram) = alloc_u8_zeroed(&mut owned_u8, AVR_MAX_SRAM);
            let (_, eeprom_ptr, eeprom) = alloc_u8_filled(&mut owned_u8, AVR_MAX_EEPROM, 0xFF);
            ActiveSoc::Avr {
                soc: Box::new(Avr::new(variant, flash, sram, eeprom)),
                variant,
                flash_ptr,
                sram_ptr,
                eeprom_ptr,
            }
        }
        FAMILY_ESP => {
            // Allocate only the chip's default flash size (typically 4 MB instead of 16 MB ESP_MAX_FLASH);
            // set_flash_size grows lazily if a larger image (8/16 MB) is loaded.
            let (_, rom_ptr, rom) = alloc_u8_zeroed(&mut owned_u8, ESP_ROM_SIZE);
            let (_, rtc_ptr, rtc) = alloc_u8_zeroed(&mut owned_u8, 16384);
            match variant {
                3 | 4 | 5 => {
                    let chip = match variant {
                        3 => NextChip::C6,
                        4 => NextChip::H2,
                        _ => NextChip::P4,
                    };
                    let flash_len = chip.default_flash_size();
                    let (flash_idx, flash_ptr, flash) = alloc_u8_filled(&mut owned_u8, flash_len, 0xFF);
                    let ram_cap = chip.ram_size();
                    let (_, ram_ptr, ram) = alloc_u8_zeroed(&mut owned_u8, ram_cap);
                    ActiveSoc::EspNext {
                        soc: Box::new(EspRvNext::new(chip, flash, rom, ram, rtc)),
                        variant,
                        flash_ptr,
                        flash_len,
                        flash_cap: flash_len,
                        flash_idx,
                        ram_ptr,
                        ram_cap,
                        rom_ptr,
                        rtc_ptr,
                    }
                }
                _ => {
                    let chip = match variant {
                        0 => EspChip::Esp32,
                        1 => EspChip::C3,
                        _ => EspChip::S3,
                    };
                    let flash_len = chip.default_flash_size().max(ESP_DEFAULT_FLASH);
                    let (flash_idx, flash_ptr, flash) = alloc_u8_filled(&mut owned_u8, flash_len, 0xFF);
                    let ram_cap = chip.ram_size();
                    let (_, ram_ptr, ram) = alloc_u8_zeroed(&mut owned_u8, ram_cap);
                    let (regs_ptr, regs) = alloc_u32(&mut owned_u32, ESP_REG_WORDS);
                    if chip == EspChip::C3 {
                        let mem = EspMem { flash, rom, ram, rtc, psram: &mut [] };
                        ActiveSoc::EspC3 {
                            soc: Box::new(Esp32C3::new(mem, regs)),
                            variant,
                            flash_ptr,
                            flash_len,
                            flash_cap: flash_len,
                            flash_idx,
                            ram_ptr,
                            ram_cap,
                            rom_ptr,
                            rtc_ptr,
                            regs_ptr,
                        }
                    } else {
                        let (psram_ptr, psram_len, psram): (*mut u8, usize, &'static mut [u8]) = if chip == EspChip::S3 {
                            let (_, p, s) = alloc_u8_zeroed(&mut owned_u8, ESP_PSRAM_SIZE);
                            (p, ESP_PSRAM_SIZE, s)
                        } else {
                            (core::ptr::null_mut(), 0, &mut [])
                        };
                        let mem = EspMem { flash, rom, ram, rtc, psram };
                        ActiveSoc::EspXtensa {
                            soc: Box::new(EspXtensa::new(chip, mem, regs)),
                            variant,
                            flash_ptr,
                            flash_len,
                            flash_cap: flash_len,
                            flash_idx,
                            ram_ptr,
                            ram_cap,
                            rom_ptr,
                            rtc_ptr,
                            psram_ptr,
                            psram_len,
                            regs_ptr,
                        }
                    }
                }
            }
        }
        FAMILY_RP2040 => {
            let (flen, slen) = if variant == 1 {
                (RP_FLASH_SIZE_2350, RP_SRAM_SIZE_2350)
            } else {
                (RP_FLASH_SIZE, RP_SRAM_SIZE)
            };
            let (_, flash_ptr, flash) = alloc_u8_filled(&mut owned_u8, flen, 0xFF);
            let (_, sram_ptr, sram) = alloc_u8_zeroed(&mut owned_u8, slen);
            let (_, rom_ptr, rom) = alloc_u8_zeroed(&mut owned_u8, RP_ROM_SIZE);
            ActiveSoc::Rp2040 {
                soc: Box::new(Rp2040::new_variant(variant, flash, sram, rom)),
                variant,
                flash_ptr,
                flash_len: flen,
                sram_ptr,
                sram_len: slen,
                rom_ptr,
            }
        }
        FAMILY_STM32 => {
            let (flen, slen) = if variant == 1 {
                (STM_FLASH_SIZE_F4, STM_SRAM_SIZE_F4)
            } else {
                (STM_FLASH_SIZE, STM_SRAM_SIZE)
            };
            let (_, flash_ptr, flash) = alloc_u8_filled(&mut owned_u8, flen, 0xFF);
            let (_, sram_ptr, sram) = alloc_u8_zeroed(&mut owned_u8, slen);
            ActiveSoc::Stm32 {
                soc: Box::new(Stm32::new_variant(variant, flash, sram)),
                variant,
                flash_ptr,
                flash_len: flen,
                sram_ptr,
                sram_len: slen,
            }
        }
        FAMILY_NRF52 => {
            let (_, flash_ptr, flash) = alloc_u8_filled(&mut owned_u8, NRF_FLASH_SIZE, 0xFF);
            let (_, sram_ptr, sram) = alloc_u8_zeroed(&mut owned_u8, NRF_SRAM_SIZE);
            ActiveSoc::Nrf52 {
                soc: Box::new(Nrf52::new(flash, sram)),
                flash_ptr,
                sram_ptr,
            }
        }
        _ => return -1,
    };

    soc.as_machine().pads().host = NATIVE_HOST;
    soc.reclaim_zeroed_psram();
    unsafe {
        *addr_of_mut!(ACTIVE_SESSION) = Some(Session {
            soc: core::mem::ManuallyDrop::new(soc),
            owned_u8,
            owned_u32,
        });
    }
    0
}

#[no_mangle]
pub extern "C" fn liosim_close() {
    if let Some(a) = AUDIO_ENGINE.get() {
        a.stop_streams();
    }
    unsafe {
        *addr_of_mut!(ACTIVE_SESSION) = None;
        *addr_of_mut!(I2C_SELECTED) = false;
        (*addr_of_mut!(OV2640)).reset();
        if let Some(sd) = (*addr_of_mut!(SD_CARD)).as_mut() {
            sd.reset_protocol();
        }
        let q = &mut *addr_of_mut!(EVENT_QUEUE);
        q.clear();
        q.shrink_to_fit();
        let ntx = &mut *addr_of_mut!(NET_TX_QUEUE);
        ntx.clear();
        ntx.shrink_to_fit();
        let nrx = &mut *addr_of_mut!(NET_RX_QUEUE);
        nrx.clear();
        nrx.shrink_to_fit();
        let btx = &mut *addr_of_mut!(BT_TX_QUEUE);
        btx.clear();
        btx.shrink_to_fit();
        let brx = &mut *addr_of_mut!(BT_RX_QUEUE);
        brx.clear();
        brx.shrink_to_fit();
    }
}

#[no_mangle]
pub extern "C" fn liosim_reset() {
    if let Some(a) = AUDIO_ENGINE.get() {
        a.stop_streams();
    }
    unsafe {
        *addr_of_mut!(I2C_SELECTED) = false;
        (*addr_of_mut!(OV2640)).reset();
        if let Some(sd) = (*addr_of_mut!(SD_CARD)).as_mut() {
            sd.reset_protocol();
        }
        (*addr_of_mut!(NET_TX_QUEUE)).clear();
        (*addr_of_mut!(NET_RX_QUEUE)).clear();
        (*addr_of_mut!(BT_TX_QUEUE)).clear();
        (*addr_of_mut!(BT_RX_QUEUE)).clear();
    }
    if let Some(s) = session_mut() {
        s.as_machine().reset();
        // EspXtensa::reset() fills 8 MB PSRAM with 0; atomically reclaim those zeroed pages back to the OS
        // so unused PSRAM consumes 0 KB physical RAM while staying 100% functional if firmware uses it.
        s.reclaim_zeroed_psram();
    }
}

#[no_mangle]
pub extern "C" fn liosim_run(cycles: f64) -> u32 {
    if let Some(s) = session_mut() {
        let m = s.as_machine();
        m.pads().attn = true;
        return m.run(if cycles > 0.0 { cycles as u64 } else { 0 }) as u32;
    }
    0
}

#[no_mangle]
pub extern "C" fn liosim_step() -> u32 {
    if let Some(s) = session_mut() {
        let m = s.as_machine();
        m.pads().attn = true;
        return m.step() as u32;
    }
    0
}

#[no_mangle]
pub extern "C" fn liosim_cycles() -> f64 {
    session_ref().map_or(0.0, |s| s.as_machine_ref().cycles() as f64)
}

#[no_mangle]
pub extern "C" fn liosim_time_us() -> f64 {
    session_ref().map_or(0.0, |s| s.as_machine_ref().time_us())
}

#[no_mangle]
pub extern "C" fn liosim_clock_hz() -> u32 {
    session_ref().map_or(0, |s| s.as_machine_ref().clock_hz())
}

#[no_mangle]
pub extern "C" fn liosim_vcc_mv() -> u32 {
    session_mut().map_or(0, |s| s.as_machine().pads().vcc_mv as u32)
}

#[no_mangle]
pub extern "C" fn liosim_pin_count() -> u32 {
    session_mut().map_or(0, |s| s.as_machine().pads().count as u32)
}

#[no_mangle]
pub unsafe extern "C" fn liosim_read_pins(dst: *mut u8, max_bytes: u32) -> u32 {
    let Some(s) = session_mut() else {
        return 0;
    };
    let pads = s.as_machine().pads();
    let n = pads.count;
    let need = n * core::mem::size_of::<PinState>();
    if dst.is_null() || (max_bytes as usize) < need {
        return 0;
    }
    core::ptr::copy_nonoverlapping(pads.pins.as_ptr() as *const u8, dst, need);
    n as u32
}

#[no_mangle]
pub extern "C" fn liosim_region_count() -> u32 {
    session_ref().map_or(0, |s| s.regions().len() as u32)
}

#[no_mangle]
pub extern "C" fn liosim_region_len(id: u32) -> u32 {
    session_ref().and_then(|s| s.regions().get(id as usize).map(|r| r.len as u32)).unwrap_or(0)
}

#[no_mangle]
pub extern "C" fn liosim_region_base(id: u32) -> u32 {
    session_ref().and_then(|s| s.regions().get(id as usize).map(|r| r.base)).unwrap_or(0)
}

#[no_mangle]
pub unsafe extern "C" fn liosim_write_region(id: u32, offset: u32, src: *const u8, len: u32) -> i32 {
    let Some(s) = session_ref() else {
        return -1;
    };
    let regs = s.regions();
    let Some(r) = regs.get(id as usize) else {
        return -2;
    };
    let off = offset as usize;
    if off >= r.len || src.is_null() {
        return -3;
    }
    let n = (len as usize).min(r.len - off);
    core::ptr::copy_nonoverlapping(src, r.ptr.add(off), n);
    n as i32
}

#[no_mangle]
pub extern "C" fn liosim_set_flash_size(bytes: u32) -> u32 {
    unsafe {
        if let Some(sess) = (*addr_of_mut!(ACTIVE_SESSION)).as_mut() {
            return sess.soc.set_flash_size(&mut sess.owned_u8, bytes);
        }
    }
    0
}

#[no_mangle]
pub extern "C" fn liosim_uart_rx(uart: u32, byte: u32) {
    if let Some(s) = session_mut() {
        s.as_machine().pads().rx_push(uart as u8, byte as u8);
    }
}

#[no_mangle]
pub extern "C" fn liosim_pin_ext(pin: u32, level: u32, millivolts: u32) {
    if let Some(s) = session_mut() {
        let m = s.as_machine();
        let now = m.cycles();
        let p = m.pads();
        p.now = p.now.max(now);
        p.set_ext(pin as usize, level as u8, millivolts as u16);
    }
}

#[no_mangle]
pub extern "C" fn liosim_bp_add(addr: u32) -> u32 {
    session_mut().map_or(0, |s| s.as_machine().breakpoints().add(addr) as u32)
}

#[no_mangle]
pub extern "C" fn liosim_bp_clear() {
    if let Some(s) = session_mut() {
        s.as_machine().breakpoints().clear();
    }
}

#[no_mangle]
pub extern "C" fn liosim_reg(id: u32) -> u32 {
    session_ref().map_or(0, |s| s.as_machine_ref().reg(id) as u32)
}

#[no_mangle]
pub extern "C" fn liosim_peek(addr: u32) -> u32 {
    session_mut().map_or(0, |s| s.as_machine().peek32(addr))
}

#[no_mangle]
pub unsafe extern "C" fn liosim_drain_events(dst: *mut NativeEvent, max_events: u32) -> u32 {
    let q = &mut *addr_of_mut!(EVENT_QUEUE);
    if q.is_empty() || dst.is_null() || max_events == 0 {
        return 0;
    }
    let n = q.len().min(max_events as usize);
    core::ptr::copy_nonoverlapping(q.as_ptr(), dst, n);
    q.drain(..n);
    n as u32
}

#[no_mangle]
pub extern "C" fn liosim_i2c_set_addr(addr7: u32, enabled: u32) {
    let a = (addr7 & 0x7F) as usize;
    unsafe {
        let m = &mut *addr_of_mut!(I2C_ACK_MASK);
        if enabled != 0 {
            m[a >> 6] |= 1u64 << (a & 63);
        } else {
            m[a >> 6] &= !(1u64 << (a & 63));
        }
    }
}

#[no_mangle]
pub unsafe extern "C" fn liosim_net_set_ssid(src: *const u8, len: u32) {
    let ssid = &mut *addr_of_mut!(NET_WIFI_SSID);
    ssid.fill(0);
    if src.is_null() || len == 0 {
        *addr_of_mut!(NET_WIFI_SSID_LEN) = 0;
        return;
    }
    let n = (len as usize).min(32);
    core::ptr::copy_nonoverlapping(src, ssid.as_mut_ptr(), n);
    *addr_of_mut!(NET_WIFI_SSID_LEN) = n;
}

#[no_mangle]
pub unsafe extern "C" fn liosim_net_send(port: u32, src: *const u8, len: u32) -> i32 {
    if src.is_null() || len == 0 || len > 2048 {
        return -1;
    }
    let q = &mut *addr_of_mut!(NET_RX_QUEUE);
    if q.len() >= 128 {
        q.pop_front();
    }
    let slice = core::slice::from_raw_parts(src, len as usize);
    q.push_back(NetPacket { op: NET_RECV, port, data: slice.to_vec() });
    len as i32
}

#[no_mangle]
pub unsafe extern "C" fn liosim_net_recv(out_op: *mut u32, out_port: *mut u32, dst: *mut u8, max_len: u32) -> u32 {
    let q = &mut *addr_of_mut!(NET_TX_QUEUE);
    let Some(pkt) = q.pop_front() else {
        return 0;
    };
    if !out_op.is_null() {
        *out_op = pkt.op;
    }
    if !out_port.is_null() {
        *out_port = pkt.port;
    }
    if dst.is_null() || max_len == 0 {
        return 0;
    }
    let n = pkt.data.len().min(max_len as usize);
    core::ptr::copy_nonoverlapping(pkt.data.as_ptr(), dst, n);
    n as u32
}

#[no_mangle]
pub unsafe extern "C" fn liosim_bt_send(src: *const u8, len: u32) -> i32 {
    if src.is_null() || len == 0 || len > 2048 {
        return -1;
    }
    let q = &mut *addr_of_mut!(BT_RX_QUEUE);
    if q.len() >= 128 {
        q.pop_front();
    }
    let slice = core::slice::from_raw_parts(src, len as usize);
    q.push_back(slice.to_vec());
    len as i32
}

#[no_mangle]
pub unsafe extern "C" fn liosim_bt_recv(out_op: *mut u32, dst: *mut u8, max_len: u32) -> i32 {
    let q = &mut *addr_of_mut!(BT_TX_QUEUE);
    let Some(pkt) = q.pop_front() else {
        return -1;
    };
    if !out_op.is_null() {
        *out_op = pkt.op;
    }
    if pkt.data.is_empty() || dst.is_null() || max_len == 0 {
        return 0;
    }
    let n = pkt.data.len().min(max_len as usize);
    core::ptr::copy_nonoverlapping(pkt.data.as_ptr(), dst, n);
    n as i32
}

// ---------------------------------------------------------------- Audio FFI

#[no_mangle]
pub extern "C" fn liosim_audio_set_speaker(muted: u32, volume_pct: u32) {
    audio_engine().set_speaker(muted != 0, volume_pct);
}

#[no_mangle]
pub extern "C" fn liosim_audio_set_mic_mode(mode: u32, freq_hz: u32) {
    audio_engine().set_mic_mode(mode, freq_hz);
}

#[no_mangle]
pub unsafe extern "C" fn liosim_audio_load_wav(samples: *const i16, count: u32, sample_rate: u32) {
    if samples.is_null() || count == 0 {
        audio_engine().load_wav_i16(&[], 16000);
        return;
    }
    let slice = core::slice::from_raw_parts(samples, count as usize);
    audio_engine().load_wav_i16(slice, sample_rate);
}

#[no_mangle]
pub unsafe extern "C" fn liosim_audio_status(
    out_tx_rate: *mut u32,
    out_rx_rate: *mut u32,
    out_spk_vu: *mut u32,
    out_mic_vu: *mut u32,
) {
    use std::sync::atomic::Ordering;
    let a = audio_engine();
    if !out_tx_rate.is_null() {
        *out_tx_rate = a.tx_rate.load(Ordering::Relaxed);
    }
    if !out_rx_rate.is_null() {
        *out_rx_rate = a.rx_rate.load(Ordering::Relaxed);
    }
    if !out_spk_vu.is_null() {
        *out_spk_vu = a.speaker_vu.load(Ordering::Relaxed);
    }
    if !out_mic_vu.is_null() {
        *out_mic_vu = a.mic_vu.load(Ordering::Relaxed);
    }
}

#[no_mangle]
pub extern "C" fn liosim_audio_beep(freq_hz: f32, duration_ms: f32) {
    audio_engine().push_buzzer_slice(freq_hz, duration_ms);
}

// ---------------------------------------------------------------- Camera FFI

#[no_mangle]
pub extern "C" fn liosim_cam_set_enabled(enabled: u32) {
    unsafe {
        (*addr_of_mut!(OV2640)).enabled = enabled != 0;
    }
}

#[no_mangle]
pub unsafe extern "C" fn liosim_cam_set_frame(src: *const u8, len: u32, fmt: u32) -> i32 {
    let buf = &mut *addr_of_mut!(CAM_FRAME_BUF);
    let n = if src.is_null() || len == 0 {
        0usize
    } else {
        let clamped = (len as usize).min(buf.len());
        core::ptr::copy_nonoverlapping(src, buf.as_mut_ptr(), clamped);
        clamped
    };
    if let Some(ActiveSoc::EspXtensa { soc, .. }) = session_mut() {
        let static_slice: &'static [u8] = &*addr_of_mut!(CAM_FRAME_BUF);
        soc.set_cam_frame(static_slice, n, fmt);
        return n as i32;
    }
    n as i32
}

// ---------------------------------------------------------------- SD Card FFI

#[no_mangle]
pub extern "C" fn liosim_sd_set_config(enabled: u32, cs_pad: i32) {
    let sd = sd_card_mut();
    sd.enabled = enabled != 0;
    sd.cs_pad = cs_pad;
}

#[no_mangle]
pub extern "C" fn liosim_sd_clear() {
    sd_card_mut().clear_sectors();
}

#[no_mangle]
pub unsafe extern "C" fn liosim_sd_put_sector(lba: u32, src: *const u8) -> i32 {
    if src.is_null() {
        return -1;
    }
    let slice = core::slice::from_raw_parts(src, 512);
    sd_card_mut().put_sector(lba, slice);
    0
}

#[no_mangle]
pub unsafe extern "C" fn liosim_sd_get_sector(lba: u32, dst: *mut u8) -> i32 {
    if dst.is_null() {
        return -1;
    }
    let s = sd_card_mut().get_sector(lba);
    core::ptr::copy_nonoverlapping(s.as_ptr(), dst, 512);
    512
}

#[no_mangle]
pub unsafe extern "C" fn liosim_sd_pop_dirty(out_lba: *mut u32, dst: *mut u8) -> i32 {
    let Some((lba, s)) = sd_card_mut().pop_dirty() else {
        return 0;
    };
    if !out_lba.is_null() {
        *out_lba = lba;
    }
    if !dst.is_null() {
        core::ptr::copy_nonoverlapping(s.as_ptr(), dst, 512);
    }
    1
}
