package navigation

import (
	"context"

	"errors"
	"fmt"
	"math"
)

// A Device cannot propose routes or return the true pose. Gyro is the
// integrated yaw delta for the sample interval, in radians.
type Device interface {
	Exchange(context.Context, Command) (Sample, error)
}
type Command struct {
	Version    int      `json:"version,omitempty"`
	Kind       string   `json:"type,omitempty"`
	Device     string   `json:"device_id,omitempty"`
	Session    int      `json:"session_id,omitempty"`
	Generation int      `json:"generation,omitempty"`
	Lease      int      `json:"lease_id,omitempty"`
	Operation  int      `json:"operation_id,omitempty"`
	Seq        int      `json:"seq,omitempty"`
	Issued     int      `json:"issued_at_device_ms,omitempty"`
	TTL        int      `json:"ttl_ms,omitempty"`
	Linear     *float64 `json:"linear_mps,omitempty"`
	Angular    *float64 `json:"angular_radps,omitempty"`
}
type Sample struct {
	Gyro   float64 `json:"gyro_rad"`
	Status Status  `json:"status"`
}
type Status struct {
	Version    int       `json:"version"`
	Kind       string    `json:"type"`
	Device     string    `json:"device_id"`
	Session    int       `json:"session_id"`
	Generation int       `json:"generation"`
	Lease      int       `json:"lease_id"`
	Operation  int       `json:"operation_id"`
	Seq        int       `json:"seq"`
	Time       int       `json:"device_ms"`
	State      string    `json:"state"`
	Reason     string    `json:"reason"`
	Inhibit    string    `json:"inhibit"`
	Stopped    bool      `json:"stop_confirmed"`
	StopTime   int       `json:"stopped_at_ms"`
	Ticks      []int     `json:"ticks"`
	Velocity   []float64 `json:"velocity_mps"`
	Duty       []float64 `json:"duty"`
	Actual     float64   `json:"actual_m"`
	Yaw        float64   `json:"yaw_rad"`
	MM         []int     `json:"range_mm"`
	At         []int     `json:"range_at_ms"`
	Bumper     []int     `json:"bumper"`
}

func (s Status) stopped() bool {
	return s.Stopped && len(s.Duty) == 2 && s.Duty[0] == 0 && s.Duty[1] == 0 && s.State != "moving" && s.State != "stopping"
}
func (s Status) valid(prev Status) bool {
	if s.Version != 1 || s.Kind != "motion.status" || s.Device == "" || s.Session <= 0 || s.Generation <= 0 || s.Time <= 0 || len(s.Ticks) != 2 || len(s.MM) != 3 || len(s.At) != 3 || len(s.Duty) != 2 || len(s.Bumper) != 2 || math.Abs(s.Actual) > .5 {
		return false
	}
	if prev.Time > 0 && (s.Time <= prev.Time || s.Time-prev.Time > 150 || s.Device != prev.Device || s.Session != prev.Session || s.Generation < prev.Generation) {
		return false
	}
	for k, t := range s.At {
		if t <= 0 || t > s.Time || t < s.Time-150 || prev.Time > 0 && t < prev.At[k] {
			return false
		}
	}
	return true
}
func (s Status) veto(limit int) error {
	if s.Inhibit != "" {
		return errors.New(s.Inhibit)
	}
	if s.State == "locked" {
		return errors.New(s.Reason)
	}
	for _, v := range s.Bumper {
		if v != 0 {
			return errors.New("bumper")
		}
	}
	for _, d := range s.MM {
		if d <= 0 || d > limit {
			return errors.New("range_invalid")
		}
	}
	return nil
}

type Trace func(any)
type entry map[string]any

type Controller struct {
	views         []exposure
	repeats       int
	deadlineMS    int
	dev           Device
	c             Calibration
	frame         string
	trace         Trace
	g             grid
	p             Point
	heading, path float64
	s             Status
	seq, op, n    int
	routes        map[string][]Point
	route         []Point
	offers        []Candidate

	finish    string
	confirmed bool
}

