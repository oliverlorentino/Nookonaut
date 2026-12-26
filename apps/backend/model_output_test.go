package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const shapes = "左边是红色圆形，右边是蓝色正方形。"
const flatScene = `{"assessment":{"frame_id":"F1","target":"found"},"kind":"answer","text":"` + shapes + `","evidence":["F1"],"outcome":"success"}`

func TestVisualResponseFormats(t *testing.T) {
	const body = `{"kind":"answer","text":"` + shapes + `","evidence":["F1"],"outcome":"success"}`
	for name, text := range map[string]string{
		"reported":  flatScene,
		"wrapped":   `{"assessment":{"frame_id":"F1","target":"found"},"decision":` + body + `}`,
		"plain":     body,
		"complete":  `{"assessment":{"frame_id":"F1","target":"found","entity":"形状","clear":true},` + body[1:],
		"with_plan": `{"plan":{"intent":"observe","goal":"辨认图形"},` + body[1:],
	} {
		t.Run(name, func(t *testing.T) {
			job := task{phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: scripted(t, observe, text)}
			out := job.run(t.Context(), "画面左右各有什么颜色的什么形状？")
			if job.plan.State != succeeded || out.text != shapes || job.plan.Decisions != 2 || len(job.book.Facts) != 0 {
				t.Fatalf("%+v %+v", job.plan, out)
			}
		})
	}
}

func TestFlatTargetKeepsEvidence(t *testing.T) {
	flat := `{"plan":{"intent":"search","scope":"客厅"},"assessment":{"frame_id":"F1","target":"found","entity":"蓝杯","place":"茶几","clear":true},` + answer[1:]
	job := task{phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: scripted(t, observe, flat)}
	if out := job.run(t.Context(), "帮我找蓝杯"); job.plan.State != succeeded || job.plan.Scope != "客厅" || out.text != "蓝杯在左边" || len(job.book.Facts) != 1 {
		t.Fatalf("%+v %+v", job.plan, out)
	}
}

func TestModelHTTPVisualAnswer(t *testing.T) {
	// Exercise transport and loop together with an OpenAI-compatible response.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content json.RawMessage }
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 ||
			!strings.Contains(string(req.Messages[1].Content), "data:image/jpeg;base64,") {
			t.Error("missing visual input")
			http.Error(w, "bad request", 400)
			return
		}
		json.NewEncoder(w).Encode(fields{"choices": []fields{{"message": fields{"content": flatScene}}}})
	}))
	defer srv.Close()
	chat, err := newChat(srv.URL, "", "test", "local")
	if err != nil {
		t.Fatal(err)
	}
	job := task{phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: chat, prompt: &prompt{text: builtin}}
	out := job.run(t.Context(), "看看画面左右各有什么颜色的什么形状？")
	if out.text != shapes || job.plan.Decisions != 1 || job.plan.State != succeeded || len(job.book.Facts) != 0 {
		t.Fatal(out, job.plan)
	}
}

func TestUnsafeResponses(t *testing.T) {
	for name, raw := range map[string]string{
		"missing_ref":               strings.Replace(flatScene, `["F1"]`, `[]`, 1),
		"wrong_ref":                 strings.Replace(flatScene, `["F1"]`, `["F2"]`, 1),
		"wrong_frame":               strings.Replace(flatScene, `"frame_id":"F1"`, `"frame_id":"F2"`, 1),
		"mixed":                     `{"decision":` + observe + `,` + flatScene[1:],
		"unknown":                   `{"name":"observe",` + flatScene[1:],
		"mixed_call":                `{"assessment":{"frame_id":"F1","target":"found","entity":"形状","clear":true},` + observe[1:],
		"flat_tool":                 `{"plan":{"intent":"observe"},` + observe[1:],
		"bad_args":                  `{"decision":{"kind":"call","name":"observe","arguments":{"extra":true}}}`,
		"motion":                    `{"decision":{"kind":"call","name":"rotate","arguments":{"angle_rad":0.2}}}`,
		"duplicate":                 `{"kind":"answer","kind":"call","name":"observe","arguments":{}}`,
		"duplicate_tool":            `{"decision":{"kind":"call","name":"rotate","name":"observe","arguments":{}}}`,
		"case_variant":              `{"decision":{"kind":"call","Name":"observe","arguments":{}}}`,
		"conflicting_assessment":    strings.Replace(flatScene, `"target":"found"`, `"target":"unknown"`, 1),
		"missing_entity_with_place": strings.Replace(flatScene, `"target":"found"`, `"target":"found","place":"茶几"`, 1),
		"plan_unknown":              `{"plan":{"drive":true},` + flatScene[1:],
		"nested_extra":              `{"decision":{"kind":"answer","text":"ok","outcome":"success","evidence":["F1"],"name":"stop"}}`,
		"duplicate_args":            `{"kind":"call","name":"inspect_frame","arguments":{"frame_id":"F2","frame_id":"F1","focus":"room"}}`,
		"null":                      `{"decision":null,` + flatScene[1:],
		"stale_entity":              `{"assessment":{"frame_id":"F2","target":"found","entity":"形状","clear":true},` + answer[1:],
		"invalid_entity_ref":        `{"assessment":{"frame_id":"F1","target":"found","entity":"形状","clear":true},` + strings.Replace(answer[1:], "F1", "F2", 1),
		"trailing":                  flatScene + observe,
	} {
		t.Run(name, func(t *testing.T) {
			n := 0
			want := 2
			switch name {
			case "bad_args", "motion", "stale_entity", "invalid_entity_ref":
				// Unavailable tools and evidence failures are terminal.
				want = 1
			}
			job := task{phone: device{Camera: true}, capture: func(context.Context) []byte { n++; return testJPEG() }, engine: scripted(t, raw, raw)}
			out := job.run(t.Context(), "看看画面")
			if job.plan.State != failed || n != 1 || job.plan.Decisions != want || job.plan.FormatRetries != want-1 || out.remember || len(job.book.Facts) != 0 {
				t.Fatalf("unexpected side effect: %+v %+v captures=%d", job.plan, out, n)
			}
		})
	}
}

func TestSceneDoesNotConfirmSearch(t *testing.T) {
	for name, steps := range map[string][]string{
		"search": {observe, flatScene},
		"unseen": {flatScene},
		"stale":  {observe, observe, flatScene},
	} {
		t.Run(name, func(t *testing.T) {
			text := "画面左右各有什么颜色的什么形状？"
			if name == "search" {
				text = "帮我找蓝杯"
			}
			job := task{phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: scripted(t, steps...)}
			if out := job.run(t.Context(), text); job.plan.State != failed || out.remember || len(job.book.Facts) != 0 {
				t.Fatal(out)
			}
		})
	}
}
