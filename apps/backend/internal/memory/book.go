// Package memory stores sourced facts, never transcripts or raw images.
package memory

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const day = 24 * time.Hour

type Source struct {
	Task     string    `json:"task"`
	Evidence string    `json:"evidence"`
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
}
type Candidate struct {
	Entity string `json:"entity"`
	Place  string `json:"place"`
	Kind   string `json:"kind"`
}
type Fact struct {
	Candidate
	ID         string    `json:"id"`
	Source     Source    `json:"source"`
	Valid      time.Time `json:"valid_until"`
	Retain     time.Time `json:"retain_until"`
	Status     string    `json:"status"`
	Supersedes string    `json:"supersedes,omitempty"`
	Reason     string    `json:"reason"`
}
type Book struct {
	Version int64
	Facts   []Fact
	Changed bool
}
type Context struct {
	Source                                Source
	Request                               string
	Explicit, Focused, Confirmed, Private bool
}

func Sensitive(s string) bool {
	for _, v := range []string{"密码", "门锁码", "验证码", "口令", "银行卡", "身份证", "隐私", "手机号", "人脸", "病历", "password", "secret", "token", "api_key", "@", "http:", "https:"} {
		if strings.Contains(strings.ToLower(s), v) {
			return true
		}
	}
	digits := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			digits++
			if digits >= 4 {
				return true
			}
		} else if !unicode.IsSpace(r) && r != '-' {
			digits = 0
		}
	}
	return false
}
func label(s string) bool {
	return strings.TrimSpace(s) != "" && s == strings.TrimSpace(s) && utf8.RuneCountInString(s) <= 40 && !strings.ContainsAny(s, "\n\r\t。？！;；") && !Sensitive(s)
}
func (b Book) Clone() Book { return Book{Version: b.Version, Facts: slices.Clone(b.Facts)} }
func (b *Book) remove(match func(Fact) bool) bool {
	n := len(b.Facts)
	b.Facts = slices.DeleteFunc(b.Facts, match)
	b.Changed = b.Changed || len(b.Facts) != n
	return len(b.Facts) != n
}
func (b *Book) Sweep(now time.Time) { b.remove(func(f Fact) bool { return !now.Before(f.Retain) }) }
func (b *Book) Erase(scope, id string) bool {
	return b.remove(func(f Fact) bool {
		return scope == "all" || id != "" && (scope == "fact" && f.ID == id || scope == "task" && f.Source.Task == id || scope == "entity" && f.Entity == id)
	})
}
func (b *Book) Consider(c Candidate, x Context) (string, string) {
	s := x.Source
	if x.Private || !label(c.Entity) || !label(c.Place) || Sensitive(x.Request) {
		return "", "private"
	}
	if s.Task == "" || s.Evidence == "" || s.At.IsZero() || !x.Confirmed {
		return "", "unverified"
	}
	reason := ""
	ttl, keep := 90*day, 180*day
	switch c.Kind {
	case "sighting", "empty":
		if !x.Focused || s.Kind != "frame" || !strings.Contains(x.Request, c.Entity) {
			return "", "incidental"
		}
		for _, v := range []string{"猫", "狗", "宠物", "人", "儿童", "孩子", "宝宝", "爸爸", "妈妈", "我", "他", "她"} {
			if strings.Contains(c.Entity, v) {
				return "", "transient"
			}
		}
		ttl, keep = day, 14*day
		reason = "requested_object_found"
		if c.Kind == "empty" {
			reason = "checked_empty"
		}
	case "preference", "alias", "place":
		if s.Kind == "user" {
			if !x.Explicit || !strings.Contains(x.Request, c.Entity) || !strings.Contains(x.Request, c.Place) {
				return "", "not_requested"
			}
			reason = "explicit_instruction"
		} else if s.Kind == "frame" && c.Kind == "place" && x.Focused && strings.Contains(x.Request, c.Entity) {
			reason = "verified_place"
		} else {
			return "", "unsupported"
		}
	default:
		return "", "unsupported"
	}
	f := Fact{Candidate: c, ID: "M" + uuid.NewString(), Source: s, Valid: s.At.Add(ttl), Retain: s.At.Add(keep), Status: "active", Reason: reason}
	for _, old := range b.Facts {
		if old.Candidate == c && old.Source.Task == s.Task {
			if old.Status == "superseded" {
				return "", "retracted"
			}
			return old.ID, "duplicate"
		}
	}
	for i := range b.Facts {
		old := &b.Facts[i]
		if old.Status == "superseded" {
			continue
		}
		if old.Entity == c.Entity {
			if old.Kind == "sighting" && (c.Kind == "sighting" || c.Kind == "empty" && old.Place == c.Place) {
				if c.Kind == "sighting" && old.Place != c.Place && old.Source.At.Equal(s.At) {
					old.Status = "conflict"
					f.Status = "conflict"
				} else if old.Source.At.After(s.At) {
					f.Status = "historical"
				} else {
					old.Status = "historical"
				}
			}
			if c.Kind == "preference" && old.Kind == "preference" {
				old.Status = "superseded"
				f.Supersedes = old.ID
			}
		}
		if c.Kind == "place" && old.Kind == "place" && old.Place == c.Place && old.Entity != c.Entity {
			old.Status = "conflict"
			f.Status = "conflict"
		}
	}
	b.Facts = append(b.Facts, f)
	b.Changed = true
	return f.ID, f.Status
}
func (b *Book) Correct(id string) bool {
	for i := range b.Facts {
		f := &b.Facts[i]
		if f.ID == id && f.Status != "superseded" {
			f.Status = "superseded"
			b.Changed = true
			return true
		}
	}
	return false
}

