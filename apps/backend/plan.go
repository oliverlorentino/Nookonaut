package main

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
)

type phase string

const (
	checking    phase = "checking"
	deciding    phase = "deciding"
	waitingTool phase = "waiting_tool"
	waitingUser phase = "waiting_user"
	paused      phase = "paused"
	succeeded   phase = "succeeded"
	failed      phase = "failed"
	partial     phase = "partial"
	cancelled   phase = "cancelled"
)

// Plan contains no media, model output or executable action queue. Every
// resumption must obtain fresh observations and new, validated tool arguments.
// Check is a short-lived visual hypothesis. It cannot authorize motion or
// satisfy a later turn's evidence requirement.
type Check struct {
	Revision int       `json:"revision"`
	Frame    string    `json:"frame"`
	Entity   string    `json:"entity"`
	Place    string    `json:"place"`
	Result   string    `json:"assessment"`
	At       time.Time `json:"observed_at"`
}
type Plan struct {
	TimeoutRetried bool    `json:"timeout_retried,omitempty"`
	Checks         []Check `json:"visual_checks,omitempty"`
	FormatRetries  int     `json:"format_retries,omitempty"`
	ActionsUsed    int     `json:"actions_used,omitempty"`
	Focus          string  `json:"stage_focus,omitempty"`
	FramesUsed     int     `json:"frames_used,omitempty"`
	ExactDone      bool    `json:"exact_done,omitempty"`
	LastStop       string  `json:"last_confirmed_stop,omitempty"`

	ID        string    `json:"id"`
	Revision  int       `json:"revision"`
	State     phase     `json:"state"`
	Request   string    `json:"request"`
	Goal      string    `json:"goal"`
	Intent    string    `json:"intent"`
	Scope     string    `json:"scope,omitempty"`
	Steps     []string  `json:"subgoals"`
	Requires  []string  `json:"requires"`
	Progress  []string  `json:"progress,omitempty"`
	Question  string    `json:"question,omitempty"`
	Missing   string    `json:"missing,omitempty"`
	Hold      bool      `json:"hold,omitempty"`
	NoMotion  bool      `json:"no_motion"`
	Private   bool      `json:"private"`
	Deadline  time.Time `json:"deadline"`
	Decisions int       `json:"decisions"`
}

func (p *Plan) snapshot() *Plan {
	if p == nil {
		return nil
	}
	q := *p
	q.Progress = slices.Clone(p.Progress)
	q.Checks = slices.Clone(p.Checks)
	q.Steps = slices.Clone(p.Steps)
	q.Requires = slices.Clone(p.Requires)
	return &q
}
func (p *Plan) live() bool {
	return p != nil && time.Now().Before(p.Deadline) && p.Decisions < 20 &&
		(p.State == paused || p.State == waitingUser || p.State == checking || p.State == deciding || p.State == waitingTool)
}

// Chat follow-ups use recent exchanges. Only a task can outlive its turn
// and require a relation on the next utterance.
func (p *Plan) resumable() bool {
	return p.live() && p.Intent != "dialogue" && p.Intent != "explain"
}

