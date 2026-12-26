package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/sim"
)

const ask = `{"kind":"ask_user","question":"哪一个杯子？","missing":"颜色"}`
const preference = `{"kind":"call","name":"remember","arguments":{"claim":"preference|钥匙|蓝碗","evidence":["U1"]}}`

func scripted(t *testing.T, steps ...string) model {
	t.Helper()
	i := 0
	return fake(func(_ context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
		if i >= len(steps) {
			t.Errorf("unexpected extra decision: %s", asJSON(in))
			return nil, errors.New("overrun")
		}
		i++
		return []byte(steps[i-1]), nil
	})
}
func envelope(relation, body string) string {
	return fmt.Sprintf(`{"plan":{"relation":%q},"decision":%s}`, relation, body)
}
func assessed(id, target, body string) string {
	return fmt.Sprintf(`{"assessment":{"frame_id":%q,"entity":"蓝杯","place":"茶几","target":%q,"clear":true},"decision":%s}`, id, target, body)
}
func TestGoalLifecycle(t *testing.T) {
	j := task{engine: scripted(t, ask)}
	if out := j.run(t.Context(), "看看杯子"); j.plan.State != waitingUser || out.text != "哪一个杯子？" {
		t.Fatal(out)
	}
	pending := j.plan.snapshot()
	if out := (&task{prior: pending}).run(t.Context(), "继续"); out.text != pending.Question {
		t.Fatal(out)
	}
	k := task{prior: pending, phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: scripted(t, envelope("amend", observe), assessed("F1", "found", answer))}
	if out := k.run(t.Context(), "蓝杯"); !out.remember || k.plan.ID != pending.ID || k.plan.Revision != 2 || k.plan.Missing != "" || len(k.book.Facts) != 1 {
		t.Fatal(out, k.plan, k.book)
	}
	if pending.Missing == "" || pending.Revision != 1 {
		t.Fatal("mutated checkpoint")
	}
	pending.Deadline = time.Now().Add(-time.Second)
	if out := (&task{prior: pending}).run(t.Context(), "继续"); !strings.Contains(out.text, "没有可继续") {
		t.Fatal(out)
	}
}
func TestPauseAmendSideReplaceAndHardStop(t *testing.T) {
	old := startPlan("帮我找猫")
	old.State = paused
	old.Progress = []string{"已检查客厅"}
	cases := []struct {
		text, decision string
		state          phase
		same           bool
	}{
		{"等一下", "", paused, true}, {"电视", `{"kind":"ignore"}`, paused, true},
		{"你查过哪儿了", envelope("side", direct), paused, true},
		{"你查过哪儿了", envelope("side", answer), paused, true},
		{"水杯呢", direct, paused, true}, {"我改主意了", envelope("replace", direct), paused, true},
		{"猫可能在卧室", envelope("amend", ask), waitingUser, true},
		{"别找了，去厨房", envelope("replace", ask), waitingUser, false},
		{"停下", "", cancelled, false}, {"继续", ask, waitingUser, true},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			replies := []string{tc.decision}
			if tc.text == "水杯呢" {
				// The first answer omitted the required relation.
				replies = append(replies, envelope("side", direct))
			}
			j := task{prior: old.snapshot(), engine: scripted(t, replies...)}
			out := j.run(t.Context(), tc.text)
			if j.plan.State != tc.state || (j.plan.ID == old.ID) != tc.same {
				t.Fatal(out, j.plan)
			}
			if tc.same && (!strings.Contains(j.plan.Request, "猫") || j.plan.Progress[0] != "已检查客厅") {
				t.Fatal(j.plan)
			}
			if tc.text == "猫可能在卧室" && (!strings.Contains(j.plan.Request, "卧室") || j.plan.Revision != 2) {
				t.Fatal(j.plan)
			}
			if tc.text == "别找了，去厨房" && j.plan.Intent != "navigate" {
				t.Fatal(j.plan)
			}
		})
	}
	wait := task{prior: old.snapshot()}
	wait.run(t.Context(), "先等一下")
	noise := task{prior: wait.plan, engine: scripted(t, envelope("amend", direct))}
	noise.run(t.Context(), "在卧室")
	if !noise.plan.Hold || noise.plan.State != paused {
		t.Fatal(noise.plan)
	}
}
func TestLateDecisionDoesNotReplaceNewTask(t *testing.T) {
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	p := setup(t, fake(func(ctx context.Context, _ *prompt, i input, _ [][]byte) ([]byte, error) {
		if i.Text == "帮我找猫" {
			close(started)
			<-release
			close(done)
			return []byte(direct), nil
		}
		if i.Text == "别找了，去厨房" {
			return []byte(envelope("replace", ask)), nil
		}
		if i.Interrupted == nil || i.Interrupted.Intent != "navigate" {
			t.Error("lost new objective")
		}
		return []byte(`{"kind":"ignore"}`), nil
	}), false)
	id := uuid.New()
	p.send("utterance", fields{"turn": id, "text": "帮我找猫"})
	p.recv("expression.set")
	select {
	case <-started:
	case <-p.ctx.Done():
		t.Fatal("not started")
	}
	p.send("cancel", fields{"turn": id})
	p.send("utterance", fields{"turn": uuid.New(), "text": "别找了，去厨房"})
	p.recv("expression.set")
	p.recv("speak")
	p.recv("done")
	close(release)
	<-done
	p.send("utterance", fields{"turn": uuid.New(), "text": "噪音"})
	p.recv("expression.set")
	p.recv("done")
	p.send("stop", fields{})
	p.recv("stop.ack")
	p.send("utterance", fields{"turn": uuid.New(), "text": "继续"})
	p.recv("expression.set")
	if !strings.Contains(p.recv("speak")["text"].(string), "没有可继续") {
		t.Fatal("resumed after stop")
	}
	p.recv("done")
}
func TestCameraSamplingAndImageChecks(t *testing.T) {
	var blank bytes.Buffer
	jpeg.Encode(&blank, image.NewGray(image.Rect(0, 0, 8, 8)), nil)
	for _, ok := range []bool{true, false} {
		n := 0
		j := task{phone: device{Camera: true}, capture: func(context.Context) []byte {
			n++
			if ok && n == 2 {
				return testJPEG()
			}
			return blank.Bytes()
		}, engine: scripted(t, assessed("F1", "found", answer))}
		out := j.run(t.Context(), "看看蓝杯")
		if n != 2 || out.remember != ok || (len(j.book.Facts) == 1) != ok {
			t.Fatal(n, out, j.book)
		}
	}
	j := task{phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: scripted(t,
		`{"kind":"call","name":"inspect_frame","arguments":{"frame_id":"F1","focus":"visibility"}}`,
		observe, `{"kind":"call","name":"compare_frames","arguments":{"before_id":"F1","after_id":"F2","query":"蓝杯变了吗"}}`, strings.Replace(answer, "F1", "F2", 1))}
	if out := j.run(t.Context(), "看看蓝杯"); !out.remember {
		t.Fatal(out)
	}
}
func TestMemoryToolGuards(t *testing.T) {
	for _, tc := range []struct {
		text, tool string
		accept     bool
	}{
		{"以后找钥匙先看蓝碗", preference, true},
		{"这次找钥匙先看蓝碗", preference, false},
		{"以后找钥匙先看蓝碗", strings.Replace(preference, "蓝碗", "鞋柜", 1), false},
		{"以后找钥匙先看蓝碗", strings.Replace(preference, "U1", "H1", 1), false},
		{"这次别记，以后找钥匙先看蓝碗", preference, false},
	} {
		j := task{engine: scripted(t, tc.tool, direct)}
		out := j.run(t.Context(), tc.text)
		if (len(j.book.Facts) > 0) != tc.accept || out.remember != tc.accept {
			t.Fatal(tc, out, j.book)
		}
		if tc.accept && !strings.Contains(out.text, "本次会话") {
			t.Fatal("false persistence claim")
		}
	}
}
func TestCapabilitiesAndBudgets(t *testing.T) {
	if len(registry.Tools) != 20 {
		t.Fatal("missing contract")
	}
	for _, spec := range registry.Tools {
		if validArgs(spec.Name, []byte(`{"admin":true}`)) {
			t.Fatal(spec.Name)
		}
	}
	for _, tc := range []struct {
		text, intent string
		motion       bool
	}{
		{"厕所在哪儿", "locate", false}, {"去厕所", "navigate", true}, {"如果去厕所怎么走", "explain", false},
		{"不要去厕所", "navigate", false}, {"原地找猫", "search", false}, {"找猫", "search", true}, {"看看周围", "observe", false}, {"刚才呢", "history", false}, {"电量", "device", false},
	} {
		w, _ := sim.New(sim.Scenario{Grid: []string{"."}, Cell: .1})
		j := task{world: w, plan: startPlan(tc.text)}
		if j.plan.Intent != tc.intent || slices.Contains(j.available(&run{}, 4), "navigate_to") != tc.motion {
			t.Fatal(tc, j.plan)
		}
		if len(j.available(&run{}, 1)) != 1 {
			t.Fatal("no budget")
		}
		j.world = nil
		if slices.Contains(j.available(&run{}, 4), "move_distance") {
			t.Fatal("hardware command")
		}
	}
}
func TestSimulationUsesNewRouteAndMemory(t *testing.T) {
	var out bytes.Buffer
	if err := simulate("testdata/hall.json", &out); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	for _, want := range []int{2, 1} {
		var r report
		if err := dec.Decode(&r); err != nil || r.State != succeeded || r.Visits != want || r.Position.X != 4 || r.Facts == 0 {
			t.Fatal(err, r)
		}
	}
	for _, blocked := range []bool{false, true} {
		w, _ := sim.New(sim.Scenario{Grid: []string{".#."}, Cell: .1, Views: []sim.Scene{{Point: sim.Point{}, Hint: "近门", Visible: "储藏室"}, {Point: sim.Point{X: 2}, Hint: "远门", Visible: "厕所"}}})
		j := task{world: w, engine: gridPolicy{"厕所"}, phone: device{Camera: true}}
		if blocked {
			w.Stop()
		}
		j.run(t.Context(), "去厕所")
		if j.plan.State != partial || len(j.book.Facts) != 0 {
			t.Fatal("unreachable", j.plan)
		}
	}
}
func TestM06PhoneGatesAndAdminEraseDuringInference(t *testing.T) {
	dsn := os.Getenv("NOOK_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	db, err := memory.Open(t.Context(), dsn, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	started, release := make(chan struct{}), make(chan struct{})
	p := setupStore(t, fake(func(ctx context.Context, _ *prompt, i input, _ [][]byte) ([]byte, error) {
		switch i.Text {
		case "以后找钥匙先看蓝碗":
			if len(i.Results) == 0 {
				return []byte(preference), nil
			}
			return []byte(direct), nil
		case "上次钥匙在哪":
			if len(i.Hints) != 1 {
				t.Error("expected preference")
			}
			close(started)
			<-release
			return []byte(fmt.Sprintf(`{"kind":"answer","outcome":"success","text":"上次在蓝碗","evidence":[%q]}`, i.Hints[0].ID)), nil
		default:
			if len(i.Hints) != 0 || strings.Contains(asJSON(i), "蓝碗") {
				t.Error("erased record reappeared")
			}
			return []byte(direct), nil
		}
	}), false, db)
	utter := func(s string) { p.send("utterance", fields{"turn": uuid.New(), "text": s}); p.recv("expression.set") }
	l := db.For(digest(p.token))
	for _, enable := range []bool{false, true} {
		p.send("heartbeat", fields{"memory": enable, "camera": true, "lens": "front"})
		status := p.recv("status")
		if status["memory"] != enable || status["cloud"] != false || status["recording"] != false {
			t.Fatal(status)
		}
		utter("以后找钥匙先看蓝碗")
		p.recv("speak")
		p.recv("done")
		b, err := l.Load(t.Context())
		if err != nil || (len(b.Facts) > 0) != enable {
			t.Fatal(err, b)
		}
	}
	utter("上次钥匙在哪")
	select {
	case <-started:
	case <-p.ctx.Done():
		t.Fatal("not started")
	}
	if n, err := db.Erase(t.Context(), "entity", "钥匙"); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	close(release)
	if msg := p.recv("speak")["text"].(string); strings.Contains(msg, "蓝碗") {
		t.Fatal(msg)
	}
	p.recv("done")
	utter("你好")
	p.recv("speak")
	p.recv("done")
}

func TestFollowUpRequiresNewImageAndUpdatesPreviousLocation(t *testing.T) {
	shots := 0
	capture := func(context.Context) []byte { shots++; return testJPEG() }
	j := task{phone: device{Camera: true}, capture: capture, engine: scripted(t, assessed("F1", "found", answer))}
	out := j.run(t.Context(), "看看蓝杯")
	if len(j.book.Facts) != 1 {
		t.Fatal(j.book)
	}
	k := task{book: j.book.Clone(), phone: j.phone, capture: capture, history: []exchange{{ID: "H1", At: time.Now(), User: "看看蓝杯", Reply: out.text}},
		engine: scripted(t, assessed("F1", "empty", `{"kind":"answer","outcome":"success","text":"茶几上已经看不到蓝杯。","evidence":["F1"]}`))}
	k.run(t.Context(), "现在呢")
	if shots != 2 || len(k.book.Facts) != 2 || k.book.Facts[0].Status != "historical" || k.book.Facts[1].Kind != "empty" {
		t.Fatal(shots, k.book)
	}
}
func TestCorrectionAndLocalSuppression(t *testing.T) {
	var b memory.Book
	id, _ := b.Consider(memory.Candidate{Entity: "钥匙", Place: "碗", Kind: "sighting"}, memory.Context{Source: memory.Source{Kind: "frame", Evidence: "F1", Task: "T1", At: time.Now()}, Request: "找钥匙", Focused: true, Confirmed: true})
	forget := fmt.Sprintf(`{"kind":"call","name":"forget","arguments":{"item_id":%q}}`, id)
	j := task{book: b.Clone(), durable: true, engine: scripted(t, forget, direct)}
	out := j.run(t.Context(), "刚才那个不是钥匙，是门禁卡")
	if !j.clearHistory || len(j.book.Facts) != 2 || j.book.Facts[1].Entity != "门禁卡" || j.book.Facts[1].Supersedes != id || j.book.Facts[0].Status != "superseded" {
		t.Fatal(j.book, out)
	}
	for _, durable := range []bool{false, true} {
		j := task{book: b.Clone(), durable: durable, engine: scripted(t, forget, direct)}
		out := j.run(t.Context(), "忘掉钥匙")
		if !j.clearHistory || durable != strings.Contains(out.text, "还没有删除") || durable != (len(j.book.Facts) == 1) || durable != slices.Contains(j.suppressed, id) {
			t.Fatal(durable, out, j)
		}
	}
	j = task{book: b.Clone(), engine: scripted(t, forget)}
	if out := j.run(t.Context(), "忘掉鞋柜"); out.remember || j.book.Changed {
		t.Fatal(out)
	}
}
func TestRestrictMemoryAndCameraEvidence(t *testing.T) {
	for _, tc := range []struct {
		text  string
		steps []string
	}{
		{"现在呢", []string{direct}}, {"去厕所", []string{direct}},
		{"看看蓝杯", []string{`{"kind":"answer","outcome":"partial","text":"蓝杯就在这里","evidence":[]}`}},
		{"找猫", []string{observe, answer}}, {"看看蓝杯", []string{assessed("F2", "found", answer)}},
		{"上次蓝杯在哪", []string{observe}}, {"我手机的电量", []string{direct}},
		{"你好", []string{`{"kind":"answer","outcome":"success","text":"我到了厨房","evidence":[]}`}},
		{"看看蓝杯", []string{`{"plan":{"intent":"dialogue"},"decision":{"kind":"answer","text":"蓝杯在这儿","outcome":"success","evidence":[]}}`}},
	} {
		j := task{phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }, engine: scripted(t, tc.steps...)}
		if out := j.run(t.Context(), tc.text); out.remember || j.plan.State == succeeded || len(j.book.Facts) > 0 {
			t.Error(tc, out)
		}
	}
}
func TestSimulatedNoProgressAndArrivalProof(t *testing.T) {
	for _, tc := range []struct {
		last  string
		state phase
	}{
		{direct, failed},
		{`{"kind":"answer","outcome":"success","text":"我到了厕所","evidence":["F1","A1"]}`, failed},
		{`{"assessment":{"frame_id":"F1","target":"found","entity":"厕所","place":"近门","clear":true},"decision":{"kind":"answer","outcome":"success","text":"我到了厕所","evidence":["F1","A1"]}}`, failed},
		{`{"kind":"call","name":"stop","arguments":{}}`, cancelled},
	} {
		w, _ := sim.New(sim.Scenario{Grid: []string{".."}, Cell: .1, Views: []sim.Scene{{Point: sim.Point{X: 1}, Hint: "近门", Visible: "近门只有洗手池"}}})
		j := task{world: w, phone: device{Camera: true}, engine: scripted(t,
			`{"kind":"call","name":"get_obstacles","arguments":{}}`,
			`{"kind":"call","name":"move_distance","arguments":{"distance_m":0.1,"observation_id":"S2-1"}}`, tc.last)}
		out := j.run(t.Context(), "去厕所")
		if w.Position.X != 1 || j.plan.State != tc.state || len(j.book.Facts) > 0 {
			t.Fatal(tc, out, j.plan, w)
		}
	}
	w, _ := sim.New(sim.Scenario{Grid: []string{"."}, Cell: .1})
	same := `{"kind":"call","name":"get_map","arguments":{}}`
	j := task{world: w, engine: scripted(t, same, same)}
	if out := j.run(t.Context(), "去厕所"); j.plan.State != partial {
		t.Fatal(out)
	}
}
func TestInterruptedObservationIsProgressOnly(t *testing.T) {
	j := task{engine: scripted(t, assessed("F1", "empty", ask)), phone: device{Camera: true}, capture: func(context.Context) []byte { return testJPEG() }}
	j.run(t.Context(), "看看蓝杯")
	if j.plan.State != waitingUser || !strings.Contains(asJSON(j.plan.Progress), "茶几") {
		t.Fatal(j.plan)
	}
	k := task{prior: j.plan.snapshot(), engine: scripted(t, envelope("amend", answer))}
	if out := k.run(t.Context(), "是蓝杯"); out.remember || k.plan.State == succeeded {
		t.Fatal("reused F1", out)
	}
}
