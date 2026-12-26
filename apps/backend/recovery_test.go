package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func (p *phone) say(text string) string {
	p.t.Helper()
	id := uuid.New()
	p.send("utterance", fields{"turn": id, "text": text})
	p.recv("expression.set")
	reply := p.recv("speak")
	if reply["turn"] != id.String() || p.recv("done")["turn"] != id.String() {
		p.t.Fatal("reply attached to wrong turn")
	}
	return reply["text"].(string)
}

// Exercise the phone protocol, turn ownership and real chat adapter. Only the
// provider is scripted, including an invalid HTTP 200 envelope.
func TestClarificationRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, reply, want string
		status, calls     int
	}{
		{"malformed decision", `{"decision":{}}`, "格式", 200, 2},
		{"missing relation", direct, "格式", 200, 2},
		{"unknown relation", envelope("maybe", direct), "格式", 200, 2},
		{"invalid envelope", "", "格式", 200, 2},
		{"unavailable", "", "模型服务", 503, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body struct {
					Messages []struct{ Content json.RawMessage }
				}
				var parts []struct{ Text string }
				var in input
				if json.NewDecoder(req.Body).Decode(&body) != nil || len(body.Messages) != 2 ||
					json.Unmarshal(body.Messages[1].Content, &parts) != nil || len(parts) != 1 || json.Unmarshal([]byte(parts[0].Text), &in) != nil {
					t.Error("missing chat request")
					w.WriteHeader(400)
					return
				}
				reply := direct
				switch in.Text {
				case "帮我找杯子":
					reply = ask
				case "蓝色的":
					n := calls.Add(1)
					if in.Interrupted == nil || in.Interrupted.Missing != "颜色" || n > 2 ||
						n == 2 && (!strings.Contains(asJSON(in.Results), "protocol_error") || in.Remaining != 3) {
						t.Errorf("wrong recovery context: %s", asJSON(in))
					}
					w.WriteHeader(tc.status)
					if tc.reply == "" {
						w.Write([]byte("bad response"))
						return
					}
					reply = tc.reply
				case "你好":
					if in.Interrupted != nil || in.Plan.Request != "你好" || len(in.Recent) != 0 {
						t.Error("failed task leaked into new turn")
					}
				default:
					t.Error("unexpected model turn", in.Text)
				}
				json.NewEncoder(w).Encode(fields{"choices": []fields{{"message": fields{"content": reply}}}})
			}))
			defer server.Close()
			m, err := newChat(server.URL, "", "test", "local")
			if err != nil {
				t.Fatal(err)
			}
			p := setup(t, m, false)
			if p.say("帮我找杯子") != "哪一个杯子？" {
				t.Fatal("missing clarification")
			}
			if got := p.say("蓝色的"); !strings.Contains(got, tc.want) || strings.Contains(got, "听清") || int(calls.Load()) != tc.calls {
				t.Errorf("response %q, calls %d", got, calls.Load())
			}
			if got := p.say("继续"); !strings.Contains(got, "没有可继续") {
				t.Errorf("old task still live: %q", got)
			}
			if got := p.say("你好"); got != "你好" {
				t.Fatalf("still stuck: %q", got)
			}
		})
	}
}

func TestClarificationRetryResumesOnce(t *testing.T) {
	old := startPlan("帮我找杯子")
	old.State, old.Missing, old.Question, old.Decisions = waitingUser, "颜色", "哪一个杯子？", 2
	captures := 0
	replies := scripted(t, "not JSON", envelope("amend", observe), assessed("F1", "found", answer))
	job := task{prior: old, phone: device{Camera: true},
		capture: func(context.Context) []byte { captures++; return testJPEG() },
		engine: fake(func(ctx context.Context, p *prompt, in input, imgs [][]byte) ([]byte, error) {
			if len(imgs) > 0 && (in.Interrupted != nil || strings.Contains(asJSON(in.Results), "protocol_error")) {
				t.Fatal("resolved clarification requested a second time")
			}
			return replies.decide(ctx, p, in, imgs)
		})}
	out := job.run(t.Context(), "蓝杯")
	if out.text != "蓝杯在左边" || job.plan.State != succeeded || job.plan.ID != old.ID || job.plan.Revision != 2 ||
		job.plan.Decisions != 5 || job.plan.FormatRetries != 1 || captures != 1 || old.Decisions != 2 || old.Missing != "颜色" {
		t.Fatal(out, job.plan, captures)
	}
}

