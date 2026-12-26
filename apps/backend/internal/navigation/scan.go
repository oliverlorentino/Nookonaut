package navigation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
)

// Frame binds the latest accepted camera observation to a stationary pose.
// This layer never sees pixels or the user's request.
func (b *Controller) Frame(id string, n int) {
	b.frame = id
	b.views = append(b.views, exposure{id, b.p, b.heading, b.area()})
	b.offers, b.routes = nil, nil
	b.g.visited = append(b.g.visited, b.p)
	b.progress()
	b.trace(entry{"event": entry{"t": b.s.Time, "frame": n, "loc": b.Place()}, "area": b.area()})
}
func (b *Controller) area() float64 { return float64(b.g.known) * resolution * resolution }
func (b *Controller) maxForward() float64 {
	if b.frame == "" {
		return 0
	}
	return b.verifiedStraight()
}
func (b *Controller) verifiedStraight() float64 {
	if !b.Ready() || !b.confirmed || b.s.veto(b.c.Limit) != nil {
		return 0
	}
	limit := min(b.s.MM[0], b.s.MM[1], b.s.MM[2]) - 410
	wall, _ := b.g.clearance()
	if id := cell(b.p); id < 0 || wall[id] == 0 {
		return 0
	}
	var safe float64
	for cm := 5; cm <= 40 && cm*10 <= limit; cm++ {
		m := float64(cm) / 100
		if !clearLine(wall, b.p, b.p.add(polar(b.heading).mul(m))) {
			break
		}
		safe = m
	}
	return safe
}

func (b *Controller) Snapshot() map[string]any {
	return entry{"observation_id": b.frame, "local_xy_m": [2]float64{b.p.X, b.p.Y},
		"heading_deg": math.Remainder(b.heading/rad, 360), "tof_deg": b.c.Angles, "tof_mm": b.s.MM,
		"stop_confirmed": b.confirmed, "max_forward_m": b.maxForward(), "known_m2": b.area(),
		"device_ms": b.s.Time, "limit": b.finish}
}

// Viewpoints returns only the current explicitly requested map options.
func (b *Controller) Viewpoints() []Candidate { return b.offers }
func (b *Controller) mapOptions() []Candidate {
	if b.routes != nil || b.frame == "" || !b.Ready() || !b.confirmed {
		return b.offers
	}
	b.routes = map[string][]Point{}
	for k, o := range b.g.options(b.p) {
		b.offer(fmt.Sprintf("%s-V%d", b.frame, k+1), o.path, "已建图内的观察位置，未确认房间", o.score)
	}
	return b.offers
}

func (b *Controller) Call(ctx context.Context, name string, args json.RawMessage) Result {
	var a request
	var face float64
	deny := func(reason string) Result {
		return Result{Status: "denied", Reason: reason, Stopped: b.confirmed, Data: b.Snapshot()}
	}
	if ctx.Err() != nil || !b.Ready() || json.Unmarshal(args, &a) != nil {
		return deny("unavailable")
	}
	switch name {
	case "get_map", "get_pose", "get_obstacles":
		data := b.Snapshot()
		if name == "get_map" {
			data = b.query(a)
		}
		return Result{Status: "ok", Stopped: b.confirmed, Data: data}
	case "look_at":
		var ok bool
		face, ok = b.resolve(a.Direction)
		if !ok {
			return deny("unknown_or_repeated_direction")
		}
	case "probe":
		if b.frame == "" || a.Direction != b.frame+"-P1" || b.maxForward() < .05 {
			return deny("unknown_or_unsafe_probe")
		}
	case "rotate", "move_distance":
		if b.frame == "" || a.Frame != b.frame {
			return deny("stale_observation")
		}
	case "navigate_to":
		if a.Face != "" {
			var ok bool
			face, ok = b.resolve(a.Face)
			if !ok {
				return deny("unknown_face")
			}
		}
		if len(b.routes[a.Target]) == 0 {
			return deny("unknown_target")
		}
	default:
		return deny("unavailable")
	}
	if err := b.Preflight(ctx); err != nil {
		return Result{Status: "blocked", Reason: err.Error(), Stopped: b.confirmed}
	}
	if name == "rotate" {
		if math.Abs(a.Angle) < 5 || math.Abs(a.Angle) > 180 {
			return deny("turn_requires_5_to_180_deg")
		}
		if !b.canTurn() {
			return deny("turn_clearance")
		}
	}
	if name == "move_distance" && (a.Distance < .05 || a.Distance > b.maxForward()) {
		return deny("outside_verified_corridor")
	}
	b.route = b.routes[a.Target]
	b.deadlineMS = b.s.Time + 45000
	if name == "probe" {
		b.deadlineMS = b.s.Time + 10000
	}
	defer func() { b.deadlineMS = 0 }()
	b.trace(entry{"execute": name, "arguments": args, "t": b.s.Time, "frame": b.frame})
	b.frame, b.routes, b.offers = "", nil, nil
	start, h := b.path, b.heading
	var err error
	var partial bool
	var reason string
	switch name {
	case "look_at":
		err = b.face(ctx, face)
	case "probe":
		reason, err = b.probe(ctx)
		partial = reason == "clearance" || reason == "time_budget"
	case "rotate":
		err = b.face(ctx, h+a.Angle*rad)
	case "move_distance":
		for left := a.Distance; left > .015; left = a.Distance - (b.path - start) {
			step := min(.128, left)
			d := min(b.s.MM[0], b.s.MM[1], b.s.MM[2])
			wall, _ := b.g.clearance()
			if d < 345 || float64(d-410)*.001 < step || !clearLine(wall, b.p, b.p.add(polar(b.heading).mul(step))) {
				partial = true
				break
			}
			if err = b.segment(ctx, step, 0); err != nil {
				break
			}
			if b.path-start > a.Distance+.02 || math.Abs(b.heading-h) > .10 {
				partial = true
				break
			}
			if b.path-start < a.Distance-left+.002 {
				partial = true
				break
			}
		}
	case "navigate_to":
		partial, err = b.navigate(ctx, start)
		if !partial && err == nil && a.Face != "" {
			err = b.face(ctx, face)
		}
	}
	b.stamp()
	result := Result{Status: "ok", Reason: reason, Motion: true, Stopped: b.confirmed, Actual: b.path - start, Data: entry{"actual_turn_deg": (b.heading - h) / rad}}
	if name == "navigate_to" {
		e := b.p.delta(b.route[len(b.route)-1]).length()
		result.Data.(entry)["target_error_m"] = e
		partial = partial || e > .05
	}
	if err == errUnstarted && b.confirmed && b.s.State == "idle" {
		result.Status, result.Reason = "partial", err.Error()
		b.n++
		return result
	}
	if err != nil {
		b.end(err.Error())
		result.Status, result.Reason = "blocked", err.Error()
		return result
	}
	if partial {
		result.Status = "partial"
		if result.Reason == "" {
			result.Reason = "progress_or_clearance"
		}
	}
	b.n++
	return result
}
