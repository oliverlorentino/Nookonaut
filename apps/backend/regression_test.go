package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCannotClaimSightWithoutObservation(t *testing.T) {
	job := task{engine: fake(func(_ context.Context, _ *prompt, i input, images [][]byte) ([]byte, error) {
		return []byte(`{"kind":"answer","text":"蓝杯还在茶几上","outcome":"success","evidence":[]}`), nil
	})}
	out := job.run(t.Context(), "努克，看看蓝杯现在还在茶几上吗？")
	if out.remember || strings.Contains(out.text, "还在茶几上") {
		t.Fatalf("unverified visual answer %+v", out)
	}
}
func TestNoiseThenResumeRestoresObjective(t *testing.T) {
	p := setup(t, fake(func(_ context.Context, _ *prompt, i input, _ [][]byte) ([]byte, error) {
		switch i.Text {
		case "电视对白":
			return []byte(`{"kind":"ignore"}`), nil
		case "继续":
			if !strings.Contains(asJSON(i), "水杯") {
				t.Error("lost objective after interruption")
			}
		}
		return []byte(observe), nil
	}), false)
	for _, text := range []string{"帮我看看水杯", "电视对白", "继续"} {
		p.send("utterance", fields{"turn": uuid.New(), "text": text})
		p.recv("expression.set")
		if text == "电视对白" {
			p.recv("done")
		} else {
			p.recv("capture")
		}
	}
	p.send("stop", fields{})
	p.recv("stop.ack")
}
func asJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
