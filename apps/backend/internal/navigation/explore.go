package navigation

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
)

// Option IDs are capabilities for one exposure. No label, scene identity,
// or object category participates in geometry or target selection.
type Direction struct {
	ID       string  `json:"direction_id"`
	Angle    int     `json:"bearing_deg"`
	Previous string  `json:"previous_view,omitempty"`
	Verified float64 `json:"verified_now_m,omitempty"`
	Limit    float64 `json:"limit_m,omitempty"`
}

type Choices struct {
	Looks   []Direction `json:"look_options"`
	Probes  []Direction `json:"probe_options"`
	Targets []Candidate `json:"navigation_targets"`
	Reason  string      `json:"reason,omitempty"`
	Repeats int         `json:"repeated_without_progress"`
}

func near(f exposure, p Point, h float64) bool {
	return f.at.delta(p).length() <= .15 && math.Abs(math.Remainder(f.yaw-h, 2*math.Pi)) <= 20*rad
}
func (b *Controller) previous(p Point, h float64, before int) string {
	for i := before - 1; i >= max(0, before-6); i-- {
		if near(b.views[i], p, h) {
			return b.views[i].id
		}
	}
	return ""
}

// Similar views alone are not a loop. Translation, new coverage or a
// measurable visual change at a matched viewpoint resets the counter.
func (b *Controller) progress() {
	n := len(b.views) - 1
	if n < 1 {
		return
	}
	f := b.views[n]
	if b.previous(f.at, f.yaw, n) == "" || f.area-b.views[n-1].area >= .02 ||
		f.at.delta(b.views[n-1].at).length() >= .04 ||
		f.at.delta(b.views[max(0, n-b.repeats-1)].at).length() > .15 {
		b.repeats = 0
	} else {
		b.repeats++
	}
}
func (b *Controller) MatchedFrame() string {
	return b.previous(b.p, b.heading, len(b.views)-1)
}
func (b *Controller) ChangedView() { b.repeats = 0 }

// Atlas-only turn veto. Three front beams cannot certify the full swept
// body on a real floor. Never use this test to enable a real actuator.
func (b *Controller) canTurn() bool {
	if !b.confirmed || !b.Ready() || b.s.veto(b.c.Limit) != nil || min(b.s.MM[0], b.s.MM[1], b.s.MM[2]) < 345 {
		return false
	}
	i := cell(b.p)
	if i < 0 {
		return false
	}
	for x := -7; x <= 7; x++ {
		for y := -7; y <= 7; y++ {
			j := index(i/side+x, i%side+y)
			if x*x+y*y <= 49 && (j < 0 || b.g.cells[j] == 2) {
				return false
			}
		}
	}
	return true
}

func (b *Controller) directions() []Direction {
	opts := []Direction{}
	if b.frame == "" || !b.canTurn() {
		return opts
	}
	for i, a := range []int{15, 30, 45, 60, 90, 120, 150, 180, -150, -120, -90, -60, -45, -30, -15} {
		prev := b.previous(b.p, b.heading+float64(a)*rad, len(b.views)-1)
		if prev != "" && b.repeats >= 2 {
			continue
		}
		opts = append(opts, Direction{ID: fmt.Sprintf("%s-S%d", b.frame, i+1), Angle: a, Previous: prev})
	}
	return opts
}
func (b *Controller) Choices(translate bool) Choices {
	out := Choices{Looks: b.directions(), Probes: []Direction{}, Targets: []Candidate{}, Repeats: b.repeats}
	if !translate || b.frame == "" || !b.Ready() || !b.confirmed || b.s.veto(b.c.Limit) != nil {
		out.Reason = "translation_unavailable"
		return out
	}
	if d := b.maxForward(); d >= .05 {
		out.Probes = append(out.Probes, Direction{ID: b.frame + "-P1", Verified: d, Limit: .40})
	}
	out.Targets = append(out.Targets, b.mapOptions()...)
	if len(out.Targets) == 0 {
		out.Reason = "no_distant_viewpoint"
		if len(out.Probes) == 0 {
			out.Reason = "no_verified_corridor"
		}
	}
	return out
}

type request struct {
	Frame     string   `json:"observation_id"`
	Target    string   `json:"target_id"`
	Direction string   `json:"direction_id"`
	Face      string   `json:"face_id"`
	Angle     float64  `json:"angle_deg"`
	Distance  float64  `json:"distance_m"`
	Visit     string   `json:"revisit_frame"`
	Bearing   *float64 `json:"bearing_deg"`
	ImageX    *float64 `json:"image_x"`
}

