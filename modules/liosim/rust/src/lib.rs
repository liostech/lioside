//! Native LLVM -O3 Rust cdylib wrapping Lioslab's 5 embedded MCU SoC families
//! (AVR, ESP32/C3/S3/C6/H2/P4, RP2040/RP2350, STM32F1/F4, nRF52) for MyGo FFI (CGO_ENABLED=0).
//!
//! Eliminates WASM compilation, linear-memory bounds checks, and JIT overhead completely.
#![allow(clippy::missing_safety_doc, dead_code)]

use core::ptr::addr_of_mut;
use lio_core::{Host, Machine, PinState, ABI_VERSION};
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

const ESP_ROM_SIZE: usize = 0x70000;
const ESP_PSRAM_SIZE: usize = 8 << 20;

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
        ram_ptr: *mut u8,
        ram_cap: usize,
        rom_ptr: *mut u8,
        rtc_ptr: *mut u8,
        psram_ptr: *mut u8,
        regs_ptr: *mut u32,
    },
    EspNext {
        soc: Box<EspRvNext>,
        variant: u32,
        flash_ptr: *mut u8,
        flash_len: usize,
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

    fn set_flash_size(&mut self, bytes: u32) -> u32 {
        let next = clamp_flash_size(bytes as usize);
        match self {
            ActiveSoc::EspC3 { soc, flash_ptr, flash_len, .. } => {
                if next != *flash_len {
                    unsafe {
                        if next > *flash_len {
                            core::slice::from_raw_parts_mut(flash_ptr.add(*flash_len), next - *flash_len).fill(0xFF);
                        }
                        *flash_len = next;
                        soc.set_flash(core::slice::from_raw_parts_mut(*flash_ptr, next));
                    }
                }
                *flash_len as u32
            }
            ActiveSoc::EspXtensa { soc, flash_ptr, flash_len, .. } => {
                if next != *flash_len {
                    unsafe {
                        if next > *flash_len {
                            core::slice::from_raw_parts_mut(flash_ptr.add(*flash_len), next - *flash_len).fill(0xFF);
                        }
                        *flash_len = next;
                        soc.set_flash(core::slice::from_raw_parts_mut(*flash_ptr, next));
                    }
                }
                *flash_len as u32
            }
            ActiveSoc::EspNext { soc, flash_ptr, flash_len, .. } => {
                if next != *flash_len {
                    unsafe {
                        if next > *flash_len {
                            core::slice::from_raw_parts_mut(flash_ptr.add(*flash_len), next - *flash_len).fill(0xFF);
                        }
                        *flash_len = next;
                        soc.set_flash(core::slice::from_raw_parts_mut(*flash_ptr, next));
                    }
                }
                *flash_len as u32
            }
            _ => self.regions().first().map_or(0, |r| r.len as u32),
        }
    }
}

impl Drop for ActiveSoc {
    fn drop(&mut self) {
        // Free leaked backing buffers AFTER the SoC struct itself is dropped.
        // Because Drop runs before field drops, we drop the SoC first by replacing it or freeing raw Vec allocations cleanly.
        // Note: ActiveSoc fields hold raw pointers to Box<[T]>; we free them right after dropping the SoC via std::ptr::drop_in_place?
        // Safer pattern: wrap SoC in ManuallyDrop so we drop SoC strictly before freeing backing memory!
    }
}