func New(dev Device, c Calibration, trace Trace) (*Controller, error) {
	if !c.Valid() || dev == nil {
		return nil, errors.New("invalid navigation setup")
	}
	if trace == nil {
		trace = func(any) {}
	}
	return &Controller{dev: dev, c: c, trace: trace}, nil
}
func (b *Controller) Pose() [3]float64 { return [3]float64{b.p.X, b.p.Y, b.heading} }
func (b *Controller) stamp() {
	b.trace(entry{"estimate": entry{"t": b.s.Time, "p": b.Pose(), "d": b.path}})
}
func (b *Controller) tick(ctx context.Context, cmd Command) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.confirmed = false
	data, err := b.dev.Exchange(ctx, cmd)
	if err != nil {
		return errors.New("unconfirmed")
	}
	prev, s := b.s, data.Status
	if !s.valid(prev) || math.IsNaN(data.Gyro) || math.Abs(data.Gyro) > .5 {
		return errors.New("bad_sample")
	}
	if prev.Time > 0 {
		delta := float64(s.Ticks[0]-prev.Ticks[0]) + float64(s.Ticks[1]-prev.Ticks[1])
		ds := delta * math.Pi * float64(b.c.Wheel) / 2000 / float64(b.c.Ticks)
		if math.Abs(ds) > .002*float64(s.Time-prev.Time) {
			return errors.New("bad_ticks")
		}
		b.p = b.p.add(polar(b.heading + data.Gyro/2).mul(ds))
		b.path += math.Abs(ds)
		b.heading += data.Gyro
	} else {
		b.seq = s.Seq
		b.op = s.Operation
	}
	b.s = s
	b.confirmed = s.stopped()
	if prev.Time == 0 || s.Time%100 == 0 {
		b.stamp()
	}
	var fresh [3]int
	newRange := false
	for k, v := range s.At {
		if prev.Time == 0 || prev.At[k] != v {
			fresh[k] = s.MM[k]
			newRange = true
		} else {
			fresh[k] = -1
		}
	}
	if newRange {
		changes := b.g.integrate(b.c, b.p, b.heading, fresh)
		b.trace(entry{"reading": []any{s.Time, b.Pose(), fresh}, "changes": changes, "invalid": b.g.invalid})
	}
	return nil
}

// A last encoder edge can invalidate the firmware quiet timer exactly
// when a fresh segment arrives. Detect only an explicitly unaccepted
// first packet. No replay or new velocity command is allowed.
var errUnstarted = errors.New("start_not_accepted")

