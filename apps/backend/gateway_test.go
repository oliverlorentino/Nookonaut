package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
)

type phone struct {
	t               *testing.T
	ctx             context.Context
	endpoint, token string
	sid             uuid.UUID
	seq             uint64
	ws              *websocket.Conn
	start           time.Time
}

func (p *phone) dial(ch string, key string) (*websocket.Conn, error) {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+key)
	h.Set("X-Nook-Channel", ch)
	h.Set("X-Nook-Session", strings.ToUpper(p.sid.String()))
	c, _, err := websocket.Dial(p.ctx, p.endpoint, &websocket.DialOptions{HTTPHeader: h})
	if err == nil {
		p.t.Cleanup(func() { c.CloseNow() })
	}
	return c, err
}

func (p *phone) connect(ch, key string) *websocket.Conn {
	p.t.Helper()
	c, err := p.dial(ch, key)
	if err != nil {
		p.t.Fatal(err)
	}
	return c
}

func (p *phone) send(kind string, f fields) uuid.UUID {
	p.t.Helper()
	p.seq++
	id := uuid.New()
	f["type"], f["seq"], f["session"], f["v"], f["id"] = kind, p.seq, p.sid, 1, id
	f["captured"] = 100 + time.Since(p.start).Seconds()
	if err := wsjson.Write(p.ctx, p.ws, f); err != nil {
		p.t.Fatal(err)
	}
	return id
}

func (p *phone) recv(kind string) fields {
	p.t.Helper()
	var v fields
	if err := wsjson.Read(p.ctx, p.ws, &v); err != nil {
		p.t.Fatal(kind, err)
	}
	if v["type"] != kind || v["session"] != p.sid.String() {
		p.t.Fatalf("expected %s, got %v", kind, v)
	}
	return v
}

func setup(t *testing.T, m model, cloud bool) *phone {
	t.Helper()
	return setupStore(t, m, cloud, nil)
}
func setupStore(t *testing.T, m model, cloud bool, db *memory.Store) *phone {
	t.Helper()
	g := &gateway{store: db, dir: t.TempDir(), engine: m, prompts: &prompts{}, cloud: cloud}
	if err := g.prompts.load(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	t.Cleanup(g.close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	p := &phone{t: t, ctx: ctx, endpoint: "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", sid: uuid.New(), start: time.Now()}
	code, err := issue(g.dir)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct{ Token string }
	if err = wsjson.Read(ctx, p.connect("pair", code), &resp); err != nil || len(resp.Token) < 16 {
		t.Fatal("pair failed", err)
	}
	p.token = resp.Token
	if err = wsjson.Read(ctx, p.connect("pair", code), &resp); err == nil {
		t.Fatal("pair reused")
	}
	if _, err = p.dial("media", p.token); err == nil {
		t.Fatal("orphan media")
	}
	if _, err = p.dial("control", code); err == nil {
		t.Fatal("pair code allowed as token")
	}
	p.ws = p.connect("control", p.token)
	p.send("hello", fields{"camera": true, "lens": "front"})
	ready := p.recv("ready")
	if ready["cloud"] != false || ready["state"] != "stationary" || ready["simulated"] != true || ready["memory"] != false || ready["recording"] != false {
		t.Fatal(ready)
	}
	return p
}

func testJPEG() []byte {
	var jpegData bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 29)
	}
	if err := jpeg.Encode(&jpegData, img, nil); err != nil {
		panic(err)
	}
	return jpegData.Bytes()
}
func TestPhoneVisionAndFollowUp(t *testing.T) {
	jpegData := bytes.NewBuffer(testJPEG())
	p := setup(t, fake(func(ctx context.Context, _ *prompt, in input, imgs [][]byte) ([]byte, error) {
		if in.Text == "刚才呢" {
			if len(in.Recent) != 1 || in.Recent[0].Reply != "蓝杯在左边" || len(imgs) != 0 {
				t.Error("wrong follow-up context")
			}
			return []byte(strings.Replace(direct, "[]", `["H1"]`, 1)), nil
		}
		if len(imgs) == 0 {
			return []byte(observe), nil
		}
		if !bytes.Equal(imgs[0], jpegData.Bytes()) {
			t.Error("wrong image")
		}
		return []byte(answer), nil
	}), false)
	turn := uuid.New()
	p.send("utterance", fields{"turn": turn, "text": "看一下"})
	p.recv("expression.set")
	request := p.recv("capture")
	media := p.connect("media", p.token)
	for i := 1; i <= 4; i++ {
		f := fields{"type": "frame", "v": 1, "session": p.sid, "id": uuid.New(), "turn": turn, "seq": i, "ref": request["id"], "data": jpegData.Bytes(), "lens": "front", "captured": 100 + time.Since(p.start).Seconds(), "geometry": fields{"world": uuid.New(), "tracking": "front", "width": 8, "height": 8}}
		switch i {
		case 1:
			f["ref"] = uuid.New()
			f["data"] = []byte("bad")
		case 2:
			f["captured"] = 90
		case 3:
			f["lens"] = "world"
		}
		if err := wsjson.Write(p.ctx, media, f); err != nil {
			t.Fatal(err)
		}
	}
	if p.recv("speak")["text"] != "蓝杯在左边" {
		t.Fatal("no answer")
	}
	p.recv("done")
	p.send("utterance", fields{"turn": turn, "text": "repeat"})
	p.send("utterance", fields{"turn": uuid.New(), "text": "刚才呢"})
	p.recv("expression.set")
	if p.recv("speak")["text"] != "你好" {
		t.Fatal("followup")
	}
	p.recv("done")
}

