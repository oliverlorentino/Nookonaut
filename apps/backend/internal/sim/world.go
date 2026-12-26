// Package sim is an isolated grid simulator. It has no transport to a chassis.
// Cells are pre-inflated for the vehicle footprint and emergency stopping margin.
package sim

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
	"math"
	"slices"
	"strings"
)

type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}
type Scene struct {
	Facing *int `json:"facing_deg,omitempty"`
	Point
	Area    string `json:"area,omitempty"`
	Hint    string `json:"hint"`
	Visible string `json:"visible"`
}
type Scenario struct {
	Grid   []string `json:"grid"`
	Origin Point    `json:"origin"`
	Cell   float64  `json:"cell_m"`
	Views  []Scene  `json:"views"`
}
type Candidate = navigation.Candidate
type Result = navigation.Result
type World struct {
	Scenario
	Position   Point
	Yaw        float64
	Revision   int
	Locked     bool
	Visited    map[string]bool
	targets    map[string]Point
	scope      string
	issued     map[string]bool
	lastSensor string
	seq        int
	// Inject a changed environment between two cells for repeatable tests.
	BeforeStep func(*World)
	// Optional host simulation. An unconfirmed step must never advance the cell.
	Drive func(ctx context.Context, turnDeg, metres float64) (actual float64, stopped bool, fault string)
}

func New(s Scenario) (*World, error) {
	s.Grid = slices.Clone(s.Grid)
	s.Views = slices.Clone(s.Views)
	w := &World{issued: map[string]bool{}, Scenario: s, Position: s.Origin, Revision: 1, Visited: map[string]bool{}, targets: map[string]Point{}}
	if !(s.Cell >= .01 && s.Cell <= 1) || len(s.Grid) > 256 || len(s.Views) > 256 || !w.free(s.Origin) {
		return nil, errors.New("invalid scenario")
	}
	for _, row := range s.Grid {
		if len(row) != len(s.Grid[0]) || len(row) > 256 || strings.Trim(row, ".#?X") != "" {
			return nil, errors.New("invalid grid")
		}
	}
	for _, v := range s.Views {
		if v.Facing != nil && (*v.Facing < 0 || *v.Facing >= 360 || *v.Facing%90 != 0) {
			return nil, errors.New("invalid station heading")
		}
		if !w.free(v.Point) {
			return nil, errors.New("view must be on free floor")
		}
	}
	return w, nil
}
func (w *World) free(p Point) bool {
	return p.Y >= 0 && p.Y < len(w.Grid) && p.X >= 0 && p.X < len(w.Grid[p.Y]) && w.Grid[p.Y][p.X] == '.'
}
func (w *World) Ready() bool { return !w.Locked && w.free(w.Position) }
func (w *World) Block(p Point) {
	if !w.free(p) {
		return
	}
	row := []byte(w.Grid[p.Y])
	row[p.X] = '#'
	w.Grid[p.Y] = string(row)
	w.invalidate()
}
func (w *World) invalidate() {
	w.Revision++
	w.lastSensor = ""
	clear(w.targets)
	clear(w.issued)
}
func (w *World) Stop() { w.Locked = true; w.invalidate() }

// Begin invalidates old action handles even if the base never moved.
func (w *World) Begin(scope string) {
	w.scope = scope
	w.invalidate()
}
func (w *World) Observe() string {
	for i, v := range w.Views {
		if v.Point == w.Position {
			w.Visited[fmt.Sprint(i)] = true
			return v.Visible
		}
	}
	return "此观察点没有可辨认目标"
}

type node struct {
	p              Point
	cost, priority int
}
type queue []node

func (q queue) Len() int           { return len(q) }
func (q queue) Less(i, j int) bool { return q[i].priority < q[j].priority }
func (q queue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)        { *q = append(*q, x.(node)) }
func (q *queue) Pop() any          { x := (*q)[len(*q)-1]; *q = (*q)[:len(*q)-1]; return x }

var dirs = []Point{{1, 0}, {0, -1}, {-1, 0}, {0, 1}}

