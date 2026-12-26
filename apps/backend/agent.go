package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/motion"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/sim"
)

type exchange struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	User  string    `json:"user"`
	Reply string    `json:"reply"`
}
type input struct {
	Motion      map[string]any `json:"motion_state,omitempty"`
	Text        string         `json:"text"`
	Recent      []exchange     `json:"recent"`
	Available   []string       `json:"available"`
	Remaining   int            `json:"steps_left"`
	Frames      []string       `json:"frames"`
	Results     []any          `json:"results"`
	Plan        *Plan          `json:"task"`
	Interrupted *Plan          `json:"interrupted,omitempty"`
	Hints       []memory.Hit   `json:"memory,omitempty"`
	Durable     bool           `json:"long_term"`
	Search      *searchOptions `json:"search_options,omitempty"`
	Simulated   bool           `json:"grid_simulation"`
}
type searchOptions struct {
	Checked    []string               `json:"checked"`
	Correction string                 `json:"format_reminder,omitempty"`
	Here       string                 `json:"current_place"`
	Next       []navigation.Candidate `json:"unvisited"`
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
type platform interface {
	Begin(string)
	Ready() bool
	Viewpoints() []navigation.Candidate
	Place() string
	Stop()
	Call(context.Context, string, json.RawMessage) navigation.Result
}
type task struct {
	atlas        *atlasSession
	legacy       bool
	fresh        func(context.Context) bool
	guard        *motion.Guard
	ledger       motion.Ledger
	engine       model
	prompt       *prompt
	history      []exchange
	phone        device
	capture      func(context.Context) []byte
	prior, plan  *Plan
	checkpoint   func(*Plan)
	world        platform
	book         memory.Book
	durable      bool
	clearHistory bool
	suppressed   []string
	trace        func(event)
}
type event struct {
	CallID    string  `json:"call_id,omitempty"`
	Operation string  `json:"operation_id,omitempty"`
	Evidence  string  `json:"evidence_id,omitempty"`
	Actual    float64 `json:"actual_m,omitempty"`
	Stopped   bool    `json:"stopped,omitempty"`
	Task      string  `json:"task"`
	Revision  int     `json:"revision"`
	Step      int     `json:"step"`
	Tool      string  `json:"tool"`
	State     phase   `json:"state"`
}
type run struct {
	exactOK       bool
	reviewID      string
	focus         string
	focusFrom     string
	viewNotes     map[string]string
	current       event
	in            input
	evidence      map[string]bool
	frames        []frameInfo
	imgs          [][]byte
	requiredFrame string
	attempts      int
	retried       bool
	lastCall      string
	changed       bool
	action        string
	assessment    *assessment
}

func strict(raw []byte, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}
func validText(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max
}

func (t *task) complete(state phase, msg string) outcome {
	t.mark(state, "")
	// A pending task already carries the question. Do not reintroduce it
	// through recent history after cancellation or failed clarification.
	remember := state == succeeded || state == partial || state == waitingUser && !t.plan.resumable()
	return outcome{text: msg, remember: !t.plan.Private && remember}
}
func (t *task) pause(old *Plan, msg string) outcome {
	t.plan = old.snapshot()
	if t.plan != nil {
		t.mark(paused, "")
	}
	return outcome{text: msg}
}
func (t *task) begin(text string) (outcome, bool) {
	if t.plan == nil {
		t.plan = startPlan(text)
	}
	cmd := command(text)
	if slices.Contains([]string{"停", "停车", "停下", "停止", "别动", "算了", "取消", "取消任务", "不用找了"}, cmd) {
		if t.world != nil {
			t.world.Stop()
		}
		return t.complete(cancelled, "已取消。"), true
	}
	if !t.prior.live() {
		t.prior = nil
		if resume(text) {
			return t.complete(failed, "没有可继续的任务。"), true
		}
		return outcome{}, false
	}
	if has(cmd, "等一下", "等会", "先停一下", "暂停", "先等等") {
		t.prior.Hold = true
		return t.pause(t.prior, "好，我先等你。"), true
	}
	if resume(text) {
		t.plan = continued(t.prior)
		if t.plan.Missing != "" {
			return t.complete(waitingUser, t.plan.Question), true
		}
	}
	return outcome{}, false
}

func (t *task) applyProposal(a *proposal, text string) bool {
	if t.prior != nil && !resume(text) {
		relation := ""
		if a != nil {
			relation = a.Relation
		}
		if relation == "" && t.prior.Request == text {
			relation = "resume"
		}
		switch relation {
		case "resume", "amend":
			if t.prior.Hold && !has(text, "继续", "恢复", "接着") {
				return false
			}
			// Count all attempts spent resolving the relation, including a
			// format retry. Do not mutate the checkpoint before acceptance.
			attempts, retries := t.plan.Decisions, t.plan.FormatRetries
			t.plan = continued(t.prior)
			t.plan.Private = t.plan.Private || private(text)
			t.plan.NoMotion = t.plan.NoMotion || noMotion(text)
			t.plan.Decisions += attempts
			t.plan.FormatRetries += retries
			if text != t.plan.Request {
				t.plan.Request += "\n" + text
			}
			t.plan.Question = ""
			t.plan.Missing = ""
			if relation == "amend" && has(text, "改找", "说的是", "换成", "改为", "不是", "改成") {
				t.plan.Focus = ""
				t.plan.Progress = nil
				t.plan.Checks = nil
				t.plan.Steps = nil
				t.plan.Goal = text
			}
			if a != nil && relation == "amend" && a.Scope != "" && strings.Contains(text, a.Scope) {
				t.plan.Scope = a.Scope
			}
		case "replace":
			if !has(text, "换成", "改成", "改为", "别找", "算了", "不用", "取消", "换个", "先去", "改找", "新任务") {
				return false
			}
		case "side": // A side question cannot terminate the paused goal.
		default:
			return false
		}
	}
	return t.plan.revise(a)
}

func (t *task) run(ctx context.Context, text string) (out outcome) {
	if out, done := t.begin(text); done {
		return out
	}
	old := t.prior
	if t.world != nil {
		if w, ok := t.world.(*sim.World); ok && t.plan.Intent == "search" {
			for _, view := range w.Views {
				if view.Area != "" && strings.Contains(text, view.Area) {
					t.plan.Scope = view.Area
					break
				}
			}
		}
		t.world.Begin(t.plan.Scope)
		if _, atlas := t.world.(*navigation.Controller); !atlas && t.guard == nil {
			if t.ledger == nil {
				t.ledger = &motion.RAM{}
			}
			g, err := motion.Open(ctx, t.ledger, "simulator", t.plan.ID)
			if err != nil {
				return t.complete(failed, "无法确认动作状态。")
			}
			t.guard = g
			if _, grid := t.world.(*sim.World); grid && t.world.Ready() && g.Arm(ctx, t.plan.ID, true, true) != nil {
				return t.complete(failed, "模拟设备未就绪。")
			}
		}
	}
	if old == nil && len(t.history) > 0 && has(text, "现在呢", "它还在", "再看一眼", "刚才那个", "忘掉这条") {
		last := t.history[len(t.history)-1]
		if time.Since(last.At) < 2*time.Minute && !private(last.User) {
			t.plan.Request = last.User + "\n" + text
		}
	}
	if t.plan.Private {
		t.history = nil
	}
	r := &run{in: input{Text: text, Recent: t.history[max(0, len(t.history)-4):], Interrupted: old.snapshot(), Durable: t.durable, Simulated: t.world != nil}, evidence: map[string]bool{}}
	for _, h := range r.in.Recent {
		r.evidence[h.ID] = true
	}
	t.prepareMemory(r)
	// A clear, single-view request skips a planning round trip.
	if old == nil && t.plan.Intent == "observe" && t.phone.Camera && t.world == nil {
		t.mark(waitingTool, "")
		if !t.observe(ctx, r) {
			return t.complete(failed, "没有拿到清晰的新画面，无法确认现场。")
		}
		t.mark(checking, "observe")
	}
	maxSteps := 4
	if t.world != nil {
		maxSteps = 20
	}
	side := false
	finalRetry := false
	firstResponse := true
	formatRetryStep := 0
	retryFrame := "\x00"
	defer func() {
		if side && t.plan != nil && t.plan.State != cancelled {
			out = t.pause(old, out.text)
		}
	}()
	bad := func() outcome {
		return t.complete(failed, "这次没有得到可靠的结果，请换个说法再试。")
	}
	modelFailure := func(message string) outcome {
		// A failed turn must not reinstall the checkpoint via the side
		// question defer, or the next utterance inherits the same error.
		side = false
		return t.complete(failed, message)
	}
	unresolved := old != nil && !resume(text)

	for step := 1; step <= maxSteps; step++ {
		if ctx.Err() != nil {
			return outcome{}
		}
		if !t.plan.live() {
			return t.complete(partial, "已达到任务时限或决策次数上限。")
		}
		if !unresolved {
			t.mark(deciding, "")
		}
		t.plan.Decisions++
		if !unresolved && t.checkpoint != nil {
			t.checkpoint(t.plan.snapshot())
		}
		r.in.Remaining = min(maxSteps+1-step, 21-t.plan.Decisions)
		if unresolved {
			if !old.live() {
				return t.complete(failed, "原任务已过期，请重新说明目标。")
			}
			r.in.Remaining = min(r.in.Remaining, 21-old.Decisions-t.plan.Decisions)
		}
		r.in.Search = nil
		if b, ok := t.world.(*navigation.Controller); ok {
			if t.capture != nil && (t.plan.Intent == "search" || t.plan.Intent == "navigate") {
				if has(t.plan.Request, "来我这里", "来我这儿", "到我这里", "来我身边", "跟着我", "过来找我") || t.phone.Lens == "front" {
					t.plan.NoMotion = true
				}

				if !t.plan.NoMotion && !unresolved && b.Ready() {
					_ = b.Preflight(ctx)
				}
				r.in.Motion = b.Snapshot()
				if !t.legacy && r.requiredFrame != "" && !t.plan.NoMotion && precisionName(t.plan.Request) == "" {
					r.in.Motion["choices"] = b.Choices(!r.lowDetail())
				}
				if r.requiredFrame != "" && b.Ready() && !t.plan.NoMotion {
					r.in.Motion["spatial"] = b.Spatial()
					if r.focus != "" {
						r.in.Motion["agent_focus"] = fields{"from_frame": r.focusFrom, "objective": r.focus}
					}
					if len(r.viewNotes) > 0 {
						r.in.Motion["prior_visual_hypotheses"] = r.viewNotes
					}
				}
				if r.lowDetail() {
					r.in.Motion["image_quality"] = "low_detail"
					r.in.Motion["max_forward_m"] = 0.0
				}
				r.in.Motion["frames_left"] = t.frameLimit() - t.plan.FramesUsed
				if r.action != "" {
					r.in.Motion["latest_action_id"] = r.action
				}
			}
		} else if t.world != nil && t.capture != nil && t.plan.Intent == "search" {
			r.in.Search = &searchOptions{Here: t.world.Place(), Next: []navigation.Candidate{}}
			for _, f := range r.frames {
				if f.Place != "" {
					r.in.Search.Checked = append(r.in.Search.Checked, f.Place)
				}
			}
			if finalRetry {
				r.in.Search.Correction = "上次输出不符合协议。本次只返回 assessment 和 decision，不写 plan 或工具。只引用最新 F 和对应 A，不引用历史。不能确认时用 partial。"
			}
			if !t.plan.NoMotion && t.world.Ready() && len(r.frames) < t.frameLimit() && r.in.Remaining > 1 {
				r.in.Search.Next = append(r.in.Search.Next, t.world.Viewpoints()...)
			}
		}
		r.in.Plan = t.plan.snapshot()
		r.in.Available = t.available(r, r.in.Remaining)
		if finalRetry {
			r.in.Available = []string{}
		}
		if t.fresh != nil && !t.fresh(ctx) {
			return t.complete(failed, "记忆已变化，请重新提问。")
		}
		modelInput, attachments := r.forModel()
		if step == formatRetryStep {
			// This hint is only for the next attempt, never a tool result
			// that could cause a later step to repeat a completed action.
			modelInput.Results = append(slices.Clip(modelInput.Results), fields{"protocol_error": "上一条回复格式无效，未执行。重新输出一个含 decision 的 JSON 对象。若有 interrupted，除 ignore 外还须给 plan.relation，补充信息用 amend，独立插话用 side。只用 available 中的工具和已有证据。"})
		}
		raw, err := t.engine.decide(ctx, t.prompt, modelInput, attachments)
		if ctx.Err() != nil {
			return outcome{}
		}
		if err != nil && !errors.Is(err, errModelEnvelope) {
			// Only retry model inference on a frozen, stopped simulator.
			// No tool result is fabricated, and no call is resubmitted.
			if errors.Is(err, context.DeadlineExceeded) && !unresolved && !side &&
				!t.plan.TimeoutRetried && r.in.Remaining > 1 && r.in.Motion["stop_confirmed"] == true {
				end := t.plan.Deadline
				if deadline, ok := ctx.Deadline(); ok && deadline.Before(end) {
					end = deadline
				}
				if time.Until(end) > 16*time.Second {
					t.plan.TimeoutRetried = true
					continue
				}
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return modelFailure("模型服务响应超时，任务已结束。请稍后再试。")
			}
			return modelFailure("模型服务暂时不可用，任务已结束。请稍后再试。")
		}
		if unresolved && !old.live() {
			return t.complete(failed, "原任务已过期，请重新说明目标。")
		}
		if !time.Now().Before(t.plan.Deadline) {
			return t.complete(partial, "任务超时，已停下。")
		}
		d, ok := normalizeDecision(raw, r.in.Available)
		missingRelation := unresolved && d.Kind != "ignore" && old.Request != text && (d.Plan == nil || d.Plan.Relation == "")
		// Atlas and the fixed-camera grid have their own bounded repair
		// rules below. Do not replay a tool, or repair an invalid call.
		conversation := unresolved || side || (r.in.Motion == nil && r.in.Search == nil)
		if conversation && (!ok || missingRelation) {
			if !ok && d.Kind == "call" {
				return modelFailure("这次没有执行操作，模型请求的工具或参数无效。")
			}
			if formatRetryStep == 0 && r.in.Remaining > 1 &&
				t.plan.FormatRetries < 3 && (!unresolved || old.FormatRetries < 3) {
				formatRetryStep = step + 1
				t.plan.FormatRetries++
				continue
			}
			return modelFailure("模型回复格式有误，任务已结束。请重新提问。")
		}
		r.reviewID = ""
		missingReceipt := r.in.Motion != nil && d.Kind == "answer" && d.Answer.Outcome == "success" && r.action != "" && !slices.Contains(d.Answer.Evidence, r.action)
		badSight := r.lowDetail() && (d.Assessment != nil && (d.Assessment.Clear || d.Assessment.Target == "found") || d.Kind == "answer" && d.Answer.Outcome == "success")
		if !ok || !d.matchesFrame(r) || missingReceipt || badSight {
			if r.in.Motion != nil && retryFrame != r.requiredFrame && t.plan.FormatRetries < 3 && !unresolved && !side && r.in.Remaining > 1 {
				retryFrame = r.requiredFrame
				t.plan.FormatRetries++
				r.in.Results = append(r.in.Results, fields{"protocol_error": "上一轮响应无效，未执行。decision.name 填具体工具名，不填 call。重新按 available 决定。还没拍照时可先 observe。调用时可只返回 decision。assessment.target 只能是 found/empty/unknown。请重新看最新图，别沿用猜测。成功须同时引用最新帧与已有的 latest_action_id。"})
				continue
			}
			// A malformed final answer cannot authorize a tool or write a
			// fact. Request one fresh response with all tools withdrawn.
			if !finalRetry && !unresolved && step > 1 && r.in.Remaining > 1 && r.in.Search != nil && len(r.in.Search.Next) == 0 && r.requiredFrame != "" {
				finalRetry = true
				continue
			}
			return bad()
		}
		if firstResponse && d.Kind == "ignore" {
			return t.pause(old, "")
		}
		if unresolved && d.Plan != nil {
			switch d.Plan.Relation {
			case "wait":
				old.Hold = true
				return t.pause(old, "好，我先等你。")
			case "cancel":
				if has(text, "取消", "别找", "算了", "不用") {
					return t.complete(cancelled, "已取消。")
				}
			case "side":
				side = true
			}
		}
		// A categorical sighting and an explicit identity disclaimer
		// cannot jointly become a success or a durable observation.
		if t.plan.Intent == "search" && d.Kind == "answer" && d.Answer.Outcome == "success" &&
			has(d.Answer.Text, "不能确定是不是", "不能确认是不是", "还不能确定", "无法确认", "无法确定", "不确定是不是", "不能完全排除", "疑似", "看不清是不是") {
			d.Answer.Outcome = "partial"
			d.Answer.Text = "发现了可能的线索，但还不能确认是你要找的物品。"
			if d.Assessment != nil {
				d.Assessment.Clear = false
				d.Assessment.Target = "unknown"
			}
		}
		prevScope := t.plan.Scope
		if firstResponse {
			firstResponse = false
			if !t.applyProposal(d.Plan, text) {
				return t.pause(old, "要继续刚才的任务，还是换个目标？")
			}
			unresolved = false
			r.in.Interrupted = nil
			if side {
				t.plan.NoMotion = true
			}
			if !side {
				if old != nil && t.plan.ID == old.ID {
					t.prepareMemory(r)
					r.in.Remaining = min(r.in.Remaining, 21-t.plan.Decisions)
				}
				t.mark(checking, "")
			} else {
				t.checkpoint = nil
			}
		} else if !t.plan.revise(d.Plan) {
			return bad()
		}
		// This note is owned by the model and expires with the run.
		// It cannot select an action, change permissions or prove success.
		if r.in.Motion != nil && !t.plan.Private && r.requiredFrame != "" && d.Plan != nil && validText(d.Plan.Focus, 120) && !memory.Sensitive(d.Plan.Focus) && r.focus != d.Plan.Focus {
			r.focus, r.focusFrom = d.Plan.Focus, r.requiredFrame
			t.plan.Focus = r.focus
		}
		if t.world != nil && prevScope != t.plan.Scope {
			t.world.Begin(t.plan.Scope)
		}
		// The decision and the proposed plan are one unit. A tool withdrawn
		// by the new intent must not execute on the previous capabilities.
		offered := r.in.Available
		r.in.Available = slices.DeleteFunc(t.available(r, r.in.Remaining), func(n string) bool { return !slices.Contains(offered, n) })
		if d.SceneFrame != "" && t.plan.Intent != "dialogue" && t.plan.Intent != "observe" {
			return bad()
		}
		if d.Assessment != nil {
			if r.in.Search != nil && d.Assessment.Clear && d.Assessment.Place != r.in.Search.Here {
				return bad()
			}
			r.assessment = d.Assessment
			if r.in.Motion != nil && !r.lowDetail() && !t.plan.Private && validText(d.Assessment.Place, 40) && !memory.Sensitive(d.Assessment.Place) {
				if r.viewNotes == nil {
					r.viewNotes = map[string]string{}
				}
				r.viewNotes[d.Assessment.Frame] = d.Assessment.Place
			}
			t.noteObservation(r)
			// An old sighting that we explicitly rechecked should not remain
			// the top clue if the search eventually ends at a different stop.
			if r.in.Search != nil && d.Assessment.Target == "empty" && d.Assessment.Clear {
				for _, h := range r.in.Hints {
					if h.Use == "clue" && h.Entity == d.Assessment.Entity && h.Place == d.Assessment.Place {
						t.retainObservation(r)
						break
					}
				}
			}
		}
		r.current = event{Task: t.plan.ID, Revision: t.plan.Revision, Step: step, Tool: d.Kind, State: t.plan.State}
		if t.trace != nil && d.Kind != "call" {
			t.trace(r.current)
		}
		switch d.Kind {
		case "answer":
			result, retry := t.answer(ctx, r, d.Answer, side)
			if retry {
				continue
			}
			return result
		case "ask_user":
			a := d.Ask
			if side {
				return outcome{text: a.Question}
			}
			t.plan.Question = a.Question
			t.plan.Missing = a.Missing
			return t.complete(waitingUser, a.Question)
		case "call":
			c := d.Call
			if !slices.Contains(r.in.Available, c.Name) {
				return bad()
			}
			if c.Name == "stop" {
				if t.world != nil {
					t.world.Stop()
				}
				return t.complete(cancelled, "已停止。")
			}
			var params map[string]any
			json.Unmarshal(c.Args, &params)
			canonical, _ := json.Marshal(params)
			key := c.Name + string(canonical)
			if key == r.lastCall && c.Name != "observe" {
				return t.complete(partial, "没有获得新信息，我先停在这里。")
			}
			r.lastCall = key
			t.mark(waitingTool, "")
			r.current.Tool = c.Name
			r.current.State = waitingTool
			r.current.CallID = fmt.Sprintf("%s/%d/%d", t.plan.ID, t.plan.Revision, step)
			toolCtx, cancelTool := context.WithDeadline(ctx, t.plan.Deadline)
			reason := t.executeTool(toolCtx, r, c)
			cancelTool()
			if r.current.Stopped && r.current.Operation != "" {
				t.plan.LastStop = fmt.Sprintf("第%d版 %s 实测路程 %.3f m 已停稳", t.plan.Revision, c.Name, r.current.Actual)
			}
			if t.trace != nil {
				t.trace(r.current)
			}
			if reason != "" {
				return t.complete(failed, reason)
			}
			t.mark(checking, c.Name)
		default:
			return bad()
		}
	}
	return bad()
}

func (t *task) needsFrame(reply string) bool {
	return slices.Contains(t.plan.Requires, "fresh_frame") || has(reply, "我看到", "我看见", "画面中有", "镜头里有", "我找到了") && t.plan.Intent != "history"
}
func (t *task) supported(r *run, status string, refs []string) bool {
	for _, id := range refs {
		if !r.evidence[id] {
			return false
		}
	}
	if status == "success" && r.lowDetail() {
		return false
	}
	if status != "success" {
		if r.requiredFrame != "" && len(refs) > 0 && !slices.Contains(refs, r.requiredFrame) {
			return false
		}
		return true
	}
	if r.requiredFrame != "" && !slices.Contains(refs, r.requiredFrame) {
		return false
	}
	for _, need := range t.plan.Requires {
		switch need {
		case "fresh_frame":
			if t.plan.Intent == "search" {
				a := r.assessment
				if a == nil || a.Target != "found" || !a.Clear || !validText(a.Place, 40) || !strings.Contains(t.plan.Request, a.Entity) || t.scriptedScene() && !strings.Contains(r.frames[len(r.frames)-1].Scene, a.Entity) {
					return false
				}
			}
			if r.requiredFrame == "" {
				return false
			}
		case "arrival":
			if _, ok := t.world.(*navigation.Controller); ok {
				if !r.exactOK || r.action == "" || !slices.Contains(refs, r.action) || r.requiredFrame == "" || !t.world.Ready() {
					return false
				}
				continue
			}
			if t.world == nil || r.action == "" || r.requiredFrame == "" {
				return false
			}
			if !has(t.plan.Request, "回到起点", "返回起点") {
				a := r.assessment
				if a == nil || !a.Clear || a.Target != "found" || !validText(a.Place, 40) || !strings.Contains(r.frames[len(r.frames)-1].Scene, a.Place) || !strings.Contains(t.plan.Request, a.Entity) || !strings.Contains(r.frames[len(r.frames)-1].Scene, a.Entity) {
					return false
				}
			} else if w, ok := t.world.(*sim.World); !ok || w.Position != w.Origin {
				return false
			}
			if !slices.Contains(refs, r.action) || !t.world.Ready() {
				return false
			}
		case "status":
			if !slices.Contains(refs, "D1") {
				return false
			}
		case "history":
			for _, h := range r.in.Hints {
				if h.Use == "clarify" && slices.Contains(refs, h.ID) {
					return false
				}
			}
			if !slices.ContainsFunc(refs, func(s string) bool { return strings.HasPrefix(s, "H") || strings.HasPrefix(s, "M") }) {
				return false
			}
		case "verified_change":
			if !r.changed {
				return false
			}
		}
	}
	return true
}

// These checks complement typed evidence. They cannot judge arbitrary free
// text, so never promote an answer to a fact without a separate assessment.
func (t *task) safeClaim(r *run, text, status string, refs []string) bool {
	if (t.plan.Intent == "history" || t.plan.Intent == "locate") && has(text, "现在还在", "现在就在", "目前就在", "现在在", "目前在") {
		return false
	}
	if has(text, "已经到达", "已到达", "我到达了", "已经走到", "我已到", "我已经到了", "我到了") &&
		(r.action == "" || !slices.Contains(refs, r.action) || status != "success") {
		return false
	}
	if has(text, "我看到", "我看见", "我找到了", "还在", "就在", "画面中有", "镜头里有") && !has(text, "无法确认", "不确定", "没法确认", "不知道", "不能确认", "看不清") {
		if t.plan.Intent == "history" || t.plan.Intent == "locate" {
			return true
		}
		if r.requiredFrame == "" || !slices.Contains(refs, r.requiredFrame) {
			return false
		}
		if r.assessment != nil && (!r.assessment.Clear || r.assessment.Target != "found") {
			return false
		}
	}
	if r.action != "" && status == "success" && !slices.Contains(refs, r.action) {
		return false
	}
	return true
}

// answer returns retry only when Go obtained genuinely new evidence.
func (t *task) answer(ctx context.Context, r *run, a modelAnswer, side bool) (outcome, bool) {
	fail := func(msg string) (outcome, bool) { return t.complete(failed, msg), false }
	const invalid = "这次没有得到可靠的结果，请换个说法再试。"
	if (a.Outcome == "success" || has(a.Text, "我看到", "还在", "已找到", "就在")) && t.needsFrame(a.Text) && r.requiredFrame == "" {
		if r.in.Motion == nil && slices.Contains(r.in.Available, "observe") && t.observe(ctx, r) {
			t.mark(checking, "已补取现场画面")
			return outcome{}, true
		}
		return fail("没有新的可用画面，无法确认现场。")
	}
	if !t.safeClaim(r, a.Text, a.Outcome, a.Evidence) || !t.supported(r, a.Outcome, a.Evidence) {
		return fail(invalid)
	}
	if side {
		return outcome{text: a.Text}, false
	}
	if a.Outcome == "partial" && r.assessment != nil && r.assessment.Target == "empty" && slices.Contains(a.Evidence, r.requiredFrame) {
		t.retainObservation(r)
	}
	if a.Outcome != "success" {
		return t.complete(phase(a.Outcome), a.Text), false
	}
	t.retainObservation(r)
	if t.durable && invalidate(r.in.Text) && r.changed {
		a.Text = "本次会话已不再使用这条记录。长期记录还没有删除。"
	}
	if t.plan.Intent == "memory" && !t.durable {
		if t.clearHistory {
			a.Text = "已更新本次会话的记录。长期记忆未开启。"
		} else {
			a.Text = "我会在本次会话中记住，断开后不会保留。"
		}
	}
	return t.complete(succeeded, a.Text), false
}

// All poses stay accessible. Large photos are bounded to two recent
// views plus an older view explicitly requested by the agent.
func (r *run) forModel() (input, [][]byte) {
	in := r.in
	spatial, ok := in.Motion["spatial"].(navigation.Spatial)
	if !ok || len(r.imgs) <= 2 || len(r.imgs) != len(in.Frames) || len(spatial.Views) != len(r.imgs) {
		return in, r.imgs
	}
	n := len(r.imgs)
	ids := []int{n - 2, n - 1}
	if i := slices.Index(in.Frames, r.reviewID); i >= 0 && i < n-2 {
		ids = append([]int{i}, ids...)
	}
	in.Frames = nil
	var imgs [][]byte
	for _, i := range ids {
		in.Frames = append(in.Frames, r.in.Frames[i])
		imgs = append(imgs, r.imgs[i])
	}
	return in, imgs
}
