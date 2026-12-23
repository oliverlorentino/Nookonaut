package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
)

type gateway struct {
	store    *memory.Store
	dir      string
	prompts  *prompts
	engine   model
	cloud    bool
	mu       sync.Mutex
	attempts int
	active   *session
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"prompt": g.prompts.current.Load().version, "model_configured": g.engine != nil, "motion": false})
		return
	}
	if r.URL.Path != "/ws" || r.URL.RawQuery != "" || r.Method != "GET" || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	channel := r.Header.Get("X-Nook-Channel")
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(key) < 16 || len(key) > 256 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if channel == "pair" {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		g.mu.Lock()
		token := g.redeem(key)
		g.mu.Unlock()
		if token == "" {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		write(ctx, conn, map[string]string{"token": token})
		return
	}
	sid, err := uuid.Parse(r.Header.Get("X-Nook-Session"))
	if err != nil || sid == uuid.Nil || (channel != "control" && channel != "media") {
		w.WriteHeader(400)
		return
	}
	g.mu.Lock()
	s := g.active
	invalidMedia := channel == "media" && (s == nil || sid != s.id || s.ctx.Err() != nil)
	duplicateControl := channel == "control" && s != nil && s.id == sid
	if invalidMedia || duplicateControl || !matches(filepath.Join(g.dir, "device"), key) {
		g.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		g.mu.Unlock()
		return
	}
	defer conn.CloseNow()
	if channel == "control" {
		if s != nil {
			s.cancel()
		}
		ctx, cancel := context.WithCancel(r.Context())
		s = &session{library: g.store.For(digest(key)), ctx: ctx, cancel: cancel, id: sid, conn: conn, g: g, seen: make(map[uuid.UUID]bool)}
		g.active = s
		g.mu.Unlock()
		defer func() {
			cancel()
			g.mu.Lock()
			if g.active == s {
				g.active = nil
			}
			g.mu.Unlock()
		}()
		go s.checkRevocation(key)
		s.control()
	} else {
		g.mu.Unlock()
		s.media(conn)
	}
}

// The local revoke command removes the saved credential, including for an
// already connected client. Keep this disk check off the request path.
func (s *session) checkRevocation(key string) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			if !matches(filepath.Join(s.g.dir, "device"), key) {
				s.cancel()
				return
			}
		}
	}
}

func (g *gateway) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active != nil {
		g.active.cancel()
	}
}

func write(ctx context.Context, c *websocket.Conn, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, data)
}

type packet struct {
	V                      int
	ID, Session, Turn, Ref uuid.UUID
	Seq                    uint64
	Type, Text, Lens       string
	Cloud, Camera, Memory  bool
	Captured               float64
	Battery                *float64
	Data                   []byte
	Geometry               struct {
		World         uuid.UUID
		Tracking      string
		Width, Height int
		Pose          []float64
	}
}

func read(ctx context.Context, c *websocket.Conn, id uuid.UUID, timeout time.Duration) (packet, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, data, err := c.Read(ctx)
	var p packet
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	if p.V != 1 || p.ID == uuid.Nil || p.Session != id || p.Seq == 0 {
		return p, context.Canceled
	}
	return p, nil
}