// A* over confirmed free cells only. Never infer traversability from an image.
func (w *World) Path(to Point) ([]Point, bool) {
	if !w.Ready() || !w.free(to) {
		return nil, false
	}
	q := &queue{{w.Position, 0, 0}}
	costs := map[Point]int{w.Position: 0}
	from := map[Point]Point{}
	for q.Len() > 0 {
		n := heap.Pop(q).(node)
		if n.cost != costs[n.p] {
			continue
		}
		if n.p == to {
			var path []Point
			for at := to; at != w.Position; at = from[at] {
				path = append(path, at)
			}
			slices.Reverse(path)
			return path, true
		}
		for _, d := range dirs {
			next := Point{n.p.X + d.X, n.p.Y + d.Y}
			if !w.free(next) {
				continue
			}
			if c, ok := costs[next]; ok && c <= n.cost+1 {
				continue
			}
			costs[next] = n.cost + 1
			from[next] = n.p
			h := int(math.Abs(float64(to.X-next.X)) + math.Abs(float64(to.Y-next.Y)))
			heap.Push(q, node{next, n.cost + 1, n.cost + 1 + h})
		}
	}
	return nil, false
}

func (w *World) choices(ids []string) []Candidate {
	var choices []Candidate
	for i, v := range w.Views {
		key := fmt.Sprintf("B%d-%d", w.Revision, i)
		if (w.scope != "" && w.scope != v.Area) || w.Visited[fmt.Sprint(i)] || ids != nil && (!w.issued[key] || !slices.Contains(ids, key)) {
			continue
		}
		path, ok := w.Path(v.Point)
		if !ok {
			continue
		}
		if ids != nil {
			key = fmt.Sprintf("V%d-%d", w.Revision, i)
			w.targets[key] = v.Point
		} else {
			w.issued[key] = true
		}
		choices = append(choices, Candidate{ID: key, Hint: v.Hint, Distance: float64(len(path)) * w.Cell})
	}
	return choices
}