func TestStopDuringInference(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	p := setup(t, fake(func(ctx context.Context, _ *prompt, _ input, _ [][]byte) ([]byte, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return []byte(direct), nil
	}), false)
	p.send("utterance", fields{"turn": uuid.New(), "text": "说话"})
	p.recv("expression.set")
	select {
	case <-started:
	case <-p.ctx.Done():
		t.Fatal("inference didn't start")
	}
	id := p.send("stop", fields{})
	if p.recv("stop.ack")["ref"] != id.String() {
		t.Fatal("wrong ack")
	}
	select {
	case <-stopped:
	case <-p.ctx.Done():
		t.Fatal("model not cancelled")
	}
	p.send("heartbeat", fields{})
	p.recv("status")
}

func TestCloudConsentAndCaptureCancellation(t *testing.T) {
	p := setup(t, fake(func(_ context.Context, _ *prompt, i input, _ [][]byte) ([]byte, error) {
		if i.Text != "allowed" {
			t.Error("cloud disclosure")
		}
		return []byte(observe), nil
	}), true)
	p.send("utterance", fields{"turn": uuid.New(), "text": "private"})
	p.recv("speak")
	p.recv("done")
	h := fields{"lens": "front", "cloud": true, "camera": true}
	p.send("heartbeat", h)
	if p.recv("status")["cloud"] != true {
		t.Fatal("opt-in ignored")
	}
	for _, kind := range []string{"cancel", "capture.failed", "revoke"} {
		turn := uuid.New()
		p.send("utterance", fields{"turn": turn, "text": "allowed"})
		p.recv("expression.set")
		ref := p.recv("capture")["id"]
		if kind == "revoke" {
			h["cloud"] = false
			p.send("heartbeat", h)
			p.recv("done")
			if p.recv("status")["cloud"] != false {
				t.Fatal("cloud still enabled")
			}
		} else {
			p.send(kind, fields{"turn": turn, "ref": ref})
			if kind == "capture.failed" {
				p.recv("speak")
				p.recv("done")
			}
		}
	}
}

func TestPairExpiry(t *testing.T) {
	g := gateway{dir: t.TempDir()}
	code, err := issue(g.dir)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-6 * time.Minute)
	if err = os.Chtimes(filepath.Join(g.dir, "pair"), old, old); err != nil {
		t.Fatal(err)
	}
	if g.redeem(code) != "" {
		t.Fatal("expired code accepted")
	}
}

func TestIgnoresBackgroundWithoutRemembering(t *testing.T) {
	p := setup(t, fake(func(ctx context.Context, p *prompt, i input, _ [][]byte) ([]byte, error) {
		if i.Text == "background" {
			return []byte(`{"kind":"ignore"}`), nil
		}
		if len(i.Recent) > 0 {
			t.Error("ignored input leaked into history")
		}
		return []byte(direct), nil
	}), false)
	p.send("utterance", fields{"turn": uuid.New(), "text": "background"})
	p.recv("expression.set")
	p.recv("done")
	p.send("utterance", fields{"turn": uuid.New(), "text": "hello"})
	p.recv("expression.set")
	p.recv("speak")
	p.recv("done")
}
