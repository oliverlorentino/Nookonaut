package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

type pendingFrame struct {
	ref, turn uuid.UUID
	after     time.Time
	lens      string
	reply     chan []byte
}

func (s *session) capture(ctx context.Context, t *turn) []byte {
	s.mu.Lock()
	if s.current != t || ctx.Err() != nil || !s.phone.Camera || s.waiting != nil {
		s.mu.Unlock()
		return nil
	}
	q := &pendingFrame{turn: t.id, after: time.Now(), lens: s.phone.Lens, reply: make(chan []byte, 1)}
	q.ref = s.send("capture", fields{"turn": q.turn, "lens": q.lens})
	s.waiting = q
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.waiting == q {
			s.waiting = nil
		}
	}()
	select {
	case <-ctx.Done():
		return nil
	case b := <-q.reply:
		return b
	case <-time.After(2500 * time.Millisecond):
		return nil
	}
}

func (p packet) validJPEG() bool {
	g := p.Geometry
	if g.World == uuid.Nil || g.Width <= 0 || g.Height <= 0 {
		return false
	}
	if p.Lens == "front" {
		if g.Tracking != "front" || len(g.Pose) != 0 {
			return false
		}
	} else if p.Lens != "world" || g.Tracking != "normal" || len(g.Pose) != 16 {
		return false
	}
	c, err := jpeg.DecodeConfig(bytes.NewReader(p.Data))
	if err != nil || c.Width > 960 || c.Height > 1920 {
		return false
	}
	_, err = jpeg.Decode(bytes.NewReader(p.Data))
	return err == nil
}

func (s *session) media(c *websocket.Conn) {
	c.SetReadLimit(2 << 20)
	for {
		p, err := read(s.ctx, c, s.id, 35*time.Second)
		if err != nil {
			return
		}
		s.mu.Lock()
		if p.Type != "frame" || p.Seq <= s.mediaSeq {
			s.mu.Unlock()
			return
		}
		s.mediaSeq = p.Seq
		q := s.waiting
		origin := s.origin
		s.mu.Unlock()
		if q == nil || q.ref != p.Ref || q.turn != p.Turn || q.lens != p.Lens || p.Captured <= 0 || p.Captured > 1e9 {
			continue
		}
		at := origin.Add(time.Duration(p.Captured * 1e9))
		if !at.After(q.after) || time.Since(at) < -50*time.Millisecond || time.Since(at) > 500*time.Millisecond || !p.validJPEG() {
			continue
		}
		s.mu.Lock()
		if s.waiting == q && s.current != nil && s.current.id == p.Turn && time.Since(at) <= 500*time.Millisecond {
			if p.Lens == "world" && s.current.world != uuid.Nil && s.current.world != p.Geometry.World {
				q.reply <- nil
			} else {
				s.current.world = p.Geometry.World
				q.reply <- p.Data
			}
			s.waiting = nil
		}
		s.mu.Unlock()
	}
}
