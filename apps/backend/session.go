package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
)

type turn struct {
	id     uuid.UUID
	ctx    context.Context
	cancel context.CancelFunc
	world  uuid.UUID
}
type session struct {
	atlas    *atlasSession
	stopping int
	ctx      context.Context
	cancel   context.CancelFunc
	id       uuid.UUID
	conn     *websocket.Conn
	g        *gateway

	// Model and JPEG work run outside the lock. Only the live turn may commit.
	mu             sync.Mutex
	sent, mediaSeq uint64
	seen           map[uuid.UUID]bool
	current        *turn
	waiting        *pendingFrame
	phone          device
	cloud          bool
	history        []exchange
	records        int
	origin         time.Time
	library        *memory.Library
	memoryOn       bool
	short          memory.Book
	suppressed     []string
	saved          *Plan
}

type fields map[string]any

func (s *session) send(kind string, f fields) uuid.UUID {
	s.sent++
	id := uuid.New()
	f["v"], f["id"], f["session"], f["seq"], f["type"] = 1, id, s.id, s.sent, kind
	ctx, cancel := context.WithTimeout(s.ctx, time.Second)
	defer cancel()
	if write(ctx, s.conn, f) != nil {
		s.cancel()
	}
	return id
}

func (s *session) interrupt() {
	if s.current != nil {
		s.current.cancel()
		if s.saved.live() {
			s.saved.State = paused
		}
	}
	s.current = nil
	s.waiting = nil
}

func (s *session) control() {
	if atlasEnabled {
		s.atlas = &atlasSession{}
		defer s.atlas.close()
		defer s.cancel()
	}
	s.conn.SetReadLimit(128 << 10)
	var last uint64
	for {
		p, err := read(s.ctx, s.conn, s.id, 6*time.Second)
		if err != nil || p.Seq <= last || (last == 0) != (p.Type == "hello") {
			return
		}
		last = p.Seq
		s.mu.Lock()
		s.handle(p)
		s.mu.Unlock()
	}
}

func (s *session) handle(p packet) {
	switch p.Type {
	case "hello", "heartbeat":
		if p.Captured <= 0 || p.Captured > 1e9 {
			s.cancel()
			return
		}
		// Minimum transit delay observed since hello estimates the phone boot epoch.
		epoch := time.Now().Add(-time.Duration(p.Captured * 1e9))
		if s.origin.IsZero() || epoch.Before(s.origin) {
			s.origin = epoch
		}
		cloud := p.Cloud && s.g.cloud
		enabled := p.Memory && s.library != nil
		if enabled != s.memoryOn || cloud != s.cloud || p.Lens != s.phone.Lens || (!p.Camera && s.phone.Camera) {
			if s.current != nil {
				id := s.current.id
				s.interrupt()
				s.send("done", fields{"turn": id})
			}
			s.saved = nil
			if enabled != s.memoryOn || cloud != s.cloud {
				s.short = memory.Book{}
				s.suppressed = nil
				s.history = nil
			}
		}
		s.memoryOn = enabled
		s.cloud = cloud
		s.phone = device{Lens: p.Lens, Camera: p.Camera && (p.Lens == "front" || p.Lens == "world"), Battery: p.Battery}
		status := "status"
		if p.Type == "hello" {
			status = "ready"
		}
		info := "静止联调 · 未接底盘"
		moving := false
		state := "stationary"
		if s.atlas != nil {
			info = "Atlas 三维仿真"
			moving = s.atlas.moving.Load()
			if moving {
				state = "ready"
			}
		}
		if s.g.engine == nil {
			info += " · 未配置模型"
		} else if s.g.cloud {
			if cloud {
				info += " · 云端模型接收对话和按需图片，可能计费"
			} else {
				info += " · 云端已关闭"
			}
		} else {
			info += " · 本地模型"
		}
		s.send(status, fields{"moving": moving, "simulated": true, "cloud": cloud, "memory": enabled, "recording": false, "state": state, "text": info})
	case "stop":
		s.saved = nil
		s.interrupt()
		if s.atlas == nil {
			s.send("stop.ack", fields{"ref": p.ID, "moving": false})
			return
		}
		s.stopping++
		go func() {
			confirmed := s.atlas.stopped()
			s.mu.Lock()
			defer s.mu.Unlock()
			s.stopping--
			if confirmed {
				s.send("stop.ack", fields{"ref": p.ID, "moving": false})
			} else {
				s.cancel()
			}
		}()
	case "cancel":
		if s.current != nil && s.current.id == p.Turn {
			s.interrupt()
		}
	case "capture.failed":
		if s.waiting != nil && p.Ref == s.waiting.ref && p.Turn == s.waiting.turn {
			s.waiting.reply <- nil
			s.waiting = nil
		}
	case "utterance":
		if s.stopping != 0 || p.Turn == uuid.Nil || s.seen[p.Turn] || !validText(p.Text, 2000) {
			return
		}
		if len(s.seen) >= 4096 {
			s.cancel()
			return
		}
		s.seen[p.Turn] = true
		s.interrupt()
		if s.g.engine == nil || s.g.cloud && !s.cloud {
			s.send("speak", fields{"turn": p.Turn, "text": "当前没有可用的模型，请检查后端配置和手机的云端设置。"})
			s.send("done", fields{"turn": p.Turn})
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, gatewayDeadline)
		t := &turn{id: p.Turn, ctx: ctx, cancel: cancel}
		s.current = t
		s.send("expression.set", fields{"turn": p.Turn, "mood": "thinking"})
		if !s.saved.resumable() {
			s.saved = nil
		}
		job := task{atlas: s.atlas, suppressed: append([]string(nil), s.suppressed...), prior: s.saved.snapshot(), durable: s.memoryOn, book: s.short.Clone(), checkpoint: func(plan *Plan) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.current == t && t.ctx.Err() == nil {
				s.saved = nil
				if plan.resumable() {
					s.saved = plan
				}
			}
		}, engine: s.g.engine, prompt: s.g.prompts.current.Load(), phone: s.phone, history: s.history,
			capture: func(ctx context.Context) []byte { return s.capture(ctx, t) }}
		if s.saved == nil {
			job.plan = startPlan(p.Text)
			if job.plan.resumable() {
				s.saved = job.plan.snapshot()
			}
		}
		go s.execute(t, job, p.Text)
	}
}

