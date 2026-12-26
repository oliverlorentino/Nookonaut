package main

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// modelDecision is the only output the loop consumes. Shape validation belongs
// here. Authority to execute and the relevance of evidence depend on live state.
type modelDecision struct {
	Kind       string
	Plan       *proposal
	Assessment *assessment
	SceneFrame string
	Answer     modelAnswer
	Ask        struct{ Kind, Question, Missing string }
	Call       call
}

type modelAnswer struct {
	Kind, Text, Outcome string
	Evidence            []string
}

// encoding/json silently merges duplicates and matches struct fields ignoring
// case. Reject ambiguous keys before decoding into either maps or structs.
func uniqueValue(dec *json.Decoder, depth int) bool {
	if depth > 16 {
		return false
	}
	tok, err := dec.Token()
	if err != nil || tok == nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			t, err := dec.Token()
			k, ok := t.(string)
			if err != nil || !ok || seen[k] || k == "" {
				return false
			}
			for _, r := range k {
				if !(r >= 'a' && r <= 'z' || r == '_' || r >= '0' && r <= '9') {
					return false
				}
			}
			seen[k] = true
			if !uniqueValue(dec, depth+1) {
				return false
			}
		}
	case json.Delim('['):
		for dec.More() {
			if !uniqueValue(dec, depth+1) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
}

// Only answers may be repaired. A bare tool call is an existing protocol
// format, but a tool mixed with plan/assessment must have an explicit wrapper.
func normalizeDecision(raw []byte, allowed []string) (modelDecision, bool) {
	var d modelDecision
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !utf8.Valid(raw) || !uniqueValue(dec, 0) {
		return d, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return d, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return d, false
	}
	if v, ok := fields["plan"]; ok {
		if !strict(v, &d.Plan) || d.Plan == nil || !d.Plan.valid() {
			return d, false
		}
		delete(fields, "plan")
	}
	assessmentJSON := fields["assessment"]
	delete(fields, "assessment")
	body, wrapped := fields["decision"]
	if wrapped {
		if len(fields) != 1 {
			return d, false
		}
	} else if d.Plan != nil || assessmentJSON != nil {
		var kind string
		if json.Unmarshal(fields["kind"], &kind) != nil || kind != "answer" {
			return d, false
		}
		var err error
		body, err = json.Marshal(fields)
		if err != nil {
			return d, false
		}
	} else {
		body = raw
	}
	var tag struct{ Kind string }
	if json.Unmarshal(body, &tag) != nil {
		return d, false
	}
	d.Kind = tag.Kind
	switch d.Kind {
	case "answer":
		if !validArgs("answer", body) || !strict(body, &d.Answer) || !validText(d.Answer.Text, 2000) {
			return d, false
		}
	case "ask_user":
		if !validArgs("ask_user", body) || !strict(body, &d.Ask) || !validText(d.Ask.Question, 160) || !validText(d.Ask.Missing, 80) {
			return d, false
		}
	case "ignore":
		if !strict(body, &tag) || assessmentJSON != nil {
			return d, false
		}
	case "call":
		c, err := decodeCall(body, allowed)
		if err != nil {
			return d, false
		}
		d.Call = c
	default:
		return d, false
	}
	if assessmentJSON != nil && !d.bindAssessment(assessmentJSON) {
		return modelDecision{}, false
	}
	return d, true
}

func (d *modelDecision) bindAssessment(assessmentJSON json.RawMessage) bool {
	var a assessment
	if !strict(assessmentJSON, &a) || a.Frame == "" || len([]rune(a.Place)) > 40 {
		return false
	}
	switch a.Target {
	case "found", "empty", "unknown":
	default:
		return false
	}
	if validText(a.Entity, 40) {
		d.Assessment = &a
		return true
	}
	// An exact frame/target pair may describe the view. Never invent a
	// clear flag, place or entity, or make this a recordable sighting.
	var ref struct {
		Frame  string `json:"frame_id"`
		Target string `json:"target"`
	}
	if d.Kind != "answer" || a.Target != "found" || !strict(assessmentJSON, &ref) ||
		d.Answer.Outcome != "success" || len(d.Answer.Evidence) != 1 || d.Answer.Evidence[0] != a.Frame {
		return false
	}
	d.SceneFrame = a.Frame
	return true
}

func (d modelDecision) matchesFrame(r *run) bool {
	if d.SceneFrame != "" {
		return d.SceneFrame == r.requiredFrame && r.assessment == nil
	}
	return d.Assessment == nil || d.Assessment.Frame == r.requiredFrame
}
