package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed agent-tools.json
var toolFile []byte

type toolSpec struct {
	Name        string          `json:"name"`
	Stage       string          `json:"stage"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"input_schema"`
	check       *jsonschema.Schema
}
type call struct {
	Name string          `json:"name"`
	Kind string          `json:"kind"`
	Args json.RawMessage `json:"arguments"`
}
type catalog struct {
	Tools []toolSpec        `json:"tools"`
	Final []json.RawMessage `json:"non_tool_decisions"`
	rules map[string]*jsonschema.Schema
}

var registry = buildCatalog()

func buildCatalog() catalog {
	var c catalog
	if err := json.Unmarshal(toolFile, &c); err != nil {
		panic(err)
	}
	c.rules = map[string]*jsonschema.Schema{}
	compile := func(id string, raw json.RawMessage) *jsonschema.Schema {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			panic(err)
		}
		cc := jsonschema.NewCompiler()
		key := "https://schemas.invalid/" + id
		if err = cc.AddResource(key, doc); err != nil {
			panic(err)
		}
		return cc.MustCompile(key)
	}
	for i := range c.Tools {
		spec := &c.Tools[i]
		spec.check = compile(spec.Name, spec.Schema)
		c.rules[spec.Name] = spec.check
	}
	for i, name := range []string{"ask_user", "answer"} {
		c.rules[name] = compile(name, c.Final[i])
	}
	return c
}
func validArgs(name string, raw []byte) bool {
	sch := registry.rules[name]
	if sch == nil {
		return false
	}
	obj, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	return err == nil && sch.Validate(obj) == nil
}
func availableSpecs(names []string) []toolSpec {
	var specs []toolSpec
	for _, s := range registry.Tools {
		if slices.Contains(names, s.Name) {
			specs = append(specs, s)
		}
	}
	return specs
}
func (t *task) available(r *run, remaining int) []string {
	names := []string{"stop"}
	if remaining < 2 {
		return names
	}
	canObserve := r.in.Search == nil || len(r.frames) == 0 && (r.in.Search.Here != "" || len(r.in.Search.Next) == 0)
	if canObserve && (r.in.Motion == nil || t.plan.FramesUsed < t.frameLimit()) && t.phone.Camera && len(r.frames) < t.frameLimit() && !slices.Contains([]string{"history", "locate", "explain", "device", "memory"}, t.plan.Intent) {
		names = append(names, "observe")
	}
	if len(r.frames) > 0 {
		names = append(names, "inspect_frame")
	}
	if len(r.frames) >= 2 {
		names = append(names, "compare_frames")
	}
	if !r.evidence["D1"] {
		names = append(names, "get_device_status")
	}
	if !t.plan.Private && (len(t.history) > 0 || len(t.book.Facts) > 0) {
		names = append(names, "search_memory")
	}
	if !t.plan.Private && (explicitMemory(r.in.Text) || len(r.frames) > 0) {
		names = append(names, "remember")
	}
	if invalidate(r.in.Text) || correction(r.in.Text) {
		names = append(names, "forget")
	}
	if r.in.Motion != nil && t.world != nil {
		if t.plan.Intent != "search" && t.plan.Intent != "navigate" {
			return names
		}
		if !t.world.Ready() || t.plan.NoMotion || !t.phone.Camera || r.requiredFrame == "" || len(r.frames) >= t.frameLimit() {
			return names
		}
		if b, ok := t.world.(*navigation.Controller); ok && !t.legacy {
			if t.plan.FramesUsed >= t.frameLimit() || t.plan.ExactDone {
				return names
			}
			if exact := precisionName(t.plan.Request); exact != "" {
				if !r.lowDetail() || exact == "rotate" {
					names = append(names, exact)
				}
				return names
			}
			names = append(names, "get_pose", "get_obstacles", "get_map")
			if len(b.Viewpoints()) > 0 && !r.lowDetail() {
				names = append(names, "navigate_to")
			}
			opts, _ := r.in.Motion["choices"].(navigation.Choices)
			if len(opts.Looks) > 0 {
				names = append(names, "look_at")
			}
			if len(opts.Probes) > 0 && !r.lowDetail() {
				names = append(names, "probe")
			}
			return names
		}
		names = append(names, "get_pose", "get_obstacles", "get_map", "rotate")
		if r.lowDetail() {
			return names
		}
		names = append(names, "move_distance")
		if len(t.world.Viewpoints()) > 0 {
			names = append(names, "navigate_to")
		}
		return names
	}
	if t.world != nil && r.in.Search != nil {
		// A legacy fixed grid camera station only supports arrival at another complete viewpoint.
		// Never offer a repeated query or a relative move with no camera view.
		if len(r.in.Search.Next) > 0 && !t.plan.NoMotion && t.world.Ready() && len(r.frames) < t.frameLimit() {
			names = append(names, "navigate_to")
		}
		return names
	}
	if _, grid := t.world.(interface{ Observe() string }); grid {
		names = append(names, "get_pose", "get_obstacles", "get_map", "find_frontiers", "find_viewpoint", "get_exploration_progress")
		if len(r.frames) < t.frameLimit() && !t.plan.NoMotion && (t.plan.Intent == "search" || t.plan.Intent == "navigate") && t.world.Ready() {
			names = append(names, "move_distance", "rotate", "navigate_to")
			if has(t.plan.Request, "回到起点", "返回起点") {
				names = append(names, "return_to_origin")
			}
		}
	}
	return names
}
func decodeCall(raw []byte, allowed []string) (call, error) {
	var c call
	if !strict(raw, &c) || c.Kind != "call" || !slices.Contains(allowed, c.Name) || !validArgs(c.Name, c.Args) {
		return call{}, fmt.Errorf("invalid or unavailable tool")
	}
	return c, nil
}

// Only a standalone, explicitly quantified user command grants a raw
// action. A number in the plan or in an image grants no such capability.
var precise = regexp.MustCompile(`^(?:请)?(?:帮我)?(往前走|向前走|前进|左转|右转|向左转|向右转) *([0-9]+(?:[.][0-9]+)?) *(厘米|米|cm|m|度|°)$`)

func precision(text string) (string, float64) {
	parts := precise.FindStringSubmatch(command(text))
	if len(parts) == 0 {
		return "", 0
	}
	n, e := strconv.ParseFloat(parts[2], 64)
	if e != nil || n <= 0 {
		return "", 0
	}
	if has(parts[1], "转") {
		if parts[3] != "度" && parts[3] != "°" {
			return "", 0
		}
		if has(parts[1], "右") {
			n = -n
		}
		return "rotate", n
	}
	switch parts[3] {
	case "cm", "厘米":
		n /= 100
	case "m", "米":
	default:
		return "", 0
	}
	return "move_distance", n
}
func precisionName(text string) string { name, _ := precision(text); return name }
func matchesPrecision(text string, c call) bool {
	name, n := precision(text)
	var arg struct {
		Angle    float64 `json:"angle_deg"`
		Distance float64 `json:"distance_m"`
	}
	if c.Name != name || json.Unmarshal(c.Args, &arg) != nil {
		return false
	}
	if name == "rotate" {
		return math.Abs(n-arg.Angle) < 1e-6
	}
	return math.Abs(n-arg.Distance) < 1e-6
}
