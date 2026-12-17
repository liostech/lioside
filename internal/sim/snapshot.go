package sim

import "bytes"

const (
	snapPageSize   = 16384 // 16 KB pages, matching liostech/lioslab snapshot.ts
	maxSnapCount   = 12
	maxSnapBudgetB = 16 << 20 // 16 MB hard cap across all retained snapshots
)

// Shared sentinel slices for uniform 0x00 and 0xFF (erased flash) pages — zero allocation per page.
var (
	zeroPage   = make([]byte, snapPageSize)
	erasedPage = func() []byte {
		b := make([]byte, snapPageSize)
		for i := range b {
			b[i] = 0xFF
		}
		return b
	}()
)

type pageKind uint8

const (
	pageZero   pageKind = 0
	pageErased pageKind = 1
	pageData   pageKind = 2
)

type pageRef struct {
	kind pageKind
	data []byte // only set when kind == pageData; shared across snapshots via copy-on-write
}

// MemorySnapshot is a sparse, copy-on-write 16 KB paged snapshot of WASM linear memory.
// Unchanged pages share backing slices with previous snapshots; all-0x00 and all-0xFF flash pages cost 0 bytes.
type MemorySnapshot struct {
	MemSize uint32
	Pages   []pageRef
	OwnedB  int64 // newly allocated bytes unique to this snapshot (approximate budget accounting)
}

// SnapshotStore maintains a bounded ring of sparse copy-on-write WASM memory snapshots.
type SnapshotStore struct {
	items []*MemorySnapshot
}

// Capture records a sparse CoW snapshot of raw linear memory without allocating for unchanged/zero/erased pages.
func (s *SnapshotStore) Capture(raw []byte) {
	if len(raw) == 0 {
		return
	}
	numPages := (len(raw) + snapPageSize - 1) / snapPageSize
	var prev *MemorySnapshot
	if len(s.items) > 0 {
		prev = s.items[len(s.items)-1]
	}

	snap := &MemorySnapshot{
		MemSize: uint32(len(raw)),
		Pages:   make([]pageRef, numPages),
	}

	for i := 0; i < numPages; i++ {
		off := i * snapPageSize
		end := off + snapPageSize
		if end > len(raw) {
			end = len(raw)
		}
		chunk := raw[off:end]

		// Fast path 1: all-zero page (RAM/BSS/unused regions) -> 0 bytes allocated
		if len(chunk) == snapPageSize && bytes.Equal(chunk, zeroPage) {
			snap.Pages[i] = pageRef{kind: pageZero}
			continue
		}
		// Fast path 2: all-0xFF erased flash page -> 0 bytes allocated
		if len(chunk) == snapPageSize && bytes.Equal(chunk, erasedPage) {
			snap.Pages[i] = pageRef{kind: pageErased}
			continue
		}
		// Fast path 3: identical to previous snapshot's page -> share slice (CoW), 0 bytes allocated
		if prev != nil && i < len(prev.Pages) && prev.Pages[i].kind == pageData && bytes.Equal(chunk, prev.Pages[i].data) {
			snap.Pages[i] = prev.Pages[i]
			continue
		}
		// Page changed: copy only this single 16 KB page
		cp := make([]byte, len(chunk))
		copy(cp, chunk)
		snap.Pages[i] = pageRef{kind: pageData, data: cp}
		snap.OwnedB += int64(len(cp))
	}

	s.items = append(s.items, snap)
	s.enforceLimits()
}

// Pop removes and returns the most recent snapshot, nil-ing the slot so GC reclaims memory immediately.
func (s *SnapshotStore) Pop() *MemorySnapshot {
	if len(s.items) == 0 {
		return nil
	}
	idx := len(s.items) - 1
	snap := s.items[idx]
	s.items[idx] = nil // prevent backing-array memory leak
	s.items = s.items[:idx]
	return snap
}

// Clear drops all snapshots and releases every reference for GC.
func (s *SnapshotStore) Clear() {
	for i := range s.items {
		s.items[i] = nil
	}
	s.items = nil
}

// Count returns how many snapshots are currently retained.
func (s *SnapshotStore) Count() int { return len(s.items) }

// TotalBytes returns the approximate unique memory held by all retained snapshots.
func (s *SnapshotStore) TotalBytes() int64 {
	var total int64
	for _, sn := range s.items {
		total += sn.OwnedB
	}
	return total
}

func (s *SnapshotStore) enforceLimits() {
	for len(s.items) > 1 && (len(s.items) > maxSnapCount || s.TotalBytes() > maxSnapBudgetB) {
		// Evict oldest snapshot cleanly without retaining pointer in slice backing array
		copy(s.items, s.items[1:])
		s.items[len(s.items)-1] = nil
		s.items = s.items[:len(s.items)-1]
	}
}

// Restore writes a sparse MemorySnapshot back into dst linear memory slice in place.
func (sn *MemorySnapshot) Restore(dst []byte) bool {
	if sn == nil || len(dst) < int(sn.MemSize) {
		return false
	}
	for i, pr := range sn.Pages {
		off := i * snapPageSize
		end := off + snapPageSize
		if end > int(sn.MemSize) {
			end = int(sn.MemSize)
		}
		target := dst[off:end]
		switch pr.kind {
		case pageZero:
			clear(target)
		case pageErased:
			copy(target, erasedPage[:len(target)])
		case pageData:
			copy(target, pr.data)
		}
	}
	return true
}
