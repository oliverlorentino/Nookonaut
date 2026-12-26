package navigation

import (
	"reflect"
	"testing"
)

func TestSpatialIsReadOnlyAndUsesCapturePoses(t *testing.T) {
	f := &feed{s: initial()}
	b, _ := New(f, cal, nil)
	if err := b.Preflight(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.heading = 179 * rad
	b.Frame("F1", 1)
	b.heading = -179 * rad
	b.p = Point{.05, 0}
	b.Frame("F2", 2)
	before := b.g.cells
	s := b.Spatial()
	if !reflect.DeepEqual(s.Nearby, []string{"F1"}) || s.Views[0].Yaw != 179 || s.Views[1].Yaw != -179 || s.Views[1].Translation != .05 {
		t.Fatal(s)
	}
	if len(s.Corridor) != 12 || len(s.Bearings) != 12 || s.Bearings[5] != 0 || b.g.cells != before || len(f.commands) != 1 || len(b.Viewpoints()) != 0 {
		t.Fatal("map read changed state")
	}
	b.p = Point{.45, .12}
	b.Frame("F3", 3)
	if len(b.Spatial().Nearby) != 0 {
		t.Fatal("similar heading at a new position")
	}
}

func TestLateEdgeRequiresProofCommandNeverStarted(t *testing.T) {
	prev := initial()
	s := initial()
	s.Ticks[0]++
	s.Stopped = false
	if !lateEdge(prev, s) {
		t.Fatal("missing idle edge")
	}
	for _, change := range []func(*Status){
		func(s *Status) { s.Seq++ }, func(s *Status) { s.Operation++ }, func(s *Status) { s.Lease++ },
		func(s *Status) { s.State = "moving" }, func(s *Status) { s.Generation++ }, func(s *Status) { s.Duty = []float64{.01, 0} },
		func(s *Status) { s.Ticks = prev.Ticks },
	} {
		unexpected := s
		change(&unexpected)
		if lateEdge(prev, unexpected) {
			t.Fatal("unproven rejection", unexpected)
		}
	}
}
