package main

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"math"
	"time"
)

type assessment struct {
	Frame  string `json:"frame_id"`
	Target string `json:"target"`
	Entity string `json:"entity"`
	Place  string `json:"place"`
	Clear  bool   `json:"clear"`
}
type frameInfo struct {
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
	if len(r.frames) >= t.frameLimit() || !t.phone.Camera {
		return false
	}
	var info frameInfo
	if t.world != nil {
		info.Scene = t.world.Observe()
	} else {
		if t.capture == nil {
			return false
		}
		for {
			if ctx.Err() != nil || r.attempts >= 3 {
				return false
			}
			r.attempts++
			img := t.capture(ctx)
			if len(img) == 0 || ctx.Err() != nil {
				return false
			}
			var ok bool
			info, ok = measure(img)
			if ok && info.usable() {
				r.imgs = append(r.imgs, img)
				break
			}
			if r.retried {
				return false
			}
			r.retried = true
		}
	}
	info.At = time.Now().UTC()
	info.Lens = t.phone.Lens
	info.ID = fmt.Sprintf("F%d", len(r.frames)+1)
	r.frames = append(r.frames, info)
	r.in.Frames = append(r.in.Frames, info.ID)
	r.evidence[info.ID] = true
	r.in.Results = append(r.in.Results, fields{"observe": info})
	r.current.Evidence = info.ID
	r.requiredFrame = info.ID
	r.assessment = nil
	return true
}

func (t *task) frameLimit() int {
	if t.world != nil {
		return 6
	}
	return 2
}