type Query struct {
	Text, Place, Kind, Purpose string
	Now, Since, Until          time.Time
}
type Hit struct {
	Fact
	Use   string `json:"use"`
	Days  int    `json:"support_days,omitempty"`
	Total int    `json:"total_days,omitempty"`
}

func matches(t, s string) bool {
	t, s = strings.ToLower(t), strings.ToLower(s)
	return t != "" && s != "" && (strings.Contains(t, s) || strings.Contains(s, t))
}
func (b Book) Recall(q Query) []Hit {
	var hits []Hit
	names := map[string]bool{}
	eligible := func(f Fact) bool {
		return f.Status != "superseded" && !q.Now.Before(f.Source.At) && q.Now.Before(f.Retain) &&
			(q.Since.IsZero() || !f.Source.At.Before(q.Since)) && (q.Until.IsZero() || f.Source.At.Before(q.Until))
	}
	for _, f := range b.Facts {
		if f.Kind == "alias" && eligible(f) && matches(q.Text, f.Place) {
			names[f.Entity] = true
		}
	}
	daily := map[string]map[string]Fact{}
	for _, f := range b.Facts {
		if !eligible(f) || (!matches(q.Text, f.Entity) && !names[f.Entity] && !matches(q.Text, f.Place)) {
			continue
		}
		if q.Kind == "place" && f.Kind != "place" || q.Kind == "object" && f.Kind == "place" || q.Kind == "event" && f.Kind != "sighting" && f.Kind != "empty" {
			continue
		}
		if f.Kind == "sighting" && f.Source.Kind == "frame" && f.Status != "conflict" && f.Source.At.After(q.Now.Add(-14*day)) {
			days := daily[f.Entity]
			if days == nil {
				days = map[string]Fact{}
				daily[f.Entity] = days
			}
			date := f.Source.At.In(q.Now.Location()).Format("2006-01-02")
			if days[date].Source.At.Before(f.Source.At) {
				days[date] = f
			}
		}
		if q.Place != "" && q.Place != f.Place {
			continue
		}
		h := Hit{Fact: f, Use: "clue"}
		switch {
		case f.Status == "conflict":
			h.Use = "clarify"
		case f.Kind == "empty":
			h.Use = "checked_empty"
		case f.Status == "historical" || !q.Now.Before(f.Valid):
			if q.Purpose != "history" && f.Kind == "sighting" {
				continue
			}
			h.Use = "past_only"
		case f.Kind == "preference":
			h.Use = "preference"
		}
		hits = append(hits, h)
	}
	// A generic query about multiple distinct entities needs clarification.
	distinct := map[string]bool{}
	for _, h := range hits {
		if h.Use == "clue" && matches(q.Text, h.Entity) {
			distinct[h.Entity] = true
		}
	}
	if len(distinct) > 1 {
		for i := range hits {
			if distinct[hits[i].Entity] {
				hits[i].Use = "clarify"
			}
		}
		daily = nil
	}
	for _, days := range daily {
		if q.Purpose != "usual" && q.Purpose != "search" {
			break
		}
		counts := map[string]int{}
		for _, f := range days {
			counts[f.Place]++
		}
		for pos, n := range counts {
			if n < 3 || 4*n < 3*len(days) || len(counts) < 2 || q.Place != "" && q.Place != pos {
				continue
			}
			var last Fact
			for _, f := range days {
				if f.Place == pos && f.Source.At.After(last.Source.At) {
					last = f
				}
			}
			if slices.ContainsFunc(b.Facts, func(f Fact) bool {
				return f.Kind == "empty" && eligible(f) && f.Entity == last.Entity && f.Place == pos && f.Source.At.After(last.Source.At)
			}) {
				continue
			}
			hits = append(hits, Hit{Fact: last, Use: "suggestion", Days: n, Total: len(days)})
		}
	}
	rank := func(h Hit) int {
		if q.Purpose == "history" {
			return 0
		}
		if h.Use == "suggestion" && q.Purpose == "usual" {
			return -1
		}
		switch h.Use {
		case "preference":
			return 0
		case "clue", "clarify":
			return 1
		case "suggestion":
			return 2
		}
		return 3
	}
	slices.SortFunc(hits, func(a, d Hit) int {
		return cmp.Or(cmp.Compare(rank(a), rank(d)), d.Source.At.Compare(a.Source.At), cmp.Compare(a.ID, d.ID))
	})
	return hits[:min(5, len(hits))]
}

// Revise retracts an error immediately. Only a literal, unambiguous user
// correction can create a replacement. It is attributed to the speaker.
func (b *Book) Revise(id, text, task string, at time.Time) bool {
	var old Fact
	for _, f := range b.Facts {
		if f.ID == id {
			old = f
			break
		}
	}
	if old.ID == "" || task == "" || Sensitive(text) || !b.Correct(id) {
		return false
	}
	if old.Kind != "sighting" && old.Kind != "place" {
		return true
	}
	_, value, ok := strings.Cut(text, "不是"+old.Entity+"，是")
	value = strings.Trim(value, " 。！")
	if !ok || !label(value) || strings.ContainsAny(value, "，,、或") || value == old.Entity || strings.ContainsAny(value, "猫狗人孩他她我") {
		return true
	}
	replacement := Fact{ID: "M" + uuid.NewString(), Candidate: Candidate{Entity: value, Place: old.Place, Kind: old.Kind},
		Source: Source{Task: task, Evidence: "U1", Kind: "user", At: at}, Valid: old.Valid, Retain: old.Retain, Status: "active", Reason: "user_correction", Supersedes: id}
	b.Facts = append(b.Facts, replacement)
	return true
}