struct Session {
    soc: core::mem::ManuallyDrop<ActiveSoc>,
    owned_u8: Vec<Box<[u8]>>,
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

static mut ACTIVE_SESSION: Option<Session> = None;
static mut EVENT_QUEUE: Vec<NativeEvent> = Vec::new();

fn push_event(ev: NativeEvent) {
    unsafe {
        let q = &mut *addr_of_mut!(EVENT_QUEUE);
        if q.len() < 16384 {
            q.push(ev);
        }
    }
}

const NATIVE_HOST: Host = Host {
    pin: |pin, state, cycle| {
        push_event(NativeEvent { cycle, kind: EV_PIN, port_or_pin: pin, value: state, _pad: 0 });
    },
    wake: |_| {},
    i2c: |_, op, _, _| if op == lio_core::I2C_READ { 0xFF } else { 0 },
    spi: |_, _, bits, _| if bits >= 32 { u32::MAX } else { (1 << bits) - 1 },
    uart: |uart, byte, cycle| {
        push_event(NativeEvent { cycle, kind: EV_UART, port_or_pin: uart, value: byte, _pad: 0 });
    },
    block: |_, _, _, _| 0,
    net: |_, _, _, _| 0,
    bt: |_, _, _| 0,
    audio: |_, _, _, _| 0,
};

fn alloc_u8(owned: &mut Vec<Box<[u8]>>, len: usize, fill: u8) -> (*mut u8, &'static mut [u8]) {
    let mut b = vec![fill; len].into_boxed_slice();
    let ptr = b.as_mut_ptr();
    owned.push(b);
    let slice = unsafe { core::slice::from_raw_parts_mut(ptr, len) };
    (ptr, slice)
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
            let (flash_ptr, flash) = alloc_u8(&mut owned_u8, AVR_MAX_FLASH, 0xFF);
            let (sram_ptr, sram) = alloc_u8(&mut owned_u8, AVR_MAX_SRAM, 0);
            let (eeprom_ptr, eeprom) = alloc_u8(&mut owned_u8, AVR_MAX_EEPROM, 0xFF);
            ActiveSoc::Avr {
                soc: Box::new(Avr::new(variant, flash, sram, eeprom)),
                variant,
                flash_ptr,
                sram_ptr,
                eeprom_ptr,
            }
        }
        FAMILY_ESP => {
            let (flash_ptr, _) = alloc_u8(&mut owned_u8, ESP_MAX_FLASH, 0xFF);
            let (rom_ptr, rom) = alloc_u8(&mut owned_u8, ESP_ROM_SIZE, 0);
            let (rtc_ptr, rtc) = alloc_u8(&mut owned_u8, 16384, 0);
            match variant {
                3 | 4 | 5 => {
                    let chip = match variant {
                        3 => NextChip::C6,
                        4 => NextChip::H2,
                        _ => NextChip::P4,
                    };
                    let flash_len = chip.default_flash_size();
                    let ram_cap = chip.ram_size();
                    let (ram_ptr, ram) = alloc_u8(&mut owned_u8, ram_cap, 0);
                    let flash = unsafe { core::slice::from_raw_parts_mut(flash_ptr, flash_len) };
                    ActiveSoc::EspNext {
                        soc: Box::new(EspRvNext::new(chip, flash, rom, ram, rtc)),
                        variant,
                        flash_ptr,
                        flash_len,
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
                    let ram_cap = chip.ram_size();
                    let (ram_ptr, ram) = alloc_u8(&mut owned_u8, ram_cap, 0);
                    let (regs_ptr, regs) = alloc_u32(&mut owned_u32, ESP_REG_WORDS);
                    let flash = unsafe { core::slice::from_raw_parts_mut(flash_ptr, flash_len) };
                    if chip == EspChip::C3 {
                        let mem = EspMem { flash, rom, ram, rtc, psram: &mut [] };
                        ActiveSoc::EspC3 {
                            soc: Box::new(Esp32C3::new(mem, regs)),
                            variant,
                            flash_ptr,
                            flash_len,
                            ram_ptr,
                            ram_cap,
                            rom_ptr,
                            rtc_ptr,
                            regs_ptr,
                        }
                    } else {
                        let (psram_ptr, psram): (*mut u8, &'static mut [u8]) = if chip == EspChip::S3 {
                            alloc_u8(&mut owned_u8, ESP_PSRAM_SIZE, 0)
                        } else {
                            (core::ptr::null_mut(), &mut [])
                        };
                        let mem = EspMem { flash, rom, ram, rtc, psram };
                        ActiveSoc::EspXtensa {
                            soc: Box::new(EspXtensa::new(chip, mem, regs)),
                            variant,
                            flash_ptr,
                            flash_len,
                            ram_ptr,
                            ram_cap,
                            rom_ptr,
                            rtc_ptr,
                            psram_ptr,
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
            let (flash_ptr, flash) = alloc_u8(&mut owned_u8, flen, 0xFF);
            let (sram_ptr, sram) = alloc_u8(&mut owned_u8, slen, 0);
            let (rom_ptr, rom) = alloc_u8(&mut owned_u8, RP_ROM_SIZE, 0);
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
            let (flash_ptr, flash) = alloc_u8(&mut owned_u8, flen, 0xFF);
            let (sram_ptr, sram) = alloc_u8(&mut owned_u8, slen, 0);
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
            let (flash_ptr, flash) = alloc_u8(&mut owned_u8, NRF_FLASH_SIZE, 0xFF);
            let (sram_ptr, sram) = alloc_u8(&mut owned_u8, NRF_SRAM_SIZE, 0);
            ActiveSoc::Nrf52 {
                soc: Box::new(Nrf52::new(flash, sram)),
                flash_ptr,
                sram_ptr,
            }
        }
        _ => return -1,
    };

    soc.as_machine().pads().host = NATIVE_HOST;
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
    unsafe {
        *addr_of_mut!(ACTIVE_SESSION) = None;
        (*addr_of_mut!(EVENT_QUEUE)).clear();
    }
}

#[no_mangle]
pub extern "C" fn liosim_reset() {
    if let Some(s) = session_mut() {
        s.as_machine().reset();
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
    session_mut().map_or(0, |s| s.set_flash_size(bytes))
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
