//go:build looplab

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/sim"
)

// Only compiled for the private host lab. No network address for the base.
type bench struct {
	log            *json.Encoder
	stdin          io.Writer
	replies        *json.Decoder
	state          feedback
	seq, operation int
}
type feedback struct {
	Time       int        `json:"device_ms"`
	Generation int        `json:"generation"`
	State      string     `json:"state"`
	Reason     string     `json:"reason"`
	Actual     float64    `json:"actual_m"`
	Yaw        float64    `json:"yaw_rad"`
	Stopped    bool       `json:"stop_confirmed"`
	Duty       [2]float64 `json:"duty"`
}

func (b *bench) tick(msg string) bool {
	if _, err := fmt.Fprintln(b.stdin, msg); err != nil {
		return false
	}
	return b.replies.Decode(&b.state) == nil
}
func (b *bench) segment(ctx context.Context, distance, angle float64) (float64, bool, string) {
	b.operation++
	v, w := .09, 0.
	if angle != 0 {
		v, w = 0, math.Copysign(1.12, angle)
	}
	braking := false
	for i := 0; i < 225 && ctx.Err() == nil; i++ {
		msg := "{}"
		if i > 0 && !braking && (b.state.State == "locked" || angle != 0 && math.Abs(b.state.Yaw) >= math.Abs(angle)-.008 || distance > 0 && b.state.Actual >= distance-.0007) {
			msg = `{"type":"motion.stop"}`
			braking = true
		} else if !braking && i%10 == 0 {
			b.seq++
			msg = fmt.Sprintf(`{"version":1,"type":"motion.set_velocity","device_id":"NOOK-01","session_id":1,"generation":%d,"lease_id":%d,"operation_id":%d,"seq":%d,"issued_at_device_ms":%d,"ttl_ms":200,"linear_mps":%.2f,"angular_radps":%.2f}`, b.state.Generation, b.operation, b.operation, b.seq, b.state.Time, v, w)
		}
		if !b.tick(msg) {
			break
		}
		if braking && b.state.Stopped && b.state.Duty == [2]float64{} {
			s := b.state
			b.log.Encode(fields{"motor": s})
			if s.State != "idle" || math.Abs(s.Yaw-angle) > .03 || math.Abs(s.Actual-distance) > .005 {
				return s.Actual, true, s.Reason
			}
			return s.Actual, true, ""
		}
	}
	return 0, false, "no_ack"
}
func (b *bench) drive(ctx context.Context, degrees, distance float64) (float64, bool, string) {
	for math.Abs(degrees) > .01 {
		part := math.Copysign(math.Min(90, math.Abs(degrees)), degrees)
		if _, stopped, err := b.segment(ctx, 0, part*math.Pi/180); err != "" || !stopped {
			return 0, stopped, err
		}
		degrees -= part
	}
	if distance == 0 {
		return 0, true, ""
	}
	return b.segment(ctx, distance, 0)
}

func init() {
	if os.Getenv("NOOK_LOOPLAB") == "" {
		return
	}
	runGatewayTask = func(t *task, ctx context.Context, text string) outcome {
		dir := os.Getenv("NOOK_LOOPLAB")
		read := func(name string) []byte { v, _ := os.ReadFile(filepath.Join(dir, name)); return v }
		var floor sim.Scenario
		fail := outcome{text: "实验环境未就绪。"}
		if !strict(read("floor.json"), &floor) {
			return fail
		}
		for _, v := range floor.Views {
			if v.Visible != "" {
				return fail
			}
		}
		world, err := sim.New(floor)
		if err != nil {
			return fail
		}
		f, err := os.Create(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			return fail
		}
		defer f.Close()
		b := bench{log: json.NewEncoder(f)}
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "bin", "wheels"), string(read("fault")))
		cmd.Env = []string{"LC_ALL=C"}
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return fail
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return fail
		}
		defer cmd.Wait()
		defer stdin.Close()
		b.stdin, b.replies = stdin, json.NewDecoder(stdout)
		for i := 0; i < 30; i++ {
			if !b.tick("{}") {
				return fail
			}
		}
		if !b.state.Stopped {
			return fail
		}
		world.Drive = b.drive
		world.BeforeStep = func(w *sim.World) { b.log.Encode(fields{"cell": w.Position}) }
		t.world = world
		t.engine = observedEngine{t.engine, b.log}
		t.trace = func(v event) { b.log.Encode(fields{"event": v, "cell": world.Position}) }
		capture := t.capture
		t.capture = func(ctx context.Context) []byte {
			if !world.Ready() || !b.state.Stopped {
				return nil
			}
			b.log.Encode(fields{"camera": world.Position, "cell": world.Position, "heading": world.Yaw})
			img := capture(ctx)
			if len(img) > 0 {
				world.Observe()
			}
			return img
		}
		answer := t.run(ctx, text)
		if t.plan != nil {
			b.log.Encode(fields{"final": t.plan.State, "cell": world.Position, "clock": b.state.Time})
		}
		return answer
	}
}
