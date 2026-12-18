package sim

import "math"

// Pt is a 2D point in workbench canvas coordinates (persisted in lioslab.json wire.via).
type Pt struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
}

// Rect is an axis-aligned obstacle rectangle on the 2D bench.
type Rect struct {
	X, Y, W, H float32
}

// WireSegment records an axis-aligned segment of an already-routed wire for parallel lane separation.
type WireSegment struct {
	Axis string  // "h" or "v"
	Pos  float32 // constant Y (if "h") or X (if "v")
	From float32
	To   float32
}

// WireColorChoice defines Lioslab's standard jumper wire palette.
type WireColorChoice struct {
	Name string
	Hex  string
}

var WirePalette = []WireColorChoice{
	{Name: "Blue", Hex: "#3b82f6"},
	{Name: "Green", Hex: "#22c55e"},
	{Name: "Yellow", Hex: "#eab308"},
	{Name: "Purple", Hex: "#a855f7"},
	{Name: "Orange", Hex: "#f97316"},
	{Name: "Teal", Hex: "#14b8a6"},
	{Name: "Pink", Hex: "#ec4899"},
	{Name: "Red", Hex: "#e5484d"},
	{Name: "Black", Hex: "#555a64"},
	{Name: "White", Hex: "#dce0e5"},
}

var autoSignalWireColors = []string{
	"#3b82f6", "#22c55e", "#eab308", "#a855f7", "#f97316", "#14b8a6", "#ec4899",
}

// AutoWireColor picks Lioslab web's automatic wire color: dark grey for GND, red for VCC, rotating vibrant palette for IO.
func AutoWireColor(kindA, kindB string, colorIdx int) string {
	if kindA == "gnd" || kindB == "gnd" {
		return "#555a64"
	}
	if kindA == "vcc" || kindB == "vcc" {
		return "#e5484d"
	}
	if colorIdx < 0 {
		colorIdx = 0
	}
	return autoSignalWireColors[colorIdx%len(autoSignalWireColors)]
}

// SnapGrid snaps coordinate v to the nearest grid multiple (default 10px in Lioslab).
func SnapGrid(v, grid float32) float32 {
	if grid <= 0 {
		grid = 10
	}
	return float32(math.Round(float64(v/grid))) * grid
}

// RotatePinPos rotates a local pin coordinate (px, py) around a part/board's center (w/2, h/2) by rotDeg (0/90/180/270).
func RotatePinPos(px, py, w, h float32, rotDeg int) (float32, float32) {
	rot := ((rotDeg % 360) + 360) % 360
	if rot == 0 {
		return px, py
	}
	cx, cy := w*0.5, h*0.5
	dx, dy := px-cx, py-cy
	switch rot {
	case 90:
		return cx - dy, cy + dx
	case 180:
		return cx - dx, cy - dy
	case 270:
		return cx + dy, cy - dx
	default:
		rad := float64(rot) * math.Pi / 180.0
		c, s := float32(math.Cos(rad)), float32(math.Sin(rad))
		return cx + dx*c - dy*s, cy + dx*s + dy*c
	}
}

// RotateOutVec rotates a unit pin exit vector by rotDeg (0/90/180/270).
func RotateOutVec(v Pt, rotDeg int) Pt {
	rot := ((rotDeg % 360) + 360) % 360
	switch rot {
	case 90:
		return Pt{X: -v.Y, Y: v.X}
	case 180:
		return Pt{X: -v.X, Y: -v.Y}
	case 270:
		return Pt{X: v.Y, Y: -v.X}
	default:
		return v
	}
}

// RotatedBounds computes the axis-aligned world bounding box of a part/board rotated around its center.
func RotatedBounds(x, y, w, h float32, rotDeg int) Rect {
	rot := ((rotDeg % 360) + 360) % 360
	if rot == 90 || rot == 270 {
		cx, cy := x+w*0.5, y+h*0.5
		return Rect{X: cx - h*0.5, Y: cy - w*0.5, W: h, H: w}
	}
	return Rect{X: x, Y: y, W: w, H: h}
}

const (
	routeEps   float32 = 0.05
	lanePitch  float32 = 7.0
	minWireGap float32 = 5.5
	pinStubLen float32 = 14.0
)