func has(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}
func command(s string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(s), "努克"), "，。！？!?,. ")
}
func resume(s string) bool {
	return slices.Contains([]string{"继续", "继续吧", "接着来", "接着找", "恢复任务", "继续刚才的任务"}, command(s))
}
func invalidate(s string) bool { return has(s, "忘掉", "忘记", "删掉", "删除", "别再记") }
func correction(s string) bool {
	return (has(s, "刚才", "其实", "那个") && has(s, "不是")) || has(s, "认错了", "不是这个", "看错了", "记错了", "纠正", "刚才那个不是", "那不是", "更正", "其实是")
}
func explicitMemory(s string) bool {
	return has(s, "以后", "下次", "记住", "长期", "一向") && !has(s, "别记", "不要记", "今天先", "这次先", "不用记")
}
func private(s string) bool {
	return has(s, "别记", "不要记", "不用记", "不保存", "不要保存", "别保存") || memory.Sensitive(s)
}
func visual(s string) bool {
	return has(s, "看看", "看一下", "还在吗", "还在不在", "现在呢", "现在有", "现在还", "眼前", "镜头里", "拍一", "识别一下", "看清", "前面有什么", "现在在哪", "现在桌", "再看", "还在", "找一下", "找找", "找猫", "找钥匙", "找水杯", "有没有", "看到了", "看见了")
}
func infer(s string) string {
	switch {
	case invalidate(s) || correction(s) || explicitMemory(s) && !has(s, "以后怎么办", "记住了吗", "还记得", "你记住了什么", "如果", "假设"):
		return "memory"
	case has(s, "为什么", "怎么才能", "如果", "假设", "怎么走", "如何去", "能不能去"):
		return "explain"
	case has(s, "还记得", "上次", "刚才", "昨天", "之前", "通常", "一般") && !has(s, "现在", "还在", "再看"):
		return "history"
	case has(s, "在哪", "在哪里", "放哪") && !has(s, "现在", "看看", "还在", "帮我找"):
		return "locate"
	case precisionName(s) != "" || has(s, "去书房", "来我这里", "来我这儿", "到我这里", "去卧室", "去客厅", "去阳台", "返回起点", "去厕所", "去厨房", "去卫生间", "到门口", "前进", "向前走", "转向", "回到起点"):
		return "navigate"
	case has(s, "寻找", "帮忙找", "帮我找", "找一找", "找一下", "找猫", "找钥匙", "找水杯"):
		return "search"
	case visual(s):
		return "observe"
	case has(s, "电量", "手机状态", "剩余电池"):
		return "device"
	}
	return "dialogue"
}
func (p *Plan) classify(intent string) {
	p.Intent = intent
	switch intent {
	case "observe", "search":
		p.Requires = []string{"fresh_frame"}
		p.Steps = []string{"核对视野", "必要时换角度", "根据新图回答"}
	case "history", "locate":
		p.Requires = []string{"history"}
		p.Steps = []string{"按时间检索", "注明来源及时间"}
	case "navigate":
		p.Requires = []string{"arrival", "stopped", "post_stop_frame"}
		p.Steps = []string{"核对目的地", "选观察点", "停稳后复核"}
	case "device":
		p.Requires = []string{"status"}
		p.Steps = []string{"检查手机状态"}
	case "memory":
		p.Requires = []string{"verified_change"}
		p.Steps = []string{"确认对象与范围", "核对写入结果"}
	default:
		p.Requires = []string{}
		p.Steps = []string{"回答或澄清"}
	}
}
func noMotion(text string) bool {
	return has(text, "不能进", "禁止进", "不允许进", "别穿过", "不要穿过", "仅限", "不准", "别越过", "不要越过", "不能离开", "不能出", "不要进", "别进", "不进", "不要靠近", "不许进", "只能在", "只在", "不要离开", "别离开", "不要出", "别出", "别动", "不动", "不要动", "只看", "原地", "不许动", "不移动", "别去", "不要去", "不能去", "不用去", "别走", "不要走", "不许去")
}
func startPlan(text string) *Plan {
	p := &Plan{ID: uuid.NewString(), Revision: 1, Request: text, Goal: text, State: checking,
		Private: private(text), NoMotion: noMotion(text), Deadline: time.Now().Add(120 * time.Second)}
	p.classify(infer(text))
	return p
}

type proposal struct {
	Focus    string   `json:"focus,omitempty"`
	Relation string   `json:"relation"` // resume, amend, replace, side, wait, cancel
	Intent   string   `json:"intent"`
	Goal     string   `json:"goal"`
	Scope    string   `json:"scope"`
	Steps    []string `json:"subgoals"`
}

func (a *proposal) valid() bool {
	if !slices.Contains([]string{"", "resume", "amend", "replace", "side", "wait", "cancel"}, a.Relation) {
		return false
	}
	if len([]rune(a.Focus)) > 120 || len(a.Steps) > 6 || len([]rune(a.Goal)) > 160 || len([]rune(a.Scope)) > 80 {
		return false
	}
	for _, step := range a.Steps {
		if !validText(step, 100) {
			return false
		}
	}
	return slices.Contains([]string{"", "dialogue", "observe", "history", "locate", "explain", "search", "navigate", "device", "memory"}, a.Intent)
}

func (p *Plan) revise(a *proposal) bool {
	if a == nil {
		return true
	}
	if a.Intent != "" {
		// Planning can refine ambiguous language, never erase an evidence requirement.
		if (a.Intent == "navigate" || a.Intent == "search") && p.Intent == "dialogue" && !has(p.Request, "带我", "去", "寻找", "帮忙找", "请找", "找一", "找找", "移动", "转动") {
			return false
		}
		if p.Intent == "dialogue" || p.Intent == "observe" && a.Intent == "search" && has(p.Request, "找", "搜寻") {
			p.classify(a.Intent)
		}
	}
	if a.Goal != "" && p.Decisions <= 1 {
		p.Goal = a.Goal
	}
	if a.Scope != "" && p.Scope == "" {
		p.Scope = a.Scope
	}
	if len(a.Steps) > 0 {
		p.Steps = slices.Clone(a.Steps)
	}
	return true
}
func continued(old *Plan) *Plan {
	q := old.snapshot()
	q.State = checking
	q.Revision++
	q.Hold = false
	return q
}
func (t *task) mark(state phase, event string) {
	t.plan.State = state
	if event != "" {
		t.plan.Progress = append(t.plan.Progress, event)
		if n := len(t.plan.Progress); n > 12 {
			t.plan.Progress = t.plan.Progress[n-12:]
		}
	}
	if t.checkpoint != nil {
		t.checkpoint(t.plan.snapshot())
	}
}
