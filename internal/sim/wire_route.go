package sim

import "math"

// Pt is a 2D point in workbench canvas coordinates.
type Pt struct {
	X, Y float32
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
	{Name: "Green", Hex: "#98c379"},
	{Name: "Red", Hex: "#e06c75"},
	{Name: "Black", Hex: "#6b7280"},
	{Name: "Blue", Hex: "#61afef"},
	{Name: "Yellow", Hex: "#e5c07b"},
	{Name: "Orange", Hex: "#d19a66"},
	{Name: "Purple", Hex: "#c678dd"},
	{Name: "White", Hex: "#dce0e5"},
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

func scoreRoute(pts []Pt, obstacles []Rect, occupied []WireSegment) float32 {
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
	return length + obsPen + ovPen + bends
}

// RouteWire computes a Lioslab-style obstacle-avoiding orthogonal Manhattan route with parallel lane separation.
func RouteWire(pinA Pt, sideA string, pinB Pt, sideB string, obstacles []Rect, occupied []WireSegment) []Pt {
	dA := OutVector(sideA)
	dB := OutVector(sideB)
	sA := Pt{X: pinA.X + dA.X*pinStubLen, Y: pinA.Y + dA.Y*pinStubLen}
	sB := Pt{X: pinB.X + dB.X*pinStubLen, Y: pinB.Y + dB.Y*pinStubLen}

	var candidates [][]Pt
	add := func(raw ...Pt) {
		candidates = append(candidates, SimplifyOrthogonal(raw))
	}

	// 1. Direct L routes from stubs
	add(pinA, sA, Pt{X: sB.X, Y: sA.Y}, sB, pinB)
	add(pinA, sA, Pt{X: sA.X, Y: sB.Y}, sB, pinB)

	// 2. Z routes with multiple parallel lane offsets around midpoint
	midX := (sA.X + sB.X) * 0.5
	midY := (sA.Y + sB.Y) * 0.5
	for k := -4; k <= 4; k++ {
		off := float32(k) * lanePitch
		mx := midX + off
		my := midY + off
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
			pad := float32(12) + float32(lane)*lanePitch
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
	bestScore := scoreRoute(best, obstacles, occupied)
	for _, cand := range candidates[1:] {
		sc := scoreRoute(cand, obstacles, occupied)
		if sc < bestScore {
			bestScore = sc
			best = cand
		}
	}
	return best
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