func samePt(a, b Pt) bool {
	return absf(a.X-b.X) < routeEps && absf(a.Y-b.Y) < routeEps
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// OutVector maps a pin exit side ("left", "right", "top"/"up", "bottom"/"down") to a unit direction vector.
func OutVector(side string) Pt {
	switch side {
	case "left":
		return Pt{X: -1, Y: 0}
	case "right":
		return Pt{X: 1, Y: 0}
	case "top", "up":
		return Pt{X: 0, Y: -1}
	default:
		return Pt{X: 0, Y: 1}
	}
}

// SegmentsOf extracts axis-aligned segments from an orthogonal polyline.
func SegmentsOf(pts []Pt) []WireSegment {
	out := make([]WireSegment, 0, len(pts))
	for i := 0; i < len(pts)-1; i++ {
		p1, p2 := pts[i], pts[i+1]
		if absf(p1.Y-p2.Y) < routeEps {
			lo, hi := min(p1.X, p2.X), max(p1.X, p2.X)
			if hi-lo > routeEps {
				out = append(out, WireSegment{Axis: "h", Pos: p1.Y, From: lo, To: hi})
			}
		} else if absf(p1.X-p2.X) < routeEps {
			lo, hi := min(p1.Y, p2.Y), max(p1.Y, p2.Y)
			if hi-lo > routeEps {
				out = append(out, WireSegment{Axis: "v", Pos: p1.X, From: lo, To: hi})
			}
		}
	}
	return out
}

// SimplifyOrthogonal removes consecutive duplicates and collinear intermediate vertices.
func SimplifyOrthogonal(raw []Pt) []Pt {
	dedup := make([]Pt, 0, len(raw))
	for _, p := range raw {
		if len(dedup) == 0 || !samePt(dedup[len(dedup)-1], p) {
			dedup = append(dedup, p)
		}
	}
	if len(dedup) <= 2 {
		return dedup
	}
	out := []Pt{dedup[0]}
	for i := 1; i < len(dedup)-1; i++ {
		prev, cur, next := out[len(out)-1], dedup[i], dedup[i+1]
		sameX := absf(prev.X-cur.X) < routeEps && absf(cur.X-next.X) < routeEps
		sameY := absf(prev.Y-cur.Y) < routeEps && absf(cur.Y-next.Y) < routeEps
		if sameX || sameY {
			continue
		}
		out = append(out, cur)
	}
	last := dedup[len(dedup)-1]
	if !samePt(out[len(out)-1], last) {
		out = append(out, last)
	}
	return out
}

func segmentRectOverlap(p1, p2 Pt, r Rect) float32 {
	rx0, ry0, rx1, ry1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	if absf(p1.Y-p2.Y) < routeEps {
		if p1.Y <= ry0+routeEps || p1.Y >= ry1-routeEps {
			return 0
		}
		x0 := max(min(p1.X, p2.X), rx0)
		x1 := min(max(p1.X, p2.X), rx1)
		return max(0, x1-x0)
	}
	if absf(p1.X-p2.X) < routeEps {
		if p1.X <= rx0+routeEps || p1.X >= rx1-routeEps {
			return 0
		}
		y0 := max(min(p1.Y, p2.Y), ry0)
		y1 := min(max(p1.Y, p2.Y), ry1)
		return max(0, y1-y0)
	}
	return 0
}

func pointInsideRect(p Pt, r Rect) bool {
	return p.X > r.X+routeEps && p.X < r.X+r.W-routeEps && p.Y > r.Y+routeEps && p.Y < r.Y+r.H-routeEps
}

func wireOverlapPenalty(p1, p2, pinA, pinB Pt, occupied []WireSegment) float32 {
	if len(occupied) == 0 {
		return 0
	}
	var axis string
	var pos, from, to float32
	if absf(p1.Y-p2.Y) < routeEps {
		axis, pos = "h", p1.Y
		from, to = min(p1.X, p2.X), max(p1.X, p2.X)
	} else if absf(p1.X-p2.X) < routeEps {
		axis, pos = "v", p1.X
		from, to = min(p1.Y, p2.Y), max(p1.Y, p2.Y)
	} else {
		return 0
	}
	if to-from <= routeEps {
		return 0
	}

	var penalty float32
	for _, s := range occupied {
		if s.Axis == axis {
			gap := absf(pos - s.Pos)
			if gap >= minWireGap {
				continue
			}
			ovStart := max(from, s.From)
			ovEnd := min(to, s.To)
			ov := ovEnd - ovStart
			if ov <= 1 {
				continue
			}
			// Allow wires sharing a pin to touch right at the pin tip
			pinTouch := ov <= 8 &&
				((axis == "h" &&
					((absf(pos-pinA.Y) < 1 && (absf(ovStart-pinA.X) < 1 || absf(ovEnd-pinA.X) < 1)) ||
						(absf(pos-pinB.Y) < 1 && (absf(ovStart-pinB.X) < 1 || absf(ovEnd-pinB.X) < 1)))) ||
					(axis == "v" &&
						((absf(pos-pinA.X) < 1 && (absf(ovStart-pinA.Y) < 1 || absf(ovEnd-pinA.Y) < 1)) ||
							(absf(pos-pinB.X) < 1 && (absf(ovStart-pinB.Y) < 1 || absf(ovEnd-pinB.Y) < 1)))))
			if pinTouch {
				continue
			}
			if gap < 1.5 {
				penalty += ov*90 + 260
			} else {
				penalty += ov*35 + 75
			}
		} else {
			// Gentle crossing tie-breaker so non-crossing routes win
			if pos > s.From+1 && pos < s.To-1 && s.Pos > from+1 && s.Pos < to-1 {
				penalty += 10
			}
		}
	}
	return penalty
}

func scoreRoute(pts []Pt, outA, outB Pt, obstacles []Rect, occupied []WireSegment) float32 {
	var length, obsPen, ovPen float32
	n := len(pts)
	if n < 2 {
		return 1e9
	}
	pinA, pinB := pts[0], pts[n-1]
	for i := 0; i < n-1; i++ {
		p1, p2 := pts[i], pts[i+1]
		length += absf(p2.X-p1.X) + absf(p2.Y-p1.Y)
		isEdgeStub := i == 0 || i == n-2
		for _, r := range obstacles {
			ov := segmentRectOverlap(p1, p2, r)
			if ov > 0 {
				if isEdgeStub && (pointInsideRect(p1, r) || pointInsideRect(p2, r)) {
					obsPen += ov * 4
				} else {
					obsPen += ov * 36
				}
			}
		}
		ovPen += wireOverlapPenalty(p1, p2, pinA, pinB, occupied)
	}
	bends := float32(max(0, n-2)) * 12
	var dirPen float32
	if n >= 2 {
		d0x, d0y := pts[1].X-pts[0].X, pts[1].Y-pts[0].Y
		dotA := d0x*outA.X + d0y*outA.Y
		if dotA < -routeEps {
			dirPen += 120
		} else if absf(dotA) < routeEps && (outA.X != 0 || outA.Y != 0) {
			dirPen += 35
		}
		dnx, dny := pts[n-2].X-pts[n-1].X, pts[n-2].Y-pts[n-1].Y
		dotB := dnx*outB.X + dny*outB.Y
		if dotB < -routeEps {
			dirPen += 120
		} else if absf(dotB) < routeEps && (outB.X != 0 || outB.Y != 0) {
			dirPen += 35
		}
	}
	return length + obsPen + ovPen + bends + dirPen
}

// RouteWire computes a Lioslab-style obstacle-avoiding orthogonal Manhattan route with parallel lane separation.
func RouteWire(pinA Pt, sideA string, pinB Pt, sideB string, obstacles []Rect, occupied []WireSegment) []Pt {
	return RouteWireWithVecs(pinA, OutVector(sideA), pinB, OutVector(sideB), obstacles, 0, occupied)
}

// RouteWireWithVecs matches Lioslab web's routeOrthogonal with explicit exit vectors and parallel lane offset.
func RouteWireWithVecs(pinA, dA, pinB, dB Pt, obstacles []Rect, laneOffset float32, occupied []WireSegment) []Pt {
	sA := Pt{X: pinA.X + dA.X*pinStubLen, Y: pinA.Y + dA.Y*pinStubLen}
	sB := Pt{X: pinB.X + dB.X*pinStubLen, Y: pinB.Y + dB.Y*pinStubLen}

	var candidates [][]Pt
	add := func(raw ...Pt) {
		candidates = append(candidates, SimplifyOrthogonal(raw))
	}

	// 1. Direct L routes from stubs
	add(pinA, sA, Pt{X: sB.X, Y: sA.Y}, sB, pinB)
	add(pinA, sA, Pt{X: sA.X, Y: sB.Y}, sB, pinB)

	// 2. Z routes with parallel lane offsets around midpoint (matching Lioslab web's laneFor + occupied fanning)
	baseMidX := SnapGrid((sA.X+sB.X)*0.5, 5) + laneOffset
	baseMidY := SnapGrid((sA.Y+sB.Y)*0.5, 5) + laneOffset
	for k := -4; k <= 4; k++ {
		off := float32(k) * lanePitch
		mx := baseMidX + off
		my := baseMidY + off
		add(pinA, sA, Pt{X: mx, Y: sA.Y}, Pt{X: mx, Y: sB.Y}, sB, pinB)
		add(pinA, sA, Pt{X: sA.X, Y: my}, Pt{X: sB.X, Y: my}, sB, pinB)
	}

	// 3. Obstacle-clearing outer perimeter corridors (top, bottom, left, right of all obstacles)
	if len(obstacles) > 0 {
		minX, minY := obstacles[0].X, obstacles[0].Y
		maxX, maxY := obstacles[0].X+obstacles[0].W, obstacles[0].Y+obstacles[0].H
		for _, r := range obstacles[1:] {
			minX = min(minX, r.X)
			minY = min(minY, r.Y)
			maxX = max(maxX, r.X+r.W)
			maxY = max(maxY, r.Y+r.H)
		}
		for lane := 0; lane < 4; lane++ {
			pad := float32(12) + float32(lane)*lanePitch + absf(laneOffset)
			topY := minY - pad
			botY := maxY + pad
			leftX := minX - pad
			rightX := maxX + pad
			add(pinA, sA, Pt{X: sA.X, Y: topY}, Pt{X: sB.X, Y: topY}, sB, pinB)
			add(pinA, sA, Pt{X: sA.X, Y: botY}, Pt{X: sB.X, Y: botY}, sB, pinB)
			add(pinA, sA, Pt{X: leftX, Y: sA.Y}, Pt{X: leftX, Y: sB.Y}, sB, pinB)
			add(pinA, sA, Pt{X: rightX, Y: sA.Y}, Pt{X: rightX, Y: sB.Y}, sB, pinB)
		}
	}

	best := candidates[0]
	bestScore := scoreRoute(best, dA, dB, obstacles, occupied)
	for _, cand := range candidates[1:] {
		sc := scoreRoute(cand, dA, dB, obstacles, occupied)
		if sc < bestScore {
			bestScore = sc
			best = cand
		}
	}
	return best
}

// SegmentAxis classifies segment segIdx of pts as "h" (horizontal), "v" (vertical), or "".
func SegmentAxis(pts []Pt, segIdx int) string {
	if segIdx < 0 || segIdx >= len(pts)-1 {
		return ""
	}
	p1, p2 := pts[segIdx], pts[segIdx+1]
	if absf(p1.Y-p2.Y) < routeEps && absf(p1.X-p2.X) > routeEps {
		return "h"
	}
	if absf(p1.X-p2.X) < routeEps && absf(p1.Y-p2.Y) > routeEps {
		return "v"
	}
	return ""
}

// NearestSegment returns the index and distance of the closest segment on pts to point p.
func NearestSegment(pts []Pt, p Pt) (int, float32) {
	bestIdx := -1
	bestDist := float32(math.MaxFloat32)
	for i := 0; i < len(pts)-1; i++ {
		ax, ay := pts[i].X, pts[i].Y
		bx, by := pts[i+1].X, pts[i+1].Y
		dx, dy := bx-ax, by-ay
		l2 := dx*dx + dy*dy
		var t float32
		if l2 > routeEps {
			t = ((p.X-ax)*dx + (p.Y-ay)*dy) / l2
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
		}
		px, py := ax+t*dx, ay+t*dy
		d := float32(math.Hypot(float64(p.X-px), float64(p.Y-py)))
		if d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	return bestIdx, bestDist
}

// DragOrthogonalSegment mirrors Lioslab web's dragOrthogonalSegment: slides segment segIdx
// orthogonally to targetCoord (Y if horizontal, X if vertical), keeping pin endpoints anchored
// and all corners 90°. Returns the updated via waypoint slice (excluding endpoints).
func DragOrthogonalSegment(pts []Pt, segIdx int, targetCoord float32) ([]Pt, bool) {
	if len(pts) < 2 || segIdx < 0 || segIdx >= len(pts)-1 {
		return nil, false
	}
	axis := SegmentAxis(pts, segIdx)
	if axis == "" {
		return nil, false
	}
	cp := make([]Pt, len(pts))
	copy(cp, pts)
	i1, i2 := segIdx, segIdx+1

	// If dragged segment touches start pin, insert perpendicular stub so start pin stays anchored.
	if i1 == 0 {
		cp = append(cp[:1], append([]Pt{cp[0]}, cp[1:]...)...)
		i1 = 1
		i2 = 2
	}
	// If dragged segment touches end pin, insert perpendicular stub before end pin.
	if i2 == len(cp)-1 {
		cp = append(cp[:i2], append([]Pt{cp[i2]}, cp[i2:]...)...)
	}

	if axis == "h" {
		cp[i1].Y = targetCoord
		cp[i2].Y = targetCoord
	} else {
		cp[i1].X = targetCoord
		cp[i2].X = targetCoord
	}
	clean := SimplifyOrthogonal(cp)
	if len(clean) <= 2 {
		return nil, true
	}
	return clean[1 : len(clean)-1], true
}

func preferHorizontalFirst(a, outA Pt, via []Pt, flip bool) bool {
	var horiz bool
	if len(via) == 0 {
		horiz = absf(outA.X) >= absf(outA.Y)
	} else {
		prev := a
		if len(via) >= 2 {
			prev = via[len(via)-2]
		}
		last := via[len(via)-1]
		prevWasHoriz := absf(last.X-prev.X) >= absf(last.Y-prev.Y)
		horiz = !prevWasHoriz
	}
	if flip {
		return !horiz
	}
	return horiz
}

// PreviewOrthogonal computes Lioslab web's live 90° preview polyline while drawing a wire.
func PreviewOrthogonal(a, outA Pt, via []Pt, cursor Pt, flip bool) []Pt {
	last := a
	if len(via) > 0 {
		last = via[len(via)-1]
	}
	base := make([]Pt, 0, len(via)+3)
	base = append(base, a)
	base = append(base, via...)
	if samePt(last, cursor) {
		return SimplifyOrthogonal(base)
	}
	if absf(last.X-cursor.X) < routeEps || absf(last.Y-cursor.Y) < routeEps {
		return SimplifyOrthogonal(append(base, cursor))
	}
	hFirst := preferHorizontalFirst(a, outA, via, flip)
	var elbow Pt
	if hFirst {
		elbow = Pt{X: cursor.X, Y: last.Y}
	} else {
		elbow = Pt{X: last.X, Y: cursor.Y}
	}
	return SimplifyOrthogonal(append(base, elbow, cursor))
}

// CommitOrthogonalClick commits an empty-canvas click during wiring into the updated via list.
func CommitOrthogonalClick(a, outA Pt, via []Pt, cursor Pt, flip bool) []Pt {
	full := PreviewOrthogonal(a, outA, via, cursor, flip)
	if len(full) <= 1 {
		return nil
	}
	out := make([]Pt, len(full)-1)
	copy(out, full[1:])
	return out
}

// FinishOrthogonalWire finishes a manually-bent wire at target pin b, ensuring the final leg is strictly 90°.
func FinishOrthogonalWire(a, outA Pt, via []Pt, b Pt, flip bool) []Pt {
	if len(via) == 0 {
		return nil
	}
	full := PreviewOrthogonal(a, outA, via, b, flip)
	if len(full) <= 2 {
		return nil
	}
	out := make([]Pt, len(full)-2)
	copy(out, full[1:len(full)-1])
	return out
}

// InsertWaypoint inserts pt into via on the nearest segment of [a, ...via, b] (matching Lioslab web double-click).
func InsertWaypoint(a, b Pt, via []Pt, pt Pt) []Pt {
	chain := make([]Pt, 0, len(via)+2)
	chain = append(chain, a)
	chain = append(chain, via...)
	chain = append(chain, b)
	idx, _ := NearestSegment(chain, pt)
	if idx < 0 || idx > len(via) {
		idx = len(via)
	}
	out := make([]Pt, 0, len(via)+1)
	out = append(out, via[:idx]...)
	out = append(out, pt)
	out = append(out, via[idx:]...)
	return out
}

// HitTestWire checks if point (mx, my) lies within tol pixels of any segment of polyline pts.
func HitTestWire(mx, my float32, pts []Pt, tol float32) bool {
	tolSq := tol * tol
	for i := 0; i < len(pts)-1; i++ {
		ax, ay := pts[i].X, pts[i].Y
		bx, by := pts[i+1].X, pts[i+1].Y
		dx, dy := bx-ax, by-ay
		l2 := dx*dx + dy*dy
		var t float32
		if l2 > 0.0001 {
			t = ((mx-ax)*dx + (my-ay)*dy) / l2
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
		}
		px, py := ax+t*dx, ay+t*dy
		ddx, ddy := mx-px, my-py
		if ddx*ddx+ddy*ddy <= tolSq {
			return true
		}
	}
	return false
}

// PointDist returns Euclidean distance between two points.
func PointDist(a, b Pt) float32 {
	return float32(math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y)))
}
