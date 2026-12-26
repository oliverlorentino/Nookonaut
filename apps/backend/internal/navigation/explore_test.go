package navigation

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func onFloor(t *testing.T) (*Controller, *feed) {
	t.Helper()
	c := cal
	c.Forward = 55
	c.Height = 176
	c.Pitch = 8.5
	f := &feed{s: initial()}
	b, err := New(f, c, nil)
	if err != nil || b.Preflight(t.Context()) != nil {
		t.Fatal(err)
	}
	b.Frame("F1", 1)
	return b, f
}

func TestChoicesBoundToExposure(t *testing.T) {
	b, f := onFloor(t)
	initial := b.Choices(true)
	if len(initial.Targets) != 0 || len(initial.Looks) == 0 || len(initial.Probes) != 1 || initial.Probes[0].Verified != .07 || len(b.Choices(false).Probes) > 0 {
		t.Fatal(initial)
	}
	b.Frame("F2", 2)
	for _, args := range []struct{ name, arg string }{
		{"probe", `{"direction_id":"F1-P1"}`},
		{"look_at", `{"direction_id":"F1-S1"}`},
		{"probe", `{"direction_id":"F2-S1"}`},
		{"navigate_to", `{"target_id":"F2-V1"}`},
	} {
		if got := b.Call(t.Context(), args.name, json.RawMessage(args.arg)); got.Status != "denied" || got.Motion {
			t.Fatal(got)
		}
	}
	if len(f.commands) != 1 {
		t.Fatal("denial issued a command")
	}
	b.g.cells[cell(Point{-.2, 0})] = 2
	if len(b.Choices(true).Looks) > 0 {
		t.Fatal("turn through known rear obstacle")
	}
}

func TestRevisitAndImageBearing(t *testing.T) {
	b, f := onFloor(t)
	for i := range b.g.cells {
		if metres(i).length() < 1.2 {
			b.g.cells[i] = 1
		}
	}
	b.p.X = .3
	b.Frame("F2", 2)
	d := b.query(request{Visit: "F1"})
	opts := d["options"].([]Candidate)
	if len(opts) != 1 || opts[0].Distance != .3 || math.Abs(opts[0].Bearing) != 180 || len(f.commands) != 1 {
		t.Fatal(d)
	}
	x := .1
	if b.query(request{ImageX: &x})["bearing_deg"].(float64) <= 0 {
		t.Fatal("left pixel")
	}
	x = .9
	if b.query(request{ImageX: &x})["bearing_deg"].(float64) >= 0 {
		t.Fatal("right pixel")
	}
	b.Frame("F3", 3)
	got := b.Call(t.Context(), "navigate_to", json.RawMessage(`{"target_id":"F2-RF1"}`))
	if got.Status != "denied" || len(f.commands) != 1 {
		t.Fatal(got)
	}
}

func TestRepeatedTurnAndProgressReset(t *testing.T) {
	b, _ := onFloor(t)
	for i, yaw := range []float64{90, 0, 90} {
		b.heading = yaw * rad
		b.Frame([]string{"F2", "F3", "F4"}[i], i+2)
	}
	c := b.Choices(true)
	if c.Repeats != 2 || slices.ContainsFunc(c.Looks, func(d Direction) bool { return d.Angle == -90 }) {
		t.Fatal(c)
	}
	if v := b.Call(t.Context(), "look_at", json.RawMessage(`{"direction_id":"F4-S11"}`)); v.Status != "denied" {
		t.Fatal(v)
	}
	b.p.X = .08
	b.Frame("F5", 5)
	if b.repeats != 0 {
		t.Fatal("forward progress ignored")
	}
}

func TestRerouteSameEndpointAndBudget(t *testing.T) {
	var g grid
	for x := -30; x < 30; x++ {
		for y := -23; y < 23; y++ {
			g.cells[index(origin+x, origin+y)] = 1
		}
	}
	src, dst := Point{-.6, 0}, Point{.6, 0}
	// Unknown strip across the direct path with space to go around the end.
	for y := -2; y <= 2; y++ {
		g.cells[index(origin, origin+y)] = 0
	}
	path := g.routeTo(src, dst, 1.35)
	if len(path) < 2 || path[len(path)-1] != dst {
		t.Fatal(path)
	}
	if len(g.routeTo(src, dst, 1.20)) != 0 {
		t.Fatal("accepted detour over budget")
	}
	wall, _ := g.clearance()
	for _, p := range path {
		if !clearLine(wall, src, p) {
			t.Fatal("crossed unknown space")
		}
		src = p
	}
	line := make([]float64, side*side)
	line[cell(Point{})] = 1
	line[cell(Point{.05, .05})] = 1
	if clearLine(line, Point{}, Point{.05, .05}) {
		t.Fatal("cut diagonal corner")
	}
}

// On cancellation the motor stream must actually receive an independent
// stop packet. An expired movement context cannot authorize another tick.
type interruptDevice struct {
	s        Status
	cancel   context.CancelFunc
	commands []string
	lost     bool
}

func (f *interruptDevice) Exchange(ctx context.Context, c Command) (Sample, error) {
	if err := ctx.Err(); err != nil {
		return Sample{}, err
	}
	f.commands = append(f.commands, c.Kind)
	f.s.Time += 10
	f.s.At = []int{f.s.Time, f.s.Time, f.s.Time}
	switch c.Kind {
	case "motion.set_velocity":
		f.s.State = "moving"
		f.s.Stopped = false
		f.s.Operation, f.s.Lease, f.s.Seq = c.Operation, c.Lease, c.Seq
		f.cancel()
	case "motion.stop":
		if f.lost {
			return Sample{}, context.DeadlineExceeded
		}
		f.s.State = "idle"
		f.s.Stopped = true
		f.s.Generation++
	}
	return Sample{Status: f.s}, nil
}
func TestCancelWithdrawsVelocityAndVerifiesStop(t *testing.T) {
	for _, lost := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		f := &interruptDevice{s: initial(), cancel: cancel, lost: lost}
		b, _ := New(f, cal, nil)
		if b.Preflight(ctx) != nil {
			t.Fatal("preflight")
		}
		b.Frame("F1", 1)
		v := b.Call(ctx, "look_at", json.RawMessage(`{"direction_id":"F1-S3"}`))
		cancel()
		if v.Stopped || b.Quiesce(t.Context()) == lost {
			t.Fatal(v, lost)
		}
		if len(f.commands) < 3 || f.commands[2] != "motion.stop" || slices.Contains(f.commands[2:], "motion.set_velocity") {
			t.Fatal(f.commands)
		}
		b.NextTurn()
		if b.Ready() == lost || b.frame != "" || len(b.Choices(true).Targets) > 0 {
			t.Fatal("invalid restart")
		}
	}
}
