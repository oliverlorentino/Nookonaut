package memory

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

var now = time.Date(2026, 3, 23, 8, 0, 0, 0, time.UTC)

func shot(b *Book, at time.Time, task, pos string) string {
	id, _ := b.Consider(Candidate{"钥匙", pos, "sighting"}, Context{Source: Source{task, "F1", "frame", at}, Request: "找钥匙", Focused: true, Confirmed: true})
	return id
}
func used(h []Hit, use string) bool {
	return slices.ContainsFunc(h, func(x Hit) bool { return x.Use == use })
}
func TestM01EvidenceGate(t *testing.T) {
	for _, tc := range []struct {
		entity, pos, req string
		private, ok      bool
	}{
		{"钥匙", "蓝碗", "找钥匙", false, true}, {"鞋", "门口", "找钥匙", false, false},
		{"钥匙", "密码1234", "找钥匙", false, false}, {"钥匙", "蓝碗", "找钥匙", true, false},
		{"猫", "厨房", "找猫", false, false}, {"钥匙", "蓝碗", "密码纸上的钥匙", false, false},
	} {
		b := Book{}
		id, _ := b.Consider(Candidate{tc.entity, tc.pos, "sighting"}, Context{Source: Source{"task", "F1", "frame", now}, Request: tc.req, Private: tc.private, Focused: true, Confirmed: true})
		if (id != "") != tc.ok {
			t.Error(tc)
		}
	}
}
func TestM02DuplicateObservationReadDoesNotRenew(t *testing.T) {
	b := Book{}
	for i := range 12 {
		shot(&b, now.Add(time.Duration(i)*time.Second), "task", "蓝碗")
	}
	for range 10 {
		if used(b.Recall(Query{Text: "钥匙", Purpose: "usual", Now: now.Add(time.Hour)}), "suggestion") {
			t.Fatal("habit from one visit")
		}
	}
	if len(b.Facts) != 1 || !b.Facts[0].Valid.Equal(now.Add(day)) {
		t.Fatal(b)
	}
}
func TestM03HabitRecomputedFromDistinctDays(t *testing.T) {
	b := Book{}
	q := Query{Text: "钥匙", Purpose: "usual", Now: now.Add(5 * day)}
	for i, p := range []string{"蓝碗", "蓝碗", "书桌", "蓝碗", "书桌"} {
		at := now.Add(time.Duration(i) * day)
		shot(&b, at, fmt.Sprint(i), p)
		h := b.Recall(q)
		if used(h, "suggestion") != (i == 3) {
			t.Fatal(i, h)
		}
		if i == 3 && (h[0].Days != 3 || h[0].Total != 4) {
			t.Fatal(h)
		}
	}
	b.Erase("task", "4")
	if !used(b.Recall(q), "suggestion") {
		t.Fatal("did not recalculate")
	}
	b.Correct(b.Facts[0].ID)
	if used(b.Recall(q), "suggestion") {
		t.Fatal("revoked evidence")
	}
}
func TestM04OcclusionIsNotNegativeEvidence(t *testing.T) {
	b := Book{}
	shot(&b, now, "a", "蓝碗")
	q := Query{Text: "钥匙", Now: now.Add(time.Hour), Purpose: "search"}
	for _, clear := range []bool{false, true} {
		b.Consider(Candidate{"钥匙", "蓝碗", "empty"}, Context{Source: Source{"b", "F1", "frame", q.Now}, Request: "看钥匙", Confirmed: clear, Focused: true})
		if used(b.Recall(q), "clue") == clear {
			t.Fatal(b)
		}
	}
	q.Purpose = "history"
	if !used(b.Recall(q), "past_only") {
		t.Fatal("lost past")
	}
}
func TestM05RetryAfterCorrection(t *testing.T) {
	b := Book{}
	id := shot(&b, now, "a", "蓝碗")
	if !b.Correct(id) || shot(&b, now, "a", "蓝碗") != "" || len(b.Recall(Query{Text: "钥匙", Now: now, Purpose: "history"})) != 0 {
		t.Fatal(b)
	}
}
func TestM08Ambiguity(t *testing.T) {
	b := Book{}
	for i, name := range []string{"车钥匙", "家门钥匙"} {
		b.Consider(Candidate{name, "桌", "sighting"}, Context{Source: Source{fmt.Sprint(i), "F1", "frame", now}, Request: "找" + name, Confirmed: true, Focused: true})
	}
	h := b.Recall(Query{Text: "钥匙", Now: now})
	if len(h) != 2 || !used(h, "clarify") || used(h, "clue") {
		t.Fatal(h)
	}
	b = Book{}
	shot(&b, now, "1", "桌")
	shot(&b, now, "2", "碗")
	if used(b.Recall(Query{Text: "钥匙", Now: now}), "clue") {
		t.Fatal("merged two sightings")
	}
}
func TestM09TwoExpiryTimes(t *testing.T) {
	b := Book{}
	shot(&b, now, "task", "蓝碗")
	for _, tc := range []struct {
		age     time.Duration
		purpose string
		n       int
	}{
		{day - time.Second, "search", 1}, {day, "search", 0}, {day, "history", 1}, {14 * day, "history", 0},
	} {
		if len(b.Recall(Query{Text: "钥匙", Now: now.Add(tc.age), Purpose: tc.purpose})) != tc.n {
			t.Fatal(tc)
		}
	}
	b.Sweep(now.Add(14 * day))
	if len(b.Facts) != 0 {
		t.Fatal(b)
	}
}
func TestM11AndM12PreferenceSurvivesSelectiveDeletion(t *testing.T) {
	b := Book{}
	id := shot(&b, now, "1", "蓝碗")
	for _, explicit := range []bool{false, true} {
		ref, _ := b.Consider(Candidate{"钥匙", "蓝碗", "preference"}, Context{Source: Source{"2", "U1", "user", now}, Request: "找钥匙看蓝碗", Confirmed: true, Explicit: explicit})
		if (ref != "") != explicit {
			t.Fatal(b)
		}
	}
	if !b.Erase("fact", id) || len(b.Facts) != 1 || b.Facts[0].Kind != "preference" {
		t.Fatal(b)
	}
	if !b.Erase("entity", "钥匙") || len(b.Facts) > 0 {
		t.Fatal(b)
	}
}
func TestAliasDateRangeAndConflict(t *testing.T) {
	b := Book{}
	shot(&b, now, "1", "蓝碗")
	for i, c := range []Candidate{{"钥匙", "小金", "alias"}, {"厨房", "东门", "place"}, {"卫生间", "东门", "place"}} {
		b.Consider(c, Context{Source: Source{fmt.Sprint(i), "U1", "user", now}, Request: c.Entity + c.Place, Confirmed: true, Explicit: true})
	}
	q := Query{Text: "小金", Kind: "event", Now: now, Since: now, Until: now.Add(time.Hour)}
	if len(b.Recall(q)) != 1 {
		t.Fatal(b)
	}
	q.Until = now
	if len(b.Recall(q)) != 0 {
		t.Fatal("exclusive upper bound")
	}
	if !used(b.Recall(Query{Text: "东门", Now: now, Kind: "place"}), "clarify") {
		t.Fatal("room conflict")
	}
}
