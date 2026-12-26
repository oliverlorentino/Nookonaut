package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/motion"
)

func (t *task) committable() bool {
	return t.plan != nil && (t.plan.State == succeeded || t.plan.State == partial && !t.clearHistory && t.plan.Intent == "search")
}
func (t *task) recall(text, place, kind string) []memory.Hit {
	if t.plan.Private {
		return nil
	}
	now := time.Now()
	q := memory.Query{Text: text, Place: place, Kind: kind, Purpose: "search", Now: now}
	req := t.plan.Request
	if t.plan.Intent == "history" || invalidate(req) || correction(req) {
		q.Purpose = "history"
	}
	if has(req, "一般", "通常", "习惯") {
		q.Purpose = "usual"
	}
	if has(req, "昨天", "今天", "前天") {
		d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		if has(req, "昨天") {
			d = d.AddDate(0, 0, -1)
		} else if has(req, "前天") {
			d = d.AddDate(0, 0, -2)
		}
		q.Since = d
		q.Until = d.AddDate(0, 0, 1)
	}
	return t.book.Recall(q)
}
func (t *task) prepareMemory(r *run) {
	t.book.Sweep(time.Now())
	if t.plan.Private {
		return
	}
	if t.plan.Intent == "history" || t.plan.Intent == "search" || t.plan.Intent == "navigate" || t.plan.Intent == "memory" || t.plan.Intent == "locate" {
		r.in.Hints = t.recall(t.plan.Request, "", "")
		for _, h := range r.in.Hints {
			r.evidence[h.ID] = true
		}
	}
}
func (t *task) retainObservation(r *run) (string, string) {
	a := r.assessment
	if r.lowDetail() || a == nil || !a.Clear || a.Frame != r.requiredFrame || a.Target == "unknown" || len(r.frames) == 0 {
		return "", "unverified"
	}
	f := r.frames[len(r.frames)-1]
	if t.scriptedScene() && (!strings.Contains(f.Scene, a.Place) || a.Target == "found" && !strings.Contains(f.Scene, a.Entity)) {
		return "", "unverified"
	}
	kind := "sighting"
	if a.Target == "empty" {
		kind = "empty"
	} else if t.plan.Intent == "navigate" {
		kind = "place"
	}
	return t.book.Consider(memory.Candidate{Kind: kind, Entity: a.Entity, Place: a.Place},
		memory.Context{Source: memory.Source{Task: t.plan.ID, Evidence: f.ID, Kind: "frame", At: f.At}, Request: t.plan.Request, Focused: true, Confirmed: true, Private: t.plan.Private})
}
func (t *task) remember(r *run, args json.RawMessage) (string, string) {
	var a struct {
		Claim    string
		Evidence []string
	}
	if json.Unmarshal(args, &a) != nil || len(a.Evidence) != 1 {
		return "", "one_source_required"
	}
	if a.Evidence[0] == r.requiredFrame && r.requiredFrame != "" {
		return t.retainObservation(r)
	}
	parts := strings.Split(a.Claim, "|")
	if a.Evidence[0] != "U1" || !explicitMemory(r.in.Text) || len(parts) != 3 {
		return "", "explicit_instruction_required"
	}
	return t.book.Consider(memory.Candidate{Kind: parts[0], Entity: parts[1], Place: parts[2]}, memory.Context{
		Source:  memory.Source{Task: t.plan.ID, Kind: "user", Evidence: "U1", At: time.Now().UTC()},
		Request: r.in.Text, Explicit: true, Confirmed: true, Private: t.plan.Private})
}
func (t *task) forget(r *run, id string) bool {
	if t.plan.Private || !r.evidence[id] {
		return false
	}
	var targets []string
	for _, f := range t.book.Facts {
		if f.Status == "superseded" {
			continue
		}
		if strings.Contains(r.in.Text, f.ID) {
			targets = []string{f.ID}
			break
		}
		if strings.Contains(t.plan.Request, f.Entity) && r.evidence[f.ID] {
			targets = append(targets, f.ID)
		}
	}
	if len(targets) != 1 || targets[0] != id {
		return false
	}
	if correction(r.in.Text) {
		return t.book.Revise(id, r.in.Text, t.plan.ID, time.Now().UTC())
	}
	if !invalidate(r.in.Text) {
		return false
	}
	if t.durable {
		t.suppressed = append(t.suppressed, id)
		return true
	}
	return t.book.Erase("fact", id)
}

