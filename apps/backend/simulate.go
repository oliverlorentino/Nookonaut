package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/motion"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/sim"
)

// gridPolicy is the offline reference planner. It only sees what the live model
// sees. In particular it cannot inspect the map's hidden scene descriptions.
type gridPolicy struct{ target string }

func (g gridPolicy) decide(ctx context.Context, p *prompt, in input, images [][]byte) ([]byte, error) {
	callTool := func(name string, args fields) ([]byte, error) {
		return json.Marshal(fields{"kind": "call", "name": name, "arguments": args})
	}
	finish := func(text string) ([]byte, error) {
		return json.Marshal(fields{"kind": "answer", "outcome": "partial", "text": text, "evidence": []string{}})
	}
	if len(in.Results) == 0 {
		return json.Marshal(fields{"plan": proposal{Goal: in.Text, Intent: in.Plan.Intent, Steps: []string{"检查可达入口", "按线索和距离选点", "停稳后核对"}}, "decision": fields{"kind": "call", "name": "find_frontiers", "arguments": fields{}}})
	}
	var action, place string
	for _, v := range in.Results {
		for _, item := range v.(fields) {
			if event, ok := item.(fields); ok {
				if id, ok := event["action_id"].(string); ok {
					action = id
				}
			}
		}
	}
	last := in.Results[len(in.Results)-1].(fields)
	if f, ok := last["observe"].(frameInfo); ok {
		if strings.Contains(f.Scene, g.target) && action != "" {
			for i := len(in.Results) - 1; i >= 0; i-- {
				if v, ok := in.Results[i].(fields)["find_viewpoint"].(sim.Result); ok {
					choices := v.Data.([]sim.Candidate)
					if len(choices) > 0 {
						place = choices[0].Hint
					}
					break
				}
			}
			return json.Marshal(fields{"assessment": assessment{Frame: f.ID, Target: "found", Entity: g.target, Place: place, Clear: true},
				"decision": fields{"kind": "answer", "text": "已确认" + g.target + "在" + place, "outcome": "success", "evidence": []string{action, f.ID}}})
		}
		return callTool("find_frontiers", fields{})
	}
	if v, ok := last["find_frontiers"].(sim.Result); ok {
		choices := v.Data.([]sim.Candidate)
		if len(choices) == 0 {
			return finish("已检查可达观察点，尚未确认目标。")
		}
		rank := func(c sim.Candidate) float64 {
			for _, h := range in.Hints {
				if h.Entity == g.target && h.Place == c.Hint && (h.Use == "clue" || h.Use == "preference" || h.Use == "suggestion") {
					return -1
				}
			}
			return c.Distance
		}
		best := choices[0]
		for _, c := range choices[1:] {
			if rank(c) < rank(best) {
				best = c
			}
		}
		return callTool("find_viewpoint", fields{"frontier_ids": []string{best.ID}, "goal": g.target})
	}
	if v, ok := last["find_viewpoint"].(sim.Result); ok {
		candidates := v.Data.([]sim.Candidate)
		if len(candidates) == 0 || !slices.Contains(in.Available, "navigate_to") {
			return finish("当前不能继续前往目标。")
		}
		return callTool("navigate_to", fields{"target_id": candidates[0].ID})
	}
	return finish("当前无法确认通路。")
}

type evaluation struct {
	Scenario sim.Scenario `json:"scenario"`
	Text     string       `json:"text"`
	Target   string       `json:"target"`
	Episodes int          `json:"episodes"`
	// Optional local chat completions, never an implicit cloud upload.
	Local bool `json:"local_model"`
}
type report struct {
	State    phase     `json:"state"`
	Answer   string    `json:"answer"`
	Visits   int       `json:"visits"`
	Position sim.Point `json:"position"`
	Facts    int       `json:"facts"`
	Trace    []event   `json:"events"`
}

func simulate(path string, out io.Writer) error {
	var e evaluation
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strict(raw, &e) || !validText(e.Text, 160) || !validText(e.Target, 40) || !strings.Contains(e.Text, e.Target) || e.Episodes < 1 || e.Episodes > 20 {
		return errors.New("invalid simulation input")
	}
	p := prompts{file: os.Getenv("NOOK_PROMPT_FILE")}
	if err = p.load(); err != nil {
		return err
	}
	var engine model = gridPolicy{e.Target}
	if e.Local {
		engine, err = newChat(os.Getenv("NOOK_MODEL_URL"), os.Getenv("NOOK_MODEL_KEY"), os.Getenv("NOOK_MODEL_NAME"), "local")
		if err != nil {
			return err
		}
	}
	var ledger motion.Ledger = &motion.RAM{}
	if dsn := os.Getenv("NOOK_SIM_DATABASE_URL"); dsn != "" {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			return err
		}
		defer db.Close()
		ledger = motion.Postgres{DB: db}
	}
	var book memory.Book
	for n := 0; n < e.Episodes; n++ {
		w, err := sim.New(e.Scenario)
		if err != nil {
			return err
		}
		var result report
		job := task{ledger: ledger, engine: engine, prompt: p.current.Load(), phone: device{Lens: "world", Camera: true}, world: w, book: book.Clone(), trace: func(v event) { result.Trace = append(result.Trace, v) }}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		reply := job.run(ctx, e.Text)
		cancel()
		if job.plan == nil {
			return fmt.Errorf("no decision in episode %d", n+1)
		}
		if job.plan.State == succeeded {
			book = job.book.Clone()
		}
		result.State = job.plan.State
		result.Answer = reply.text
		result.Visits = len(w.Visited)
		result.Position = w.Position
		result.Facts = len(book.Facts)
		if err = json.NewEncoder(out).Encode(result); err != nil {
			return err
		}
	}
	return nil
}
