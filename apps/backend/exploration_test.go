package main

import (
	"context"
	"slices"
	"testing"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
)

const c2Observe = `{"decision":{"kind":"call","name":"observe","arguments":{}}}`
const c2Partial = `{"decision":{"kind":"answer","text":"还未确认。","outcome":"partial","evidence":["F1"]}}`
const c2Invalid = `{"decision":{"kind":"call","name":"call","arguments":{"name":"probe","arguments":{"direction_id":"F1-P1"}}}}`

func station(t *testing.T, replies ...string) task {
	t.Helper()
	b, err := navigation.New(idleFixture{t}, navigation.Calibration{Height: 176, Forward: 55, Pitch: 8.5, Angles: [3]float64{31, 0, -31}, Limit: 2000, Wheel: 48, Ticks: 900, VFOV: 53}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return task{engine: scripted(t, replies...), world: b, phone: device{Lens: "rear", Camera: true}, capture: func(context.Context) []byte { return testJPEG() }}
}

func TestC2InvalidCallsDoNotBecomeActions(t *testing.T) {
	for _, tc := range []struct{ name, request, response string }{
		{"nested", "帮我找蓝杯", c2Invalid},
		{"bare", "帮我找蓝杯", `{"kind":"call","name":"rotate","arguments":{"angle_deg":90,"observation_id":"F1"}}`},
		{"noMotion", "帮我找蓝杯，不要进卧室", `{"kind":"call","name":"probe","arguments":{"direction_id":"F1-P1"}}`},
		{"speaker", "来我这里", `{"kind":"call","name":"look_at","arguments":{"direction_id":"F1-S1"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := station(t, `{"user_says":"重复"}`, c2Observe, tc.response, c2Partial)
			j.run(t.Context(), tc.request)
			if j.plan.State != partial || j.plan.ActionsUsed != 0 || j.plan.FramesUsed != 1 || j.plan.FormatRetries != 2 {
				t.Fatal(j.plan)
			}
		})
	}
	j := station(t, c2Observe, c2Invalid, c2Invalid)
	j.run(t.Context(), "帮我找蓝杯")
	if j.plan.State != failed || j.plan.FormatRetries != 1 || j.plan.ActionsUsed != 0 {
		t.Fatal(j.plan)
	}
}

func TestC2ExactMotionCannotChangeUnitsOrDirection(t *testing.T) {
	for _, p := range []struct{ request, step string }{
		{"前进5厘米", `{"kind":"call","name":"move_distance","arguments":{"distance_m":0.06,"observation_id":"F1"}}`},
		{"向右转45度", `{"kind":"call","name":"rotate","arguments":{"angle_deg":45,"observation_id":"F1"}}`},
	} {
		j := station(t, c2Observe, p.step, c2Partial)
		j.run(t.Context(), p.request)
		if j.plan.State != partial || j.plan.ActionsUsed != 0 || j.plan.ExactDone || j.plan.FormatRetries != 0 {
			t.Fatal(j.plan)
		}
	}
	if n, d := precision("向右转45度"); n != "rotate" || d != -45 {
		t.Fatal(n, d)
	}
	if n, d := precision("前进5厘米"); n != "move_distance" || d != .05 {
		t.Fatal(n, d)
	}
	for _, s := range []string{"前进3度", "请向右转1米", "如果前进5厘米", "帮我找猫，然后前进5厘米"} {
		if precisionName(s) != "" {
			t.Fatal(s)
		}
	}
}

func TestC2InterruptedSearchPreservesBudgetNotEvidence(t *testing.T) {
	j := station(t, c2Observe, assessed("F1", "empty", ask))
	j.run(t.Context(), "帮我找蓝杯")
	if j.plan.State != waitingUser || len(j.plan.Checks) != 1 {
		t.Fatal(j.plan)
	}
	old := j.plan.snapshot()
	old.Missing = ""
	old.FramesUsed = 17
	old.ActionsUsed = 7
	old.Focus = "核对桌面"
	next := station(t)
	next.prior = old
	n := 0
	next.engine = fake(func(_ context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
		n++
		if in.Plan.Revision != 2 || in.Plan.Deadline != old.Deadline || in.Plan.ActionsUsed != 7 || in.Plan.Focus != old.Focus || len(in.Plan.Checks) != 1 {
			t.Fatal(in.Plan)
		}
		for _, tool := range []string{"probe", "look_at", "navigate_to", "move_distance", "rotate"} {
			if slices.Contains(in.Available, tool) {
				t.Fatal(in.Available)
			}
		}
		if n == 1 {
			if len(in.Frames) != 0 || !slices.Contains(in.Available, "observe") {
				t.Fatal(in)
			}
			return []byte(c2Observe), nil
		}
		if n != 2 || !slices.Equal(in.Frames, []string{"F18"}) || slices.Contains(in.Available, "observe") {
			t.Fatal(in)
		}
		return []byte(`{"kind":"answer","outcome":"partial","text":"无法确认。","evidence":["F18"]}`), nil
	})
	next.run(t.Context(), "继续")
	if next.plan.State != partial || next.plan.FramesUsed != 18 || next.plan.Decisions != old.Decisions+2 {
		t.Fatal(next.plan)
	}
	amended := station(t)
	amended.plan = startPlan("我说的是白杯")
	amended.prior = old
	if !amended.applyProposal(&proposal{Relation: "amend"}, "我说的是白杯") || len(amended.plan.Checks) != 0 || amended.plan.Focus != "" || amended.plan.FramesUsed != 17 || len(old.Checks) != 1 {
		t.Fatal(amended.plan)
	}
}

func TestC2ContradictorySightingIsNotLearned(t *testing.T) {
	j := station(t, c2Observe, assessed("F1", "found", `{"kind":"answer","outcome":"success","text":"找到了蓝杯，但不能完全排除是笔筒。","evidence":["F1"]}`))
	j.run(t.Context(), "帮我找蓝杯")
	if j.plan.State != partial || len(j.book.Facts) != 0 || len(j.plan.Checks) != 1 || j.plan.Checks[0].Result != "未看清" {
		t.Fatal(j.plan, j.book)
	}
}

func TestC2AmendThenStaleChoiceDoesNotArmOldTask(t *testing.T) {
	j := station(t, envelope("amend", `{"kind":"call","name":"observe","arguments":{}}`),
		`{"kind":"call","name":"probe","arguments":{"direction_id":"F1-P1"}}`,
		`{"kind":"answer","outcome":"partial","text":"已暂停。","evidence":["F2"]}`)
	old := startPlan("帮我找蓝杯")
	old.FramesUsed = 1
	j.prior = old
	j.run(t.Context(), "我说的是白杯")
	if j.plan.State != partial || j.plan.Revision != 2 || j.plan.ActionsUsed != 0 || j.guard == nil || j.guard.Snapshot().Boot != old.ID {
		t.Fatal(j.plan)
	}
}

func TestC2TimeoutOnlyRetriesInferenceAtRest(t *testing.T) {
	for _, tc := range []struct {
		name          string
		twice, cancel bool
		calls         int
	}{
		{"recovered", false, false, 3}, {"persistent", true, false, 3}, {"cancelled", false, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			j := station(t)
			n := 0
			j.engine = fake(func(_ context.Context, _ *prompt, in input, imgs [][]byte) ([]byte, error) {
				n++
				if n == 1 {
					return []byte(c2Observe), nil
				}
				if !slices.Equal(in.Frames, []string{"F1"}) || len(imgs) != 1 || in.Plan.Decisions != n {
					t.Fatal(in)
				}
				if tc.cancel {
					cancel()
				}
				if n == 2 || tc.twice {
					return nil, context.DeadlineExceeded
				}
				return []byte(c2Partial), nil
			})
			j.run(ctx, "帮我找蓝杯")
			if n != tc.calls || j.plan.ActionsUsed != 0 || j.plan.FramesUsed != 1 ||
				tc.twice && j.plan.State != failed || !tc.twice && !tc.cancel && j.plan.State != partial {
				t.Fatal(n, j.plan)
			}
		})
	}
}