func (t *task) executeTool(ctx context.Context, r *run, c call) string {
	if ctx.Err() != nil {
		return "已暂停。"
	}
	result := func(v any) { r.in.Results = append(r.in.Results, fields{c.Name: v}) }
	switch c.Name {
	case "observe":
		if !t.observe(ctx, r) {
			return "没有拿到清晰的新画面，无法确认现场。"
		}
	case "inspect_frame":
		var a struct {
			ID           string `json:"frame_id"`
			Focus, Query string
		}
		json.Unmarshal(c.Args, &a)
		if r.in.Motion != nil {
			i := slices.Index(r.in.Frames, a.ID)
			if i < 0 || i >= len(r.frames) {
				result(fields{"status": "denied", "reason": "unknown_frame"})
				break
			}
			r.reviewID = a.ID
			result(fields{"frame": r.frames[i], "focus": a.Focus, "query": a.Query, "historical": a.ID != r.requiredFrame, "new_image": false})
			break
		}
		if a.ID != r.requiredFrame {
			return "只能检查当前画面。"
		}
		result(fields{"frame": r.frames[len(r.frames)-1], "focus": a.Focus, "query": a.Query})
	case "compare_frames":
		var a struct {
			Before string `json:"before_id"`
			After  string `json:"after_id"`
			Query  string
		}
		json.Unmarshal(c.Args, &a)
		first, last := r.frames[len(r.frames)-2], r.frames[len(r.frames)-1]
		if a.Before != first.ID || a.After != last.ID {
			return "没有对应的两张画面。"
		}
		diff, ok := difference(first, last)
		if !ok && t.world == nil {
			return "两张画面不能直接比较。"
		}
		result(fields{"query": a.Query, "before": first.ID, "after": last.ID, "pixel_delta": diff, "measured": ok, "scene_changed": first.Scene != last.Scene})
	case "get_device_status":
		r.evidence["D1"] = true
		result(fields{"D1": t.phone})
	case "search_memory":
		var a struct {
			Query, Kind string
			Place       string `json:"place_id"`
		}
		json.Unmarshal(c.Args, &a)
		if t.clearHistory {
			return "已停止使用这段历史。"
		}
		hits := t.recall(a.Query, a.Place, a.Kind)
		for _, h := range hits {
			r.evidence[h.ID] = true
		}
		var recent []exchange
		for i := len(t.history) - 1; i >= 0 && len(recent) < 5; i-- {
			h := t.history[i]
			if strings.Contains(h.User, a.Query) || strings.Contains(h.Reply, a.Query) {
				recent = append(recent, h)
				r.evidence[h.ID] = true
			}
		}
		result(fields{"facts": hits, "recent": recent})
	case "remember":
		id, reason := t.remember(r, c.Args)
		if id != "" {
			r.changed = true
			r.evidence[id] = true
		}
		result(fields{"id": id, "result": reason, "long_term": t.durable})
	case "forget":
		var a struct {
			ID string `json:"item_id"`
		}
		json.Unmarshal(c.Args, &a)
		if !t.forget(r, a.ID) {
			return "请说清要修改的是哪一条记录。"
		}
		r.changed = true
		t.clearHistory = true
		t.history = nil
		r.in.Recent = nil
		r.in.Hints = nil
		r.in.Results = nil
		r.in.Interrupted = nil
		clear(r.evidence)
		result(fields{"removed": true})
	default:
		if t.world == nil {
			return "未连接底盘。"
		}
		moving := slices.Contains([]string{"probe", "look_at", "rotate", "navigate_to", "move_distance", "return_to_origin"}, c.Name)
		if moving && r.in.Motion != nil && !t.legacy && (c.Name == "rotate" || c.Name == "move_distance") && !matchesPrecision(t.plan.Request, c) {
			result(fields{"status": "denied", "reason": "different_from_user_request"})
			break
		}
		var ticket motion.Record
		if moving {
			if base, ok := t.world.(interface{ Preflight(context.Context) error }); ok {
				if err := base.Preflight(ctx); err != nil {
					if err.Error() == "range_invalid" {
						return "测距读数无效，已停止探索。"
					}
					return "未确认底盘安全，未发出运动指令。"
				}
				// Opening after intent resolution binds even an amended task to
				// its actual revision, without claiming a robot for a query.
				if t.guard == nil {
					if t.ledger == nil {
						t.ledger = &motion.RAM{}
					}
					g, err := motion.Open(ctx, t.ledger, "atlas", t.plan.ID)
					if err != nil {
						return "无法确认动作状态。"
					}
					t.guard = g
				}
				if t.guard.Snapshot().State == motion.Unknown && t.guard.Arm(ctx, t.plan.ID, true, true) != nil {
					return "底盘未就绪。"
				}
			}
			var err error
			ticket, err = t.guard.Start(ctx, r.current.CallID)
			if err != nil {
				return "动作登记失败，保持停止。"
			}
			r.current.Operation = ticket.Operation
			if r.in.Motion != nil && !t.legacy && (c.Name == "rotate" || c.Name == "move_distance") {
				// A cancellation between first PWM and receipt may leave a
				// partial move. Never replay a full precision instruction.
				t.plan.ExactDone = true
				if t.checkpoint != nil {
					t.checkpoint(t.plan.snapshot())
				}
			}
		}
		if moving && t.atlas != nil {
			t.atlas.moving.Store(true)
		}
		v := t.world.Call(ctx, c.Name, c.Args)
		if moving && t.atlas != nil && v.Stopped {
			t.atlas.moving.Store(false)
		}
		if ctx.Err() != nil {
			return "已暂停。"
		}
		if moving {
			r.current.Actual = v.Actual
			r.current.Stopped = v.Stopped
			if err := t.guard.Finish(ctx, motion.Ack{Ticket: ticket, Actual: v.Actual, Stopped: v.Stopped, Protected: v.Status == "blocked"}); err != nil {
				t.world.Stop()
				return "无法核实动作回执，已锁定。"
			}
		}
		if v.Status == "blocked" {
			switch v.Reason {
			case "range_invalid":
				return "测距读数无效，已停止探索。"
			case "clearance":
				return "前方空间不足，已停止探索。"
			case "heading", "progress", "motion_rejected":
				return "底盘没有按预期移动，已停下。"
			case "no_camera":
				return "没有收到清晰的相机画面，已停止探索。"
			case "encoder_stall":
				return "车轮没有正常转动，已停下，请检查车轮。"
			case "bumper", "bumper_left", "bumper_right":
				return "碰撞开关已触发，已停下。"
			case "obstacle":
				return "前方有障碍，已停下。"
			}
			return fmt.Sprintf("路线已变化，走了 %.2f 米后停下。", v.Actual)
		}
		if !v.Motion {
			result(v)
			break
		}
		if !v.Stopped || (v.Status != "ok" && v.Status != "partial") {
			t.world.Stop()
			return "没有确认停稳。"
		}
		if r.in.Motion != nil && (c.Name == "rotate" || c.Name == "move_distance") && !t.legacy {
			r.exactOK = v.Status == "ok"
		}

		t.plan.ActionsUsed++
		r.action = fmt.Sprintf("A%d", t.plan.ActionsUsed)
		r.evidence[r.action] = true
		result(fields{"action_id": r.action, "feedback": v})
		r.requiredFrame = ""
		r.assessment = nil
		if !t.observe(ctx, r) {
			return "已停下，无法确认到达。"
		}
	}
	return ""
}
