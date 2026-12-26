package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fake func(context.Context, *prompt, input, [][]byte) ([]byte, error)

func (f fake) decide(ctx context.Context, p *prompt, i input, b [][]byte) ([]byte, error) {
	return f(ctx, p, i, b)
}

const observe = `{"kind":"call","name":"observe","arguments":{}}`
const answer = `{"kind":"answer","text":"蓝杯在左边","outcome":"success","evidence":["F1"]}`
const direct = `{"kind":"answer","text":"你好","outcome":"success","evidence":[]}`

func TestToolBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outputs []string
		want    string
		saved   bool
	}{
		{"dialogue", []string{direct}, "你好", true},
		{"clarification", []string{`{"kind":"ask_user","question":"哪一只？","missing":"目标"}`}, "哪一只？", true},
		{"ignore", []string{`{"kind":"ignore"}`}, "", false},
		{"capture", []string{observe, answer}, "蓝杯在左边", true},
		{"history", []string{`{"kind":"call","name":"search_memory","arguments":{"query":"猫"}}`, `{"kind":"answer","text":"刚才在门边","outcome":"success","evidence":["H1"]}`}, "刚才在门边", true},
		{"device", []string{`{"kind":"call","name":"get_device_status","arguments":{}}`, `{"kind":"answer","text":"前置","outcome":"success","evidence":["D1"]}`}, "前置", true},
		{"fake ref", []string{answer}, "这次没有", false},
		{"old frame", []string{observe, observe, answer}, "这次没有", false},
		{"motion", []string{`{"kind":"call","name":"navigate_to","arguments":{"target_id":"V2"}}`}, "这次没有", false},
		{"extra fields", []string{`{"kind":"call","name":"observe","arguments":{"url":"invalid"}}`}, "这次没有", false},
		{"budget", []string{observe, observe, `{"kind":"call","name":"get_device_status","arguments":{}}`, observe}, "这次没有", false},
		{"no camera", []string{observe}, "这次没有", false},
		{"invalid", []string{`not JSON`, `not JSON`}, "模型回复格式", false},
		{"repaired", []string{`not JSON`, direct}, "你好", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := 0
			history := []exchange{{ID: "H1", Reply: "猫在门边"}, {ID: "H2"}, {ID: "H3"}, {ID: "H4"}, {ID: "H5"}}
			job := task{phone: device{Camera: tc.name != "no camera"}, history: history, capture: func(context.Context) []byte { return testJPEG() }}
			job.engine = fake(func(_ context.Context, _ *prompt, in input, imgs [][]byte) ([]byte, error) {
				if len(imgs) != len(in.Frames) || len(in.Recent) != 4 || in.Remaining != 4-step {
					t.Fatal("invalid context")
				}
				raw := tc.outputs[step]
				step++
				return []byte(raw), nil
			})
			out := job.run(t.Context(), "你好")
			if step != len(tc.outputs) || !strings.HasPrefix(out.text, tc.want) || out.remember != tc.saved || tc.want == "" && out.text != "" {
				t.Fatal(out)
			}
		})
	}
}

func TestPromptReload(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agent.md")
	update := func(v string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := &prompts{file: file}
	if p.load() == nil {
		t.Fatal("missing prompt accepted")
	}
	update(builtin)
	if err := p.load(); err != nil {
		t.Fatal(err)
	}
	start := p.current.Load()
	for _, v := range []string{"", "# Nookonaut v1\n", "wrong format", builtin + strings.Repeat("x", 65536), builtin + strings.Repeat("\r\n", 33000)} {
		update(v)
		if p.load() == nil || p.current.Load() != start {
			t.Fatal("bad edit replaced good prompt")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go p.watch(ctx, 5*time.Millisecond)
	update(builtin + "新版")
	deadline := time.Now().Add(2 * time.Second)
	for p.current.Load().text != builtin+"新版" {
		if time.Now().After(deadline) {
			t.Fatal("no live update")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if start.text != builtin || p.current.Load().version == start.version {
		t.Fatal("snapshot not pinned")
	}
}

func TestModelHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct{ Content json.RawMessage }
		}
		if r.Header.Get("Authorization") != "Bearer secret" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "test" || len(body.Messages) != 2 || !strings.Contains(string(body.Messages[1].Content), "image/jpeg;base64,QQ==") {
			t.Error("bad model request")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}})
	}))
	defer srv.Close()
	c, err := newChat(srv.URL, "secret", "test", "local")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.decide(t.Context(), &prompt{text: builtin}, input{}, [][]byte{{'A'}})
	if err != nil || string(raw) != answer {
		t.Fatal(err, string(raw))
	}
	for _, mode := range []string{"local", "cloud", "other"} {
		if _, err := newChat("http://example.org/api", "", "test", mode); err == nil {
			t.Fatalf("permitted %s", mode)
		}
	}
}

func TestTurnPinsPrompt(t *testing.T) {
	var p prompts
	if err := p.load(); err != nil {
		t.Fatal(err)
	}
	job := task{phone: device{Camera: true}, prompt: p.current.Load()}
	job.capture = func(context.Context) []byte {
		p.current.Store(&prompt{text: "updated"})
		return testJPEG()
	}
	job.engine = fake(func(_ context.Context, active *prompt, in input, _ [][]byte) ([]byte, error) {
		if active.text != builtin {
			t.Fatal("mid-turn change")
		}
		if len(in.Frames) == 0 {
			return []byte(observe), nil
		}
		return []byte(answer), nil
	})
	if !job.run(t.Context(), "看看").remember || p.current.Load().text != "updated" {
		t.Fatal("failed to exercise reload")
	}
}
