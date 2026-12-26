package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/motion"
	"maps"
	"net"
	"os"
	"path/filepath"
	"sync"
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
	deadline := time.Now().Add(2 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := l.SetDeadline(deadline); err != nil {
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

var atlasEnabled = os.Getenv("NOOK_BASE_SOCKET") != ""

func init() {
	if atlasEnabled {
		gatewayDeadline = 110 * time.Second
		runGatewayTask = runWithBase
	}
}

// The session owns a single lockstep device. A second utterance cancels
// the active turn before waiting for its independent stop receipt.
type atlasSession struct {
	mu          sync.Mutex
	base        *navigation.Controller
	link        *baseLink
	count       int
	log, navLog *json.Encoder
	files       []*os.File
	closed      bool
	moving      atomic.Bool
}

func (a *atlasSession) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	a.closed = true
	if a.link != nil {
		a.link.Close()
		baseBusy.Store(false)
	}
	for _, f := range a.files {
		f.Close()
	}
}
func (a *atlasSession) settle() bool {
	if a.base == nil {
		return a.link == nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	ok := a.base.Quiesce(ctx)
	a.moving.Store(!ok)
	return ok
}
func (a *atlasSession) stopped() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settle()
}

func (a *atlasSession) start(ctx context.Context) bool {
	if !baseBusy.CompareAndSwap(false, true) {
		return false
	}
	defer func() {
		if a.link == nil {
			baseBusy.Store(false)
		}
	}()
	var c navigation.Calibration
	if !strict([]byte(os.Getenv("NOOK_BASE_CALIBRATION")), &c) || !c.Valid() {
		return false
	}
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", os.Getenv("NOOK_BASE_SOCKET"))
	if err != nil {
		return false
	}
	a.link = &baseLink{conn, bufio.NewReaderSize(conn, 8192)}
	var trace navigation.Trace
	if dir := os.Getenv("NOOK_TRACE_DIR"); dir != "" {
		for _, name := range []string{"agent.jsonl", "navigation.jsonl"} {
			f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return false
			}
			a.files = append(a.files, f)
		}
		a.log = json.NewEncoder(a.files[0])
		a.navLog = json.NewEncoder(a.files[1])
		trace = func(v any) { a.navLog.Encode(v) }
	}
	a.base, err = navigation.New(a.link, c, trace)
	return err == nil
}

func runWithBase(t *task, ctx context.Context, text string) (out outcome) {
	bad := outcome{text: "模拟底盘未就绪。"}
	a := t.atlas
	if a == nil {
		return bad
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || ctx.Err() != nil || a.base == nil && (a.link != nil || !a.start(ctx)) {
		return bad
	}
	if a.log != nil {
		t.engine = observedEngine{t.engine, a.log}
		t.trace = func(e event) { a.log.Encode(fields{"event": e}) }
		defer func() {
			if t.plan != nil {
				a.log.Encode(fields{"final": t.plan.State})
			}
		}()
	}
	a.base.NextTurn()
	camera := t.capture
	t.capture = func(ctx context.Context) []byte {
		var ack struct{ Ready bool }
		if a.link.exchange(ctx, fields{"type": "shutter", "estimate": a.base.Pose()}, &ack) != nil || !ack.Ready {
			return nil
		}
		a.count++
		data := camera(ctx)
		if a.navLog != nil {
			a.navLog.Encode(fields{"capture": a.count, "preview_only": false, "bytes": len(data)})
		}
		return data
	}
	if dsn := os.Getenv("NOOK_SIM_DATABASE_URL"); dsn != "" {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			return bad
		}
		defer db.Close()
		t.ledger = motion.Postgres{DB: db}
	}
	t.world = a.base
	t.legacy = os.Getenv("NOOK_ATLAS_POLICY") == "legacy"
	defer func() {
		if !a.settle() {
			if t.plan == nil {
				out = bad
				return
			}
			out = t.complete(failed, "停车未确认，已禁止继续移动。")
		}
	}()
	return t.run(ctx, text)
}
