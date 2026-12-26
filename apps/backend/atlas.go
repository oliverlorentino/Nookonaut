package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
)

type observedEngine struct {
	model
	log *json.Encoder
}

func (e observedEngine) decide(ctx context.Context, p *prompt, in input, imgs [][]byte) ([]byte, error) {
	// Experiment only. Keep the same camera attachments, action limits
	// and prompt; hide only the derived spatial context from the model.
	if os.Getenv("NOOK_ATLAS_CONTEXT") == "pose-only" {
		in.Motion = maps.Clone(in.Motion)
		delete(in.Motion, "spatial")
		delete(in.Motion, "prior_visual_hypotheses")
	}
	start := time.Now()
	raw, err := e.model.decide(ctx, p, in, imgs)
	item := fields{"latency": time.Since(start).Milliseconds(), "hints": in.Hints, "images": len(imgs), "available": in.Available, "motion_state": in.Motion, "frames": in.Frames, "steps_left": in.Remaining}
	if err != nil {
		item["error"] = fmt.Sprint(err)
	} else if json.Valid(raw) {
		item["output"] = json.RawMessage(raw)
	} else {
		item["error"] = "invalid json"
	}
	e.log.Encode(item)
	return raw, err
}

// Local adapter. The base provides samples, never a map, a pose, a
// destination, or a motion plan. A shutter request freezes the next
// phone frame. The image itself still arrives on the Swift media channel.
type baseLink struct {
	net.Conn
	reader *bufio.Reader
}

func (l *baseLink) exchange(ctx context.Context, req, resp any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if err := json.NewEncoder(l).Encode(req); err != nil {
		return err
	}
	line, err := l.reader.ReadSlice('\n')
	if err != nil {
		return err
	}
	if !json.Valid(line) {
		return fmt.Errorf("invalid reply")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	return dec.Decode(resp)
}
func (l *baseLink) Exchange(ctx context.Context, cmd navigation.Command) (navigation.Sample, error) {
	var s navigation.Sample
	err := l.exchange(ctx, fields{"type": "tick", "packet": cmd}, &s)
	return s, err
}

var baseBusy atomic.Bool

func init() {
	if os.Getenv("NOOK_BASE_SOCKET") != "" {
		gatewayDeadline = 110 * time.Second
		runGatewayTask = runWithBase
	}
}
func runWithBase(t *task, ctx context.Context, text string) outcome {
	if !baseBusy.CompareAndSwap(false, true) {
		return outcome{text: "底盘正忙。"}
	}
	defer baseBusy.Store(false)
	bad := outcome{text: "底盘未就绪。"}
	var c navigation.Calibration
	if !strict([]byte(os.Getenv("NOOK_BASE_CALIBRATION")), &c) || !c.Valid() {
		return bad
	}
	conn, err := net.DialTimeout("unix", os.Getenv("NOOK_BASE_SOCKET"), 2*time.Second)
	if err != nil {
		return bad
	}
	defer conn.Close()
	cancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer cancel()
	l := &baseLink{conn, bufio.NewReaderSize(conn, 8192)}
	var trace navigation.Trace
	if dir := os.Getenv("NOOK_TRACE_DIR"); dir != "" {
		open := func(name string) (*os.File, error) {
			return os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		}
		f, err := open("agent.jsonl")
		if err != nil {
			return bad
		}
		defer f.Close()
		g, err := open("navigation.jsonl")
		if err != nil {
			return bad
		}
		defer g.Close()
		log := json.NewEncoder(f)
		navLog := json.NewEncoder(g)
		t.engine = observedEngine{t.engine, log}
		t.trace = func(e event) { log.Encode(fields{"event": e}) }
		trace = func(e any) { navLog.Encode(e) }
		defer func() {
			if t.plan != nil {
				log.Encode(fields{"final": t.plan.State})
			}
		}()
	}
	camera := t.capture
	var base *navigation.Controller
	count := 0
	t.capture = func(ctx context.Context) []byte {
		var ack struct{ Ready bool }
		if l.exchange(ctx, fields{"type": "shutter", "estimate": base.Pose()}, &ack) != nil || !ack.Ready {
			return nil
		}
		count++
		data := camera(ctx)
		if trace != nil {
			trace(fields{"capture": count, "preview_only": false, "bytes": len(data)})
		}
		return data
	}
	base, err = navigation.New(l, c, trace)
	if err != nil {
		return bad
	}

	t.world = base
	return t.run(ctx, text)
}