func (b *Controller) resolve(id string) (float64, bool) {
	for _, o := range b.directions() {
		if o.ID == id {
			return b.heading + float64(o.Angle)*rad, true
		}
	}
	return 0, false
}

// At most one straight, sensor-limited exploration interval. A newly
// available distant viewpoint is a reason to stop, never a command to go.
func (b *Controller) probe(ctx context.Context) (string, error) {
	start, yaw, t0 := b.path, b.heading, b.s.Time
	hadTarget := len(b.g.options(b.p)) != 0
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		left := .40 - (b.path - start)
		if left < .05 {
			return "interval", nil
		}
		if b.s.Time-t0 >= 10000 {
			return "time_budget", nil
		}
		step := min(.128, left, b.verifiedStraight())
		if step < .05 {
			return "clearance", nil
		}
		before, at := b.path, b.s.Time
		if err := b.segment(ctx, step, 0); err != nil {
			return "", err
		}
		if b.path-before < .01 || math.Abs(b.heading-yaw) > .10 || b.path-start > .42 {
			return "", errors.New("progress")
		}
		if slices.Min(b.s.At) <= at {
			return "", errors.New("stale_range")
		}
		if !hadTarget && len(b.g.options(b.p)) > 0 {
			return "viewpoint_available", nil
		}
	}
}

func (b *Controller) offer(id string, path []Point, hint string, score float64) Candidate {
	p := b.p
	v := Candidate{ID: id, Hint: hint}
	for _, dst := range path {
		v.Distance += dst.delta(p).length()
		p = dst
	}
	v.Distance = hundredth(v.Distance)
	bearing := func(dst Point) float64 {
		d := dst.delta(b.p)
		return math.Round(math.Remainder((math.Atan2(d.Y, d.X)-b.heading)/rad, 360))
	}
	v.Bearing = bearing(p)
	v.Initial = bearing(path[0])
	v.X, v.Y = hundredth(p.X), hundredth(p.Y)
	b.routes[id] = path
	b.offers = append(b.offers, v)
	b.trace(entry{"candidate": v, "t": b.s.Time, "route": path, "score": score, "known": b.g.known})
	return v
}

// Querying a previous exposure requests a route to its actual position,
// independent of the novelty filter. Never silently truncate a revisit.
func (b *Controller) query(a request) entry {
	d := b.Snapshot()
	options := b.mapOptions()
	if b.frame == "" || b.routes == nil {
		d["reason"] = "no_frame"
		return d
	}
	if a.Visit != "" {
		id := b.frame + "-R" + a.Visit
		i := slices.IndexFunc(b.views, func(f exposure) bool { return f.id == a.Visit })
		if i < 0 {
			d["reason"] = "unknown_frame"
			return d
		}
		dst := b.views[i].at
		if dst.delta(b.p).length() < .05 {
			d["reason"] = "already_here"
			return d
		}
		if _, ok := b.routes[id]; !ok {
			path := b.g.routeTo(b.p, dst, 1.35)
			if len(path) == 0 {
				d["reason"] = "revisit_out_of_reach"
				return d
			}
			b.offer(id, path, "回访 "+a.Visit, 0)
		}
		options = b.offers
		options = slices.DeleteFunc(slices.Clone(options), func(v Candidate) bool { return v.ID != id })
	}
	if a.ImageX != nil {
		// Atlas has a fixed 800x480 rectilinear rear lens. A pixel gives
		// only a bearing; never infer distance or attach an arbitrary ToF.
		angle := math.Atan((1-2*(*a.ImageX))*math.Tan(.5*b.c.VFOV*rad)*800/480) / rad
		a.Bearing = &angle
	}
	if a.Bearing != nil {
		d["bearing_deg"] = hundredth(*a.Bearing)
		close := func(x float64) bool { return math.Abs(math.Remainder(x-*a.Bearing, 360)) <= 22.5 }
		options = slices.DeleteFunc(slices.Clone(options), func(v Candidate) bool { return !close(v.Bearing) })
		d["look_options"] = slices.DeleteFunc(b.directions(), func(v Direction) bool { return !close(float64(v.Angle)) })
	}
	d["options"] = slices.Clone(options)
	if len(options) == 0 {
		d["reason"] = "no_matching_viewpoint"
	}
	return d
}