// A looplab build wraps this method with an isolated virtual floor.
var runGatewayTask = (*task).run
var gatewayDeadline = 25 * time.Second

func (s *session) execute(t *turn, job task, text string) {
	// No model, database or capture work may hold the control lock.
	var err error
	if job.durable {
		ctx, cancel := context.WithTimeout(t.ctx, 2*time.Second)
		b, e := s.library.Load(ctx)
		cancel()
		err = e
		if (job.book.Version != b.Version && (len(job.history) > 0 || job.prior != nil)) || err != nil {
			job.history = nil
			job.prior = nil
			job.clearHistory = true
		}
		// Suppression is connection-local. Exclude these IDs from both sides of
		// a commit so an ordinary voice command cannot erase a durable record.
		for _, id := range job.suppressed {
			b.Erase("fact", id)
		}
		job.book = b.Clone()
		job.fresh = func(ctx context.Context) bool {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return s.library.Current(ctx, b.Version)
		}
	}
	base := job.book.Clone()
	var out outcome
	if err == nil {
		out = runGatewayTask(&job, t.ctx, text)
		if job.durable && t.ctx.Err() == nil {
			ctx, cancel := context.WithTimeout(t.ctx, 2*time.Second)
			if job.committable() && job.book.Changed {
				err = s.library.Commit(ctx, base, job.book)
				if err == nil {
					job.book.Version++
				}
			} else if !s.library.Current(ctx, base.Version) {
				err = memory.ErrStale
			}
			cancel()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != t || s.ctx.Err() != nil {
		return
	}
	expired := t.ctx.Err() != nil
	s.interrupt()
	switch {
	case err != nil:
		s.short = memory.Book{}
		s.history = nil
		s.saved = nil
		out = outcome{text: "记忆已变化或暂不可用，请重新提问。"}
	case expired:
		s.saved = nil
		out = outcome{text: "这次处理超时了，任务已结束。请再试一次。"}
	default:
		s.saved = nil
		if job.plan.resumable() {
			s.saved = job.plan.snapshot()
		}
		if job.clearHistory {
			s.history = nil
			out.remember = false
		}
		if job.committable() {
			if job.durable {
				s.suppressed = job.suppressed
				s.short = memory.Book{Version: job.book.Version}
			} else {
				s.short = job.book.Clone()
			}
		} else if job.durable {
			s.short.Version = base.Version
		}
	}
	if out.text != "" {
		s.send("speak", fields{"turn": t.id, "text": out.text})
		if out.remember {
			s.records++
			s.history = append(s.history, exchange{fmt.Sprintf("H%d", s.records), time.Now().UTC(), text, out.text})
			if len(s.history) > 16 {
				s.history = s.history[1:]
			}
		}
	}
	s.send("done", fields{"turn": t.id})
}
