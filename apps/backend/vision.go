package main

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
)

type assessment struct {
	Frame  string `json:"frame_id"`
	Target string `json:"target"`
	Entity string `json:"entity"`
	Place  string `json:"place"`
	Clear  bool   `json:"clear"`
}
type frameInfo struct {
	LowDetail  bool      `json:"low_detail,omitempty"`
	Place      string    `json:"camera_place,omitempty"`
	ID         string    `json:"id"`
	Lens       string    `json:"lens"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	Brightness float64   `json:"brightness"`
	Contrast   float64   `json:"contrast"`
	Detail     float64   `json:"detail"`
	At         time.Time `json:"received"`
	Scene      string    `json:"simulated_scene,omitempty"`
	samples    []float64
}

func measure(data []byte) (frameInfo, bool) {
	var info frameInfo
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 960 || cfg.Height > 1920 {
		return info, false
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return info, false
	}
	info.Width, info.Height = cfg.Width, cfg.Height
	var total, square, edges float64
	for y := 0; y < cfg.Height; y += max(1, cfg.Height/60) {
		var prev float64
		for x := 0; x < cfg.Width; x += max(1, cfg.Width/80) {
			red, green, blue, _ := img.At(x, y).RGBA()
			value := float64(299*red+587*green+114*blue) / 257000
			if x > 0 {
				edges += math.Abs(value - prev)
			}
			prev = value
			info.samples = append(info.samples, value)
			total += value
			square += value * value
		}
	}
	n := float64(len(info.samples))
	info.Brightness = total / n
	info.Contrast = math.Sqrt(max(0, square/n-info.Brightness*info.Brightness))
	info.Detail = edges / n
	return info, true
}
func (i frameInfo) usable() bool {
	return i.Brightness > 6 && i.Brightness < 249 && i.Contrast >= 3 && i.Detail >= .75
}
func difference(a, b frameInfo) (float64, bool) {
	if a.Width != b.Width || a.Height != b.Height || a.Lens != b.Lens || len(a.samples) == 0 || len(a.samples) != len(b.samples) {
		return 0, false
	}
	var n float64
	for i, v := range a.samples {
		n += math.Abs(v - b.samples[i])
	}
	return n / float64(len(a.samples)), true
}

// A point observation may retry quality once across the whole turn. Old or
// blurred images are never silently substituted for the requested view.
func (t *task) observe(ctx context.Context, r *run) bool {
	if len(r.frames) >= t.frameLimit() || t.plan.FramesUsed >= t.frameLimit() || !t.phone.Camera {
		return false
	}
	var info frameInfo
	if t.scriptedScene() {
		info.Scene = t.world.(interface{ Observe() string }).Observe()
	} else {
		if t.capture == nil {
			return false
		}
		for {
			if ctx.Err() != nil || r.attempts >= t.frameLimit()+1 {
				return false
			}
			r.attempts++
			img := t.capture(ctx)
			if len(img) == 0 || ctx.Err() != nil {
				return false
			}
			var ok bool
			info, ok = measure(img)
			// A decoded, well-exposed but textureless image is useful for
			// orientation on the simulator. It cannot support a sighting.
			_, physical := t.world.(*navigation.Controller)
			info.LowDetail = physical && ok && !info.usable() && info.Brightness > 6 && info.Brightness < 249
			if ok && (info.usable() || info.LowDetail) {
				r.imgs = append(r.imgs, img)
				break
			}
			if r.retried {
				return false
			}
			r.retried = true
		}
	}
	if t.world != nil && !t.scriptedScene() {
		info.Place = t.world.Place()
	}
	info.At = time.Now().UTC()
	info.Lens = t.phone.Lens
	info.ID = fmt.Sprintf("F%d", len(r.frames)+1)
	if b, ok := t.world.(*navigation.Controller); ok {
		t.plan.FramesUsed++
		info.ID = fmt.Sprintf("F%d", t.plan.FramesUsed)
		b.Frame(info.ID, t.plan.FramesUsed)
		if prev := b.MatchedFrame(); prev != "" {
			for _, f := range r.frames {
				if f.ID == prev {
					if delta, ok := difference(f, info); ok && delta > 22 && f.QualityImproved(info) {
						b.ChangedView()
					}
				}
			}
		}
	} else if b, ok := t.world.(interface{ Frame(string, int) }); ok {
		b.Frame(info.ID, len(r.frames)+1)
	}
	r.frames = append(r.frames, info)

	r.in.Frames = append(r.in.Frames, info.ID)
	r.evidence[info.ID] = true
	r.in.Results = append(r.in.Results, fields{"observe": info})
	r.current.Evidence = info.ID
	r.requiredFrame = info.ID
	r.assessment = nil
	return true
}

// Text-only grid fixtures have a scene oracle. Camera simulations must
// use exactly the same evidence checks as a live image, with no oracle.
func (t *task) scriptedScene() bool {
	_, ok := t.world.(interface{ Observe() string })
	return ok && t.capture == nil
}

func (t *task) frameLimit() int {
	if _, ok := t.world.(interface{ Snapshot() map[string]any }); ok {
		return 18
	}
	if t.world != nil {
		return 6
	}
	return 2
}

// Keep a bounded progress note for interruptions. It carries no reusable
// evidence ID and cannot satisfy the next turn's fresh-frame requirement.
func (r *run) lowDetail() bool { return len(r.frames) > 0 && r.frames[len(r.frames)-1].LowDetail }

func (t *task) noteObservation(r *run) {
	if r.lowDetail() {
		return
	}
	a := r.assessment
	if t.plan.Private || !validText(a.Place, 40) || memory.Sensitive(a.Place+a.Entity) || !strings.Contains(t.plan.Request, a.Entity) {
		return
	}
	if t.scriptedScene() && !strings.Contains(r.frames[len(r.frames)-1].Scene, a.Place) {
		return
	}
	status := "未看清"
	if a.Clear {
		if a.Target == "empty" {
			status = "可见范围未发现"
		}
		if a.Target == "found" && (!t.scriptedScene() || strings.Contains(r.frames[len(r.frames)-1].Scene, a.Entity)) {
			status = "当时看到"
		}
	}
	if len(r.frames) > 0 && r.in.Motion != nil {
		check := Check{t.plan.Revision, a.Frame, a.Entity, a.Place, status, r.frames[len(r.frames)-1].At}
		list := t.plan.Checks
		if n := len(list); n > 0 && list[n-1].Frame == check.Frame && list[n-1].Revision == check.Revision {
			list[n-1] = check
		} else {
			list = append(list, check)
		}
		t.plan.Checks = list[max(0, len(list)-12):]
	}
	note := a.Place + "，" + status + a.Entity
	if !slices.Contains(t.plan.Progress, note) {
		t.mark(checking, note)
	}
}

// Evidence quality is independent of the model's own description.
func (f frameInfo) QualityImproved(now frameInfo) bool {
	return !now.LowDetail && (f.LowDetail || now.Detail > 1.5*f.Detail)
}
