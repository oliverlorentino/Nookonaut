package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type exchange struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	User  string    `json:"user"`
	Reply string    `json:"reply"`
}

type input struct {
	Text      string     `json:"text"`
	Recent    []exchange `json:"recent"`
	Available []string   `json:"available"`
	Remaining int        `json:"steps_left"`
	Frames    []string   `json:"frames"`
	Results   []any      `json:"results"`
}

type device struct {
	Lens    string   `json:"lens"`
	Camera  bool     `json:"camera"`
	Battery *float64 `json:"battery,omitempty"`
}

type outcome struct {
	text     string
	remember bool
}

type task struct {
	engine  model
	prompt  *prompt
	history []exchange
	phone   device
	capture func(context.Context) []byte
}

func strict(raw []byte, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}

func validText(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max
}

func (t task) run(ctx context.Context, text string) outcome {
	in := input{Text: text, Recent: t.history[max(0, len(t.history)-4):]}
	evidence := map[string]bool{}
	for _, item := range in.Recent {
		evidence[item.ID] = true
	}
	var images [][]byte
	statusRead, searched := false, false
	bad := outcome{text: "这次没有得到可靠的结果，请换个说法再试。"}
	for step := 1; step <= 4; step++ {
		if ctx.Err() != nil {
			return outcome{}
		}
		in.Remaining = 5 - step
		in.Available = []string{}
		if step < 4 {
			if t.phone.Camera && len(images) < 2 {
				in.Available = append(in.Available, "observe")
			}
			if !statusRead {
				in.Available = append(in.Available, "get_device_status")
			}
			if len(t.history) > 0 && !searched {
				in.Available = append(in.Available, "search_memory")
			}
		}
		raw, err := t.engine.decide(ctx, t.prompt, in, images)
		if err != nil {
			return outcome{text: "我暂时连不上模型，请检查模型服务和设置。"}
		}
		var tag struct{ Kind string }
		if json.Unmarshal(raw, &tag) != nil {
			return bad
		}
		switch tag.Kind {
		case "ignore":
			if step != 1 || !strict(raw, &tag) {
				return bad
			}
			return outcome{}
		case "ask_user":
			var ask struct{ Kind, Question, Missing string }
			if !strict(raw, &ask) || !validText(ask.Question, 160) || !validText(ask.Missing, 80) {
				return bad
			}
			return outcome{ask.Question, true}
		case "answer":
			var a struct {
				Kind, Outcome, Text string
				Evidence            []string
			}
			if !strict(raw, &a) || !validText(a.Text, 2000) || !slices.Contains([]string{"success", "partial", "failed"}, a.Outcome) || a.Evidence == nil || len(a.Evidence) > 8 {
				return bad
			}
			used := map[string]bool{}
			for _, ref := range a.Evidence {
				if !evidence[ref] || used[ref] {
					return bad
				}
				used[ref] = true
			}
			if n := len(images); n > 0 && a.Outcome == "success" && !used[in.Frames[n-1]] {
				return bad
			}
			return outcome{a.Text, a.Outcome != "failed"}
		case "call":
			var call struct {
				Kind, Name string
				Arguments  json.RawMessage
			}
			if !strict(raw, &call) || !slices.Contains(in.Available, call.Name) || !bytes.HasPrefix(call.Arguments, []byte("{")) {
				return bad
			}
			if call.Name != "search_memory" && !strict(call.Arguments, &struct{}{}) {
				return bad
			}
			switch call.Name {
			case "observe":
				img := t.capture(ctx)
				if len(img) == 0 {
					return outcome{text: "没拿到新的画面，请检查相机或换个角度再试。"}
				}
				images = append(images, img)
				ref := fmt.Sprintf("F%d", len(images))
				evidence[ref] = true
				in.Frames = append(in.Frames, ref)
				in.Results = append(in.Results, map[string]string{"observe": ref})
			case "get_device_status":
				statusRead = true
				evidence["D1"] = true
				in.Results = append(in.Results, map[string]any{"id": "D1", "status": t.phone, "state": "stationary"})
			case "search_memory":
				var q struct{ Query string }
				if !strict(call.Arguments, &q) || !validText(q.Query, 160) {
					return bad
				}
				searched = true
				found := []exchange{}
				for i := len(t.history) - 1; i >= 0 && len(found) < 5; i-- {
					item := t.history[i]
					if strings.Contains(item.User+" "+item.Reply, q.Query) {
						found = append(found, item)
						evidence[item.ID] = true
					}
				}
				in.Results = append(in.Results, map[string]any{"search_memory": found})
			}
		default:
			return bad
		}
	}
	return bad
}
