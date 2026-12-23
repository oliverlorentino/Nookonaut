package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Use real WebSockets, the chat completions adapter and Postgres. The only
// scripted boundary is the external provider's JSON response.
func TestReconnectionWithModelAndPostgres(t *testing.T) {
	dsn := os.Getenv("NOOK_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	home := uuid.NewString()
	t.Setenv("NOOK_DATABASE_URL", dsn)
	t.Setenv("NOOK_HOME_ID", home)
	db, err := database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content json.RawMessage }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 {
			t.Error("bad envelope")
			http.Error(w, "request", 400)
			return
		}
		var parts []struct{ Text string }
		var in struct {
			input
			Tools []toolSpec
		}
		if json.Unmarshal(body.Messages[1].Content, &parts) != nil || len(parts) != 1 || json.Unmarshal([]byte(parts[0].Text), &in) != nil {
			t.Error("bad model context")
			http.Error(w, "request", 400)
			return
		}
		for _, tool := range in.Tools {
			if tool.Name == "move_distance" || tool.Name == "navigate_to" {
				t.Error("physical tool on phone")
			}
		}
		if !in.Durable || len(in.Tools) == 0 {
			t.Error("missing capability data")
		}
		var reply string
		switch in.Text {
		case "以后找钥匙先看蓝碗":
			reply = preference
			if len(in.Results) > 0 {
				reply = `{"kind":"answer","text":"已记录","outcome":"success","evidence":[]}`
			}
		case "上次钥匙在哪":
			if len(in.Recent) != 0 || len(in.Hints) != 1 || in.Hints[0].Use != "preference" {
				t.Error("reconnect lost evidence or retained chat")
				http.Error(w, "memory", 400)
				return
			}
			reply = `{"kind":"answer","text":"你说过先看蓝碗","outcome":"success","evidence":["` + in.Hints[0].ID + `"]}`
		default:
			if strings.Contains(parts[0].Text, "蓝碗") {
				t.Error("deleted material escaped")
			}
			reply = direct
		}
		json.NewEncoder(w).Encode(fields{"choices": []fields{{"message": fields{"content": reply}}}})
	}))
	t.Cleanup(srv.Close)
	m, err := newChat(srv.URL, "", "local", "local")
	if err != nil {
		t.Fatal(err)
	}
	p := setupStore(t, m, false, db)
	check := func(text, want string) {
		p.send("utterance", fields{"turn": uuid.New(), "text": text})
		p.recv("expression.set")
		if got := p.recv("speak")["text"]; got != want {
			t.Fatalf("%v != %q", got, want)
		}
		p.recv("done")
	}
	p.send("heartbeat", fields{"memory": true})
	p.recv("status")
	check("以后找钥匙先看蓝碗", "已记录")
	p.ws.CloseNow()
	p.sid = uuid.New()
	p.ws = p.connect("control", p.token)
	p.send("hello", fields{"memory": true})
	p.recv("ready")
	check("上次钥匙在哪", "你说过先看蓝碗")
	if err := erase([]string{"entity", "钥匙"}); err != nil {
		t.Fatal(err)
	}
	check("你好", "你好")
}
