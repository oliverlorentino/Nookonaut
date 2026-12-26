package navigation

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

var cal = Calibration{Height: 58, Forward: 120, Pitch: 0, Angles: [3]float64{31, 0, -31}, Limit: 2000, Wheel: 48, Ticks: 900, VFOV: 53}

func TestThreeMeasurements(t *testing.T) {
	var g grid
	g.integrate(cal, Point{}, 0, [3]int{})
	if g.known != 25 || g.invalid != 3 {
		t.Fatal(g.known, g.invalid)
	}
	if v := g.options(Point{}); len(v) != 0 {
		t.Fatal(v)
	}
	g.integrate(cal, Point{}, 0, [3]int{0, 1000, 0})
	if g.cells[cell(Point{1.12, 0})] != 2 || g.cells[cell(Point{1.5, 0})] != 0 || g.cells[cell(Point{.50, 0})] != 1 {
		t.Fatal("incorrect free or occupied space")
	}
	c := cal
	c.Height = 176
	c.Pitch = 8.5
	var floor grid
	floor.integrate(c, Point{}, 0, [3]int{1190, 1190, 1190})
	if slices.Contains(floor.cells[:], 2) {
		t.Fatal("floor treated as a wall")
	}
}
func TestMapControlsDirection(t *testing.T) {
	for _, sign := range []int{-1, 1} {
		var g grid
		for i := -10; i < 35; i++ {
			for j := -14; j <= 14; j++ {
				g.cells[index(origin+sign*i, origin+j)] = 1
			}
		}
		choices := g.options(Point{})
		if len(choices) == 0 {
			t.Fatal("no route")
		}
		path, score := choices[0].path, choices[0].score
		if len(path) == 0 || float64(sign)*path[len(path)-1].X < .55 || score < 100 {
			t.Fatal(path, score)
		}
		for j := -14; j <= 14; j++ {
			g.cells[index(origin+sign*10, origin+j)] = 2
		}
		if blocked := g.options(Point{}); len(blocked) > 0 {
			t.Fatal("crossed wall", blocked)
		}
	}
}

type feed struct {
	commands []Command
	s        Status
}

