package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

func room(t *testing.T) *World {
	t.Helper()
	w, err := New(Scenario{Grid: []string{"...X?", ".#...", "..." + "##"}, Cell: .1, Views: []Scene{{Point: Point{2, 0}, Area: "厅", Visible: "灯"}, {Point: Point{4, 1}, Area: "卧室", Visible: "床"}}})
	if err != nil {
		t.Fatal(err)
	}
	return w
}
func call(t *testing.T, w *World, name, args string) Result {
	t.Helper()
	return w.Call(t.Context(), name, json.RawMessage(args))
}
func TestRouteAvoidsUnknownAndBlockedCells(t *testing.T) {
	w := room(t)
	for _, goal := range []Point{{-1, 0}, {1, 1}, {3, 0}, {4, 0}, {2, 5}} {
		if _, ok := w.Path(goal); ok {
			t.Fatal(goal)
		}
	}
	path, ok := w.Path(Point{4, 1})
	if !ok || len(path) != 5 {
		t.Fatal(path)
	}
	w.Block(Point{1, 0})
	path, ok = w.Path(Point{4, 1})
	if !ok || len(path) != 7 {
		t.Fatal(path)
	}
	w.Block(Point{2, 1})
	if _, ok = w.Path(Point{4, 1}); ok {
		t.Fatal("walked through wall")
	}
}
func TestScopedExplorationAndStaleCandidates(t *testing.T) {
	w := room(t)
	w.Begin("厅")
	if len(call(t, w, "find_viewpoint", `{"frontier_ids":["B2-0"]}`).Data.([]Candidate)) > 0 {
		t.Fatal("unissued")
	}
	visible := call(t, w, "find_frontiers", "{}").Data.([]Candidate)
	if len(visible) != 1 {
		t.Fatal(visible)
	}
	views := call(t, w, "find_viewpoint", `{"frontier_ids":["B2-0","B2-1"]}`).Data.([]Candidate)
	if len(views) != 1 {
		t.Fatal(views)
	}
	args := fmt.Sprintf(`{"target_id":%q}`, views[0].ID)
	v := call(t, w, "navigate_to", args)
	if !v.Stopped || v.Actual != .2 || w.Observe() != "灯" {
		t.Fatal(v)
	}
	if call(t, w, "navigate_to", args).Status != "denied" {
		t.Fatal("replay")
	}
	if len(call(t, w, "find_frontiers", "{}").Data.([]Candidate)) != 0 {
		t.Fatal("revisit")
	}
	if call(t, w, "get_exploration_progress", "{}").Data.(map[string]int)["visited"] != 1 {
		t.Fatal("progress")
	}
	if call(t, w, "return_to_origin", "{}").Actual != .2 || w.Position != w.Origin {
		t.Fatal("return")
	}
}
func TestStopDuringPath(t *testing.T) {
	for _, cause := range []string{"blocked", "cancel", "stop"} {
		w := room(t)
		ctx, cancel := context.WithCancel(t.Context())
		w.BeforeStep = func(w *World) {
			if w.Position.X == 1 {
				switch cause {
				case "blocked":
					w.Block(Point{2, 0})
				case "cancel":
					cancel()
				case "stop":
					w.Stop()
				}
			}
		}
		call(t, w, "get_obstacles", "{}")
		v := w.Call(ctx, "move_distance", json.RawMessage(`{"distance_m":0.2,"observation_id":"S1-1"}`))
		cancel()
		if v.Status != "blocked" || !v.Stopped || w.Ready() || v.Actual != .1 || w.Position.X != 1 {
			t.Fatal(cause, v)
		}
		if call(t, w, "return_to_origin", "{}").Status != "denied" {
			t.Fatal("locked")
		}
	}
}
func TestSensorGuardAndRotation(t *testing.T) {
	w := room(t)
	for _, name := range []string{"get_map", "get_pose", "get_obstacles"} {
		if v := call(t, w, name, "{}"); v.Status != "ok" || v.Data == nil {
			t.Fatal(name)
		}
	}
	for _, d := range []float64{.4, -1, 0, .11, .3} {
		if call(t, w, "move_distance", fmt.Sprintf(`{"distance_m":%v,"observation_id":"S1-1"}`, d)).Status != "denied" {
			t.Fatal(d)
		}
	}
	if call(t, w, "rotate", `{"angle_deg":-90,"observation_id":"S1-1"}`).Status != "ok" || w.Yaw != 270 {
		t.Fatal(w.Yaw)
	}
	if call(t, w, "move_distance", `{"distance_m":0.2,"observation_id":"S1-1"}`).Status != "denied" {
		t.Fatal("replay")
	}
	call(t, w, "get_obstacles", "{}")
	if math.Abs(call(t, w, "move_distance", `{"distance_m":0.2,"observation_id":"S2-2"}`).Actual-.2) > .001 || w.Position.Y != 2 {
		t.Fatal("yaw")
	}
}
func TestRejectInvalidWorld(t *testing.T) {
	for _, grid := range [][]string{nil, {"#"}, {"..", "."}, {".Z"}} {
		if _, err := New(Scenario{Grid: grid, Cell: .1}); err == nil {
			t.Fatal(grid)
		}
	}
}

func TestDriveMustConfirmCell(t *testing.T) {
	for _, tc := range []struct {
		d       float64
		stopped bool
		reason  string
	}{{.1, false, ""}, {.036, true, "obstacle"}, {.08, true, ""}, {math.NaN(), true, ""}} {
		w := room(t)
		w.Begin("厅")
		dest := w.Viewpoints()[0]
		w.Drive = func(context.Context, float64, float64) (float64, bool, string) { return tc.d, tc.stopped, tc.reason }
		v := call(t, w, "navigate_to", fmt.Sprintf(`{"target_id":%q}`, dest.ID))
		if v.Status != "blocked" || !w.Locked || w.Position != w.Origin {
			t.Fatal(tc, v, w.Position)
		}
	}
}
