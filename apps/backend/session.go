package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

type turn struct {
	id     uuid.UUID
	ctx    context.Context
	cancel context.CancelFunc
}
type session struct {
	ctx    context.Context
	cancel context.CancelFunc
	id     uuid.UUID
	conn   *websocket.Conn
	g      *gateway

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
	}
	s.current = nil
	s.waiting = nil
}

func (s *session) control() {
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
		if cloud != s.cloud || p.Lens != s.phone.Lens || (!p.Camera && s.phone.Camera) {
			if s.current != nil {
				id := s.current.id
				s.interrupt()
				s.send("done", fields{"turn": id})
			}
			if cloud != s.cloud {
				s.history = nil
			}
		}
		s.cloud = cloud
		s.phone = device{Lens: p.Lens, Camera: p.Camera && (p.Lens == "front" || p.Lens == "world"), Battery: p.Battery}
		status := "status"
		if p.Type == "hello" {
			status = "ready"
		}
		info := "静止联调 · 未接底盘"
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
		s.send(status, fields{"moving": false, "simulated": true, "cloud": cloud, "memory": false, "recording": false, "state": "stationary", "text": info})
	case "stop":
		s.interrupt()
		// This gateway has no actuator. Never reuse this ack for a physical chassis.
		s.send("stop.ack", fields{"ref": p.ID, "moving": false})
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
		if p.Turn == uuid.Nil || s.seen[p.Turn] || !validText(p.Text, 2000) {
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
		ctx, cancel := context.WithTimeout(s.ctx, 25*time.Second)
		t := &turn{p.Turn, ctx, cancel}
		s.current = t
		s.send("expression.set", fields{"turn": p.Turn, "mood": "thinking"})
		job := task{engine: s.g.engine, prompt: s.g.prompts.current.Load(), phone: s.phone, history: s.history,
			capture: func(ctx context.Context) []byte { return s.capture(ctx, t) }}
		go s.execute(t, job, p.Text)
	}
}

func (s *session) execute(t *turn, job task, text string) {
	out := job.run(t.ctx, text)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != t || s.ctx.Err() != nil {
		return
	}
	if t.ctx.Err() != nil {
		out = outcome{text: "这次等待超时了，请再试一次。"}
	}
	s.interrupt()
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