func (f *feed) Exchange(_ context.Context, c Command) (Sample, error) {
	f.commands = append(f.commands, c)
	return Sample{Status: f.s}, nil
}
func initial() Status {
	return Status{Version: 1, Kind: "motion.status", Device: "NOOK-01", Session: 1, Generation: 1, State: "idle", Stopped: true, Time: 1500, Ticks: []int{0, 0}, MM: []int{1190, 1190, 1190}, At: []int{1500, 1500, 1500}, Duty: []float64{0, 0}, Bumper: []int{0, 0}}
}
func TestFailClosed(t *testing.T) {
	for _, bad := range []string{"invalid", "stale", "extra", "bumper", "rolling", "disconnect"} {
		t.Run(bad, func(t *testing.T) {
			f := &feed{s: initial()}
			switch bad {
			case "invalid":
				f.s.MM[0] = 0
			case "stale":
				f.s.At[1] = 1300
			case "extra":
				f.s.MM = make([]int, 97)
			case "bumper":
				f.s.Bumper[1] = 1
			case "rolling":
				f.s.Duty[0] = 1
			case "disconnect":
				f.s = Status{}
			}
			b, err := New(f, cal, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(b.Viewpoints()) != 0 {
				t.Fatal("unrequested motion")
			}
			b.Begin("动态补充任务范围")
			arg := json.RawMessage("{\"target_id\":\"V1\"}")
			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			b.Call(cancelled, "navigate_to", arg)
			b.Call(t.Context(), "navigate_to", json.RawMessage("{\"target_id\":\"V9\"}"))
			if len(f.commands) > 0 {
				t.Fatal("device accessed before approval")
			}
			r := b.Preflight(t.Context())
			b.Call(t.Context(), "navigate_to", arg)
			if r == nil || b.Ready() || len(b.Viewpoints()) != 0 || len(f.commands) != 1 || f.commands[0].Kind != "" {
				t.Fatal(r, f.commands)
			}
		})
	}
}
func TestSignedOdometryAndStaleTime(t *testing.T) {
	f := &feed{s: initial()}
	b, _ := New(f, cal, nil)
	if b.tick(t.Context(), Command{}) != nil {
		t.Fatal("initial sample")
	}
	f.s = initial()
	f.s.Time += 10
	f.s.Ticks[0] = -5
	f.s.Ticks[1] = 4
	f.s.Actual = -.00008
	if b.tick(t.Context(), Command{}) != nil || b.p.X >= 0 || b.path <= 0 {
		t.Fatal("lost signed ticks")
	}
	if b.tick(t.Context(), Command{}) == nil || b.confirmed {
		t.Fatal("repeated packet accepted")
	}
}

// Replay only the calibration and measurements, with no simulator linked.
// Check every grid delta and recompute every advertised route and its score.
func TestTraceReplay(t *testing.T) {
	file := os.Getenv("NOOK_REPLAY_TRACE")
	if file == "" {
		t.Skip("optional recorded navigation trace")
	}
	var c Calibration
	if json.Unmarshal([]byte(os.Getenv("NOOK_REPLAY_CALIBRATION")), &c) != nil || !c.Valid() {
		t.Fatal("calibration")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var g grid
	var pos Point
	n, plans := 0, 0
	var optionCounts []int
	views := map[string]Point{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		var e struct {
			Reading        []json.RawMessage
			Estimate       *struct{ P [3]float64 }
			Event          json.RawMessage
			Changes        []int
			Invalid, Known int
			Candidate      *Candidate
			Route          []Point
			Score          float64
			Replan         []Point
			Target         Point
			Budget         float64
		}
		if err := json.Unmarshal(s.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if e.Estimate != nil {
			pos = Point{e.Estimate.P[0], e.Estimate.P[1]}
		}
		if len(e.Reading) > 0 {
			var p [3]float64
			var mm []int
			if len(e.Reading) != 3 || json.Unmarshal(e.Reading[1], &p) != nil || json.Unmarshal(e.Reading[2], &mm) != nil || len(mm) != 3 {
				t.Fatal("measurement schema")
			}
			changes := g.integrate(c, Point{p[0], p[1]}, p[2], [3]int(mm))
			if !slices.Equal(changes, e.Changes) || g.invalid != e.Invalid {
				t.Fatal("grid mismatch", n)
			}
			n++
		}
		if len(e.Event) > 0 {
			var frame struct{ Frame int }
			if json.Unmarshal(e.Event, &frame) != nil {
				t.Fatal("frame")
			}
			views[fmt.Sprintf("F%d", frame.Frame)] = pos
			g.visited = append(g.visited, pos)
			// Audit all observation points, even if no get_map was requested.
			optionCounts = append(optionCounts, len(g.options(pos)))
		}
		if e.Replan != nil && (len(e.Replan) == 0 || e.Budget > 1.35 || !slices.Equal(g.routeTo(pos, e.Target, e.Budget), e.Replan)) {
			t.Fatal("replan")
		}
		if e.Candidate != nil {
			if e.Known != g.known {
				t.Fatal("cell count")
			}
			if _, id, ok := strings.Cut(e.Candidate.ID, "-R"); ok {
				dst, exists := views[id]
				if !exists || len(e.Route) == 0 || !slices.Equal(g.routeTo(pos, dst, 1.35), e.Route) {
					t.Fatal("revisit")
				}
			} else if !slices.ContainsFunc(g.options(pos), func(o option) bool { return slices.Equal(o.path, e.Route) && math.Abs(o.score-e.Score) < 1e-6 }) {
				t.Fatal("route mismatch", e.Candidate, e.Route)
			}
			plans++
		}
	}
	if err := s.Err(); err != nil || n == 0 {
		t.Fatal(err, n, plans)
	}
	t.Logf("reproduced %d measurements and %d offers", n, plans)
	t.Logf("options per frame %v", optionCounts)
}

// A room with multiple reachable directions. No pixels or task labels enter
// the controller. Map inspection must not call a single actuator.
func TestOptionalTargetsExpireWithObservation(t *testing.T) {
	f := &feed{s: initial()}
	b, err := New(f, cal, nil)
	if err != nil || b.Preflight(t.Context()) != nil {
		t.Fatal("startup", err)
	}
	for x := -24; x <= 24; x++ {
		for y := -24; y <= 24; y++ {
			b.g.cells[index(origin+x, origin+y)] = 1
		}
	}
	b.Frame("F1", 1)
	if len(b.Viewpoints()) != 0 {
		t.Fatal("unsolicited choices")
	}
	if r := b.Call(t.Context(), "get_map", json.RawMessage("{}")); r.Status != "ok" {
		t.Fatal(r)
	}
	choices := b.Viewpoints()
	if len(choices) < 2 || choices[0].ID == choices[1].ID {
		t.Fatal(choices)
	}
	id := choices[1].ID
	b.Frame("F2", 2)
	arg, _ := json.Marshal(map[string]string{"target_id": id})
	r := b.Call(t.Context(), "navigate_to", arg)
	if r.Motion || r.Status != "denied" || len(f.commands) != 1 {
		t.Fatal(r, f.commands)
	}
}
func TestRejectedRequestsHaveNoFallback(t *testing.T) {
	f := &feed{s: initial()}
	b, _ := New(f, cal, nil)
	if b.Preflight(t.Context()) != nil {
		t.Fatal("startup")
	}
	b.Frame("F1", 1)
	for _, tc := range []struct{ name, raw string }{
		{"rotate", `{"angle_deg":35,"observation_id":"F0"}`},
		{"rotate", `{"angle_deg":181,"observation_id":"F1"}`},
		{"move_distance", `{"distance_m":0.4,"observation_id":"F1"}`},
		{"move_distance", `{"distance_m":-0.1,"observation_id":"F1"}`},
		{"navigate_to", `{"target_id":"kitchen"}`},
	} {
		r := b.Call(t.Context(), tc.name, json.RawMessage(tc.raw))
		if r.Motion || r.Status != "denied" || !r.Stopped || !b.Ready() || len(f.commands) != 1 {
			t.Fatal(tc, r, f.commands)
		}
	}
}