func TestMalformedAnswerReusesFrame(t *testing.T) {
	captures := 0
	job := task{phone: device{Camera: true},
		capture: func(context.Context) []byte { captures++; return testJPEG() },
		engine:  scripted(t, observe, `{"decision":`, answer)}
	out := job.run(t.Context(), "蓝杯呢")
	if out.text != "蓝杯在左边" || captures != 1 || job.plan.Decisions != 3 {
		t.Fatal(out, captures, job.plan)
	}
}

func TestCasualQuestionUsesHistoryNotInterruptedTask(t *testing.T) {
	p := setup(t, fake(func(_ context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
		if in.Interrupted != nil {
			t.Error("chat created a resumable job")
		}
		if in.Text == "讲个故事" {
			return []byte(`{"kind":"ask_user","question":"想听什么故事？","missing":"主题"}`), nil
		}
		if len(in.Recent) != 1 || in.Recent[0].Reply != "想听什么故事？" {
			t.Error("lost chat context")
		}
		return []byte(direct), nil
	}), false)
	if p.say("讲个故事") != "想听什么故事？" || p.say("小熊的") != "你好" {
		t.Fatal("follow-up stuck")
	}
}

func TestStopDuringClarificationRetry(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	p := setup(t, fake(func(ctx context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
		if in.Text == "帮我找杯子" {
			return []byte(ask), nil
		}
		if len(in.Results) == 0 {
			return []byte("bad JSON"), nil
		}
		close(started)
		<-ctx.Done()
		close(ended)
		// Simulate a provider that still delivers a late, valid tool call.
		return []byte(envelope("amend", observe)), nil
	}), false)
	p.say("帮我找杯子")
	p.send("utterance", fields{"turn": uuid.New(), "text": "蓝色的"})
	p.recv("expression.set")
	select {
	case <-started:
	case <-p.ctx.Done():
		t.Fatal("retry never started")
	}
	id := p.send("stop", fields{})
	if p.recv("stop.ack")["ref"] != id.String() {
		t.Fatal("missing stop ack")
	}
	select {
	case <-ended:
	case <-p.ctx.Done():
		t.Fatal("retry was not cancelled")
	}
	if got := p.say("继续"); !strings.Contains(got, "没有可继续") {
		t.Fatal(got)
	}
}

func TestChatInterruptedBeforeReply(t *testing.T) {
	started := make(chan struct{})
	p := setup(t, fake(func(ctx context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
		if in.Text == "讲个故事" {
			close(started)
			<-ctx.Done()
			return []byte(ask), nil
		}
		if in.Interrupted != nil {
			t.Error("cancelled chat leaked into next turn")
		}
		return []byte(direct), nil
	}), false)
	p.send("utterance", fields{"turn": uuid.New(), "text": "讲个故事"})
	p.recv("expression.set")
	select {
	case <-started:
	case <-p.ctx.Done():
		t.Fatal("chat never started")
	}
	if p.say("你好") != "你好" {
		t.Fatal("interruption blocked")
	}
}

func TestGatewayTimeoutClearsPendingTask(t *testing.T) {
	previous := gatewayDeadline
	gatewayDeadline = 150 * time.Millisecond
	t.Cleanup(func() { gatewayDeadline = previous })
	p := setup(t, fake(func(ctx context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
		if in.Text == "帮我找杯子" {
			return []byte(ask), nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}), false)
	if p.say("帮我找杯子") != "哪一个杯子？" || !strings.Contains(p.say("蓝色的"), "超时") ||
		!strings.Contains(p.say("继续"), "没有可继续") {
		t.Fatal("turn deadline left a stale checkpoint")
	}
}

func TestClarificationRetryLimits(t *testing.T) {
	old := startPlan("帮我找杯子")
	old.State, old.Missing = waitingUser, "颜色"
	for _, tc := range []struct {
		name               string
		decisions, retries int
		responses          []string
	}{
		{"last decision", 19, 0, []string{"bad"}},
		{"task retry budget spent", 3, 3, []string{"bad"}},
		{"side question failed", 1, 0, []string{envelope("side", `{"kind":"call","name":"get_device_status","arguments":{}}`), "bad", "bad"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := task{prior: old.snapshot(), engine: scripted(t, tc.responses...)}
			j.prior.Decisions, j.prior.FormatRetries = tc.decisions, tc.retries
			out := j.run(t.Context(), "手机的电量呢")
			if j.plan.State != failed || out.remember || !strings.Contains(out.text, "格式") || j.plan.Decisions != len(tc.responses) {
				t.Fatal(out, j.plan)
			}
		})
	}
}