func lateEdge(prev, s Status) bool {
	return prev.stopped() && s.State == "idle" && !s.Stopped && s.Generation == prev.Generation && s.Seq == prev.Seq && s.Operation == prev.Operation && s.Lease == prev.Lease && s.Duty[0] == 0 && s.Duty[1] == 0 &&
		(s.Ticks[0] != prev.Ticks[0] || s.Ticks[1] != prev.Ticks[1])
}
func (b *Controller) segment(ctx context.Context, distance, angle float64) error {
	if distance < 0 || distance > .14 || math.Abs(angle) > 1.55 || (distance == 0) == (angle == 0) {
		return errors.New("bad_segment")
	}
	if angle != 0 && !b.canTurn() {
		return errors.New("turn_clearance")
	}
	if !b.confirmed || b.s.State != "idle" {
		return errors.New("unconfirmed")
	}
	if err := b.s.veto(b.c.Limit); err != nil {
		return err
	}
	start := b.heading
	b.op++
	v, w := .09, 0.
	if angle != 0 {
		v, w = 0, math.Copysign(1.10, angle)
	}
	var fault error
	reached := false
	for i := 0; i < 188; i++ {
		var cmd Command
		if b.deadlineMS != 0 && b.s.Time >= b.deadlineMS {
			fault = errors.New("motion_deadline")
			break
		}
		if i%10 == 0 {
			b.seq++
			cmd = Command{Version: 1, Kind: "motion.set_velocity", Device: b.s.Device, Session: b.s.Session, Generation: b.s.Generation, Lease: b.op, Operation: b.op, Seq: b.seq, Issued: b.s.Time, TTL: 200, Linear: &v, Angular: &w}
		}
		prev := b.s
		if err := b.tick(ctx, cmd); err != nil {
			return err
		}
		if fault = b.s.veto(b.c.Limit); fault != nil {
			break
		}
		if b.s.State != "moving" || b.s.Operation != b.op || b.s.Generation != prev.Generation || b.s.Seq != b.seq || b.s.Lease != b.op {
			fault = errors.New("motion_rejected")
			if i == 0 && lateEdge(prev, b.s) {
				fault = errUnstarted
				b.trace(entry{"not_started": b.s, "requested": b.op})
			}
			break
		}
		if distance > 0 && b.s.Actual >= distance-.009 || angle != 0 && (b.heading-start)*math.Copysign(1, angle) >= max(.012, math.Abs(angle)-.077) {
			reached = true
			break
		}
	}
	if err := b.tick(ctx, Command{Kind: "motion.stop"}); err != nil {
		return err
	}
	// A late encoder edge may reset the firmware's quiet timer just
	// after its first idle report. Require consecutive quiet samples.
	quiet, required := 0, 10
	// Casters can settle late after a turn. Allow a second firmware
	// quiet interval before the next lease, never resend a rejected one.
	if angle != 0 {
		required = 20
	}
	for i := 0; i < 160 && quiet < required; i++ {
		if err := b.tick(ctx, Command{}); err != nil {
			return err
		}
		if b.confirmed {
			quiet++
		} else {
			quiet = 0
		}
	}
	if quiet < required {
		b.confirmed = false
	}
	b.trace(entry{"motor": struct {
		Status
		AtMS      int     `json:"at"`
		M         float64 `json:"m"`
		Rad       float64 `json:"rad"`
		GyroDelta float64 `json:"gyro"`
	}{b.s, b.s.Time, distance, angle, b.heading - start}})
	if !b.confirmed {
		return errors.New("unconfirmed")
	}
	if err := b.s.veto(b.c.Limit); err != nil {
		return err
	}
	if fault != nil {
		return fault
	}
	if !reached || b.s.State != "idle" || b.s.Operation != b.op {
		return errors.New("progress")
	}
	return nil
}
func (b *Controller) face(ctx context.Context, h float64) error {
	for range 5 {
		d := math.Remainder(h-b.heading, 2*math.Pi)
		if math.Abs(d) < .055 {
			return nil
		}
		if err := b.segment(ctx, 0, max(-1.44, min(1.44, d))); err != nil {
			return err
		}
	}
	return errors.New("heading")
}
func routeClear(wall []float64, at Point, route []Point) bool {
	for _, dst := range route {
		if !clearLine(wall, at, dst) {
			return false
		}
		at = dst
	}
	return true
}
func (b *Controller) follow(ctx context.Context, start float64) (bool, error) {
	for k, dst := range b.route {
		for i := 0; ; i++ {
			if i >= 55 {
				return false, errors.New("progress")
			}
			v := dst.delta(b.p)
			dist := v.length()
			if dist < .043 {
				break
			}
			wall, _ := b.g.clearance()
			if !routeClear(wall, b.p, b.route[k:]) {
				return true, nil
			}
			if err := b.face(ctx, math.Atan2(v.Y, v.X)); err != nil {
				return false, err
			}
			d := min(b.s.MM[0], b.s.MM[1], b.s.MM[2])
			if d < 345 {
				return false, errors.New("clearance")
			}
			available := float64(d-410) * .001
			if available < .04 {
				return true, nil
			}
			step := min(.128, dist, available, 1.35-(b.path-start))
			if step < .035 {
				return true, nil
			}
			wall, _ = b.g.clearance()
			if !routeClear(wall, b.p, b.route[k:]) || !clearLine(wall, b.p, b.p.add(polar(b.heading).mul(step))) {
				return true, nil
			}
			if err := b.segment(ctx, step, 0); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

func (b *Controller) Ready() bool        { return b.finish == "" }
func (b *Controller) Begin(scope string) { /* Local coordinates have no named rooms. */ }
func (b *Controller) Stop() {
	if b.Ready() {
		b.end("stopped")
	}
}
func (b *Controller) end(reason string) {
	b.finish = reason
	b.offers, b.routes = nil, nil
	b.trace(entry{"finish": reason})
}
func (b *Controller) Place() string {
	if b.n == 0 {
		return "起点"
	}
	return fmt.Sprintf("观察点%d", b.n)
}

// Preflight is performed before arming the motion guard. In lockstep
// mode the clock is frozen between exchanges. Never arm on stale data.
func (b *Controller) Preflight(ctx context.Context) error {
	if !b.Ready() || ctx.Err() != nil {
		return errors.New("unavailable")
	}
	if b.s.Time == 0 {
		if err := b.tick(ctx, Command{}); err != nil {
			b.end(err.Error())
			return err
		}
	}
	if !b.confirmed || b.s.State != "idle" {
		b.end("unconfirmed")
		return errors.New("unconfirmed")
	}
	if err := b.s.veto(b.c.Limit); err != nil {
		b.end(err.Error())
		return err
	}
	return nil
}

// A retry can change the path once. The selected endpoint, budget and
// elapsed time are fixed across both attempts.
func (b *Controller) navigate(ctx context.Context, start float64) (bool, error) {
	dst := b.route[len(b.route)-1]
	partial, err := b.follow(ctx, start)
	if err != nil || !partial || !b.confirmed || b.s.veto(b.c.Limit) != nil || ctx.Err() != nil {
		return partial, err
	}
	next := b.g.routeTo(b.p, dst, 1.35-(b.path-start))
	if len(next) == 0 || len(next) == 1 && len(b.route) == 1 {
		return true, nil
	}
	b.route = next
	b.stamp()
	b.trace(entry{"replan": next, "target": dst, "budget": 1.35 - (b.path - start), "t": b.s.Time})
	return b.follow(ctx, start)
}

// Quiesce runs on the single owner of the lockstep transport. Cancellation
// withdraws velocity immediately, but must not cancel the stop itself.
func (b *Controller) Quiesce(ctx context.Context) bool {
	if b.confirmed || (b.s.Time == 0 && b.Ready()) {
		return true
	}
	if err := b.tick(ctx, Command{Kind: "motion.stop"}); err != nil {
		b.end("stop_unconfirmed")
		return false
	}
	quiet := 0
	for i := 0; i < 160; i++ {
		if err := b.tick(ctx, Command{}); err != nil {
			break
		}
		if b.confirmed {
			quiet++
		} else {
			quiet = 0
		}
		if quiet >= 10 {
			b.stamp()
			b.trace(entry{"emergency_stop": b.s})
			return true
		}
	}
	b.confirmed = false
	b.end("stop_unconfirmed")
	return false
}

// Do not let an old observation or an old command survive a turn boundary.
// Only odometry and the measured grid live with the connected virtual base.
func (b *Controller) NextTurn() {
	b.frame = ""
	b.offers, b.routes, b.route, b.views, b.g.visited = nil, nil, nil, nil, nil
	b.repeats = 0
	if b.confirmed && b.s.State == "idle" && (b.finish == "stopped" || b.finish == context.Canceled.Error()) {
		b.finish = ""
	}
}
