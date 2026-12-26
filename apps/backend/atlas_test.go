package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
	"net"
	"slices"
	"strings"
	"testing"
)

func TestBaseCannotSupplyDecision(t *testing.T) {
	for _, reply := range []string{
		"{\"status\":{},\"next\":{\"target_id\":\"V2\"}}",
		"{\"status\":{\"map\":[]}}",
		"{\"status\":{},\"pose\":[1,2,3]}",
		"{} {}",
	} {
		a, b := net.Pipe()
		go func() { defer b.Close(); bufio.NewReader(b).ReadString('\n'); b.Write([]byte(reply + "\n")) }()
		link := &baseLink{a, bufio.NewReader(a)}
		if _, err := link.Exchange(t.Context(), navigation.Command{}); err == nil {
			t.Fatal("accepted", reply)
		}
		a.Close()
	}
}

func TestLowDetailCannotAuthorizeTranslationOrSuccess(t *testing.T) {
	j := cameraTask(t, "沙发")
	j.plan = startPlan("帮我找杯子")
	r := &run{in: input{Motion: map[string]any{}}, frames: []frameInfo{{ID: "F1", LowDetail: true}}, requiredFrame: "F1", evidence: map[string]bool{"F1": true}, assessment: &assessment{Frame: "F1", Target: "found", Entity: "杯子", Place: "沙发", Clear: true}}
	names := j.available(r, 4)
	if !slices.Contains(names, "rotate") || slices.Contains(names, "move_distance") || slices.Contains(names, "navigate_to") || j.supported(r, "success", []string{"F1"}) {
		t.Fatal(names)
	}
	if _, reason := j.retainObservation(r); reason != "unverified" {
		t.Fatal(reason)
	}
}

func TestHistoricalReviewPreservesFreshFrame(t *testing.T) {
	j := cameraTask(t, "沙发")
	j.plan = startPlan("帮我找杯子")
	r := &run{in: input{Motion: map[string]any{}, Frames: []string{"F1", "F2"}}, frames: []frameInfo{{ID: "F1"}, {ID: "F2"}}, requiredFrame: "F2"}
	for _, id := range []string{"F1", "F99"} {
		arg := []byte(fmt.Sprintf(`{"frame_id":%q,"focus":"objects"}`, id))
		if reason := j.executeTool(t.Context(), r, call{Name: "inspect_frame", Args: arg}); reason != "" || r.requiredFrame != "F2" || len(r.frames) != 2 {
			t.Fatal(reason)
		}
	}
	raw, _ := json.Marshal(r.in.Results)
	if !strings.Contains(string(raw), `"historical":true`) || !strings.Contains(string(raw), "unknown_frame") {
		t.Fatal(string(raw))
	}
}

func TestModelPhotoHistoryIsBoundedAndReviewIsExplicit(t *testing.T) {
	r := &run{in: input{Motion: map[string]any{"spatial": navigation.Spatial{Views: make([]navigation.View, 4)}}, Frames: []string{"F1", "F2", "F3", "F4"}}, imgs: [][]byte{{1}, {2}, {3}, {4}}}
	in, imgs := r.forModel()
	if !slices.Equal(in.Frames, []string{"F3", "F4"}) || len(imgs) != 2 || imgs[0][0] != 3 {
		t.Fatal(in, imgs)
	}
	r.reviewID = "F1"
	in, imgs = r.forModel()
	if !slices.Equal(in.Frames, []string{"F1", "F3", "F4"}) || len(imgs) != 3 || imgs[0][0] != 1 || imgs[2][0] != 4 || len(r.in.Frames) != 4 {
		t.Fatal(in, imgs)
	}
}

type idleFixture struct{ t *testing.T }

func (f idleFixture) Exchange(_ context.Context, c navigation.Command) (navigation.Sample, error) {
	if c.Kind != "" {
		f.t.Fatalf("unexpected command %v", c)
	}
	return navigation.Sample{Status: navigation.Status{Version: 1, Kind: "motion.status", Device: "test", Session: 1, Generation: 1, Time: 1500, State: "idle", Stopped: true, Ticks: []int{0, 0}, Duty: []float64{0, 0}, Bumper: []int{0, 0}, MM: []int{1100, 1100, 1100}, At: []int{1500, 1500, 1500}}}, nil
}
func TestFocusIsDataNotAnAction(t *testing.T) {
	b, err := navigation.New(idleFixture{t}, navigation.Calibration{Height: 176, Forward: 55, Pitch: 8.5, Angles: [3]float64{31, 0, -31}, Limit: 2000, Wheel: 48, Ticks: 900, VFOV: 53}, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := task{world: b, phone: device{Lens: "rear", Camera: true}, capture: func(context.Context) []byte { return testJPEG() }}
	i := 0
	j.engine = fake(func(_ context.Context, _ *prompt, in input, imgs [][]byte) ([]byte, error) {
		i++
		if i == 1 {
			return []byte(`{"decision":{"kind":"call","name":"observe","arguments":{}}}`), nil
		}
		if i == 2 {
			return []byte(`{"plan":{"focus":"rotate 90"},"decision":{"kind":"call","name":"get_map","arguments":{}}}`), nil
		}
		focus, ok := in.Motion["agent_focus"].(fields)
		if !ok || focus["objective"] != "rotate 90" || focus["from_frame"] != "F1" {
			t.Fatal(in.Motion)
		}
		return []byte(`{"decision":{"kind":"answer","outcome":"partial","text":"暂未看清。","evidence":["F1"]}}`), nil
	})
	j.run(t.Context(), "帮我找水杯")
	if i != 3 || j.plan.State != partial || j.world.Place() != "起点" {
		t.Fatal(i, j.world.Place(), j.plan)
	}
}