// Viewpoints combines the two read-only discovery steps. The candidate list
// contains public place names, never Scene.Visible or hidden object positions.
func (w *World) Viewpoints() []Candidate {

	frontiers := w.choices(nil)
	ids := make([]string, 0, len(frontiers))
	for _, v := range frontiers {
		ids = append(ids, v.ID)
	}
	return w.choices(ids)
}
func (w *World) Place() string {

	for _, v := range w.Views {
		if v.Point == w.Position {
			return v.Hint
		}
	}
	return ""
}
func (w *World) Call(ctx context.Context, name string, args json.RawMessage) Result {
	var a struct {
		IDs      []string `json:"frontier_ids"`
		Target   string   `json:"target_id"`
		Distance float64  `json:"distance_m"`
		Angle    float64  `json:"angle_deg"`
		Ref      string   `json:"observation_id"`
	}
	deny := func(reason string) Result { return Result{Status: "denied", Stopped: true, Reason: reason} }
	if err := json.Unmarshal(args, &a); err != nil {
		return deny("bad_input")
	}
	ok := func(data any) Result { return Result{Status: "ok", Data: data, Stopped: true} }
	if ctx.Err() != nil {
		return deny("cancelled")
	}

	switch name {
	case "get_pose":
		return ok(map[string]any{"cell": w.Position, "yaw_deg": w.Yaw, "revision": w.Revision, "cell_m": w.Cell})
	case "get_map":
		return ok(map[string]any{"grid": slices.Clone(w.Grid), "revision": w.Revision, "cell_m": w.Cell, "origin": w.Origin})
	case "get_obstacles":
		w.seq++
		w.lastSensor = fmt.Sprintf("S%d-%d", w.Revision, w.seq)
		var clearance [4]float64
		for i, d := range dirs {
			at := w.Position
			for {
				at = Point{at.X + d.X, at.Y + d.Y}
				if !w.free(at) {
					break
				}
				clearance[i] += w.Cell
			}
		}
		return ok(map[string]any{"observation_id": w.lastSensor, "east_north_west_south_m": clearance})
	case "find_frontiers":
		return ok(w.choices(nil))
	case "find_viewpoint":
		if len(a.IDs) == 0 {
			return deny("missing_frontiers")
		}
		return ok(w.choices(a.IDs))
	case "get_exploration_progress":
		return ok(map[string]int{"visited": len(w.Visited), "unresolved": len(w.Views) - len(w.Visited)})
	}
	if !w.Ready() {
		return deny("locked")
	}
	var path []Point
	switch name {
	case "navigate_to", "return_to_origin":
		to, valid := w.targets[a.Target]
		if name == "return_to_origin" {
			to = w.Origin
			valid = true
		}
		if !valid {
			return deny("stale_target")
		}
		var found bool
		path, found = w.Path(to)
		if !found {
			return deny("no_route")
		}
	case "move_distance", "rotate":
		if w.scope != "" && name == "move_distance" {
			return deny("scoped_viewpoints_only")
		}
		if a.Ref == "" || a.Ref != w.lastSensor {
			return deny("stale_sensor")
		}
		if name == "rotate" {
			if a.Angle == 0 || math.Abs(a.Angle) > 180 {
				return deny("angle")
			}
			if w.Drive != nil {
				if _, stopped, fault := w.Drive(ctx, a.Angle, 0); fault != "" || !stopped {
					w.Stop()
					return Result{Status: "blocked", Motion: true, Stopped: stopped, Reason: fault}
				}
			}
			w.Yaw = math.Mod(w.Yaw+a.Angle+360, 360)
			w.invalidate()
			return Result{Status: "ok", Motion: true, Stopped: true, Data: map[string]float64{"actual_deg": a.Angle}}
		}
		if a.Distance <= 0 || a.Distance > .30 || math.Mod(w.Yaw, 90) != 0 {
			return deny("outside_grid_limits")
		}
		n := int(math.Round(a.Distance / w.Cell))
		if n < 1 || math.Abs(float64(n)*w.Cell-a.Distance) > 1e-6 {
			return deny("off_grid")
		}
		dir := dirs[int(w.Yaw/90)]
		for i := 1; i <= n; i++ {
			p := Point{w.Position.X + i*dir.X, w.Position.Y + i*dir.Y}
			if !w.free(p) {
				return deny("no_clearance")
			}
			path = append(path, p)
		}
	default:
		return deny("unknown_tool")
	}
	rev := w.Revision
	result := Result{Status: "ok", Stopped: true, Motion: true}
	for _, p := range path {
		if w.BeforeStep != nil {
			w.BeforeStep(w)
		}
		if ctx.Err() != nil || !w.free(p) || w.Locked || w.Revision != rev {
			w.Stop()
			result.Status = "blocked"
			result.Reason = "route_changed"
			return result
		}
		yaw := math.Mod(math.Atan2(float64(w.Position.Y-p.Y), float64(p.X-w.Position.X))*180/math.Pi+360, 360)
		actual := w.Cell
		if w.Drive != nil {
			var fault string
			actual, result.Stopped, fault = w.Drive(ctx, math.Remainder(yaw-w.Yaw, 360), w.Cell)
			if math.IsNaN(actual) || math.IsInf(actual, 0) {
				actual, result.Stopped, fault = 0, false, "invalid_feedback"
			}
			if fault != "" || !result.Stopped || math.Abs(actual-w.Cell) > .005 {
				w.Stop()
				result.Status, result.Reason = "blocked", fault
				result.Actual += actual
				return result
			}
		}
		w.Yaw = yaw
		w.Position = p
		result.Actual += actual
	}
	if name == "navigate_to" {
		for _, v := range w.Views {
			if v.Point != w.Position || v.Facing == nil {
				continue
			}
			yaw := float64(*v.Facing)
			if w.Drive != nil && yaw != w.Yaw {
				_, stopped, fault := w.Drive(ctx, math.Remainder(yaw-w.Yaw, 360), 0)
				if !stopped || fault != "" {
					w.Stop()
					result.Status, result.Stopped, result.Reason = "blocked", stopped, fault
					return result
				}
			}
			w.Yaw = yaw
			break
		}
	}
	w.invalidate()
	result.Data = w.Position
	return result
}
