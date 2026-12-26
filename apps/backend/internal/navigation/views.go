package navigation

import "math"

// One camera exposure in the odometry frame. Never use a simulator pose,
// visual labels, or estimates of the task target here.
type exposure struct {
	id        string
	at        Point
	yaw, area float64
}

type View struct {
	ID          string  `json:"frame"`
	X           float64 `json:"x_m"`
	Y           float64 `json:"y_m"`
	Yaw         int     `json:"heading_deg"`
	Translation float64 `json:"translation_since_previous_m"`
	Gain        float64 `json:"new_grid_m2"`
}

// Spatial is descriptive. Angles in the grid profile are relative to the
// current heading. The observations use the common local frame instead.
type Spatial struct {
	Views    []View    `json:"frame_poses"`
	Nearby   []string  `json:"previous_views_within_15cm_and_20deg"`
	Forward  float64   `json:"net_displacement_m"`
	Bearings []int     `json:"relative_bearings_deg"`
	Corridor []float64 `json:"mapped_clear_length_m_not_motion_limits"`
}

func hundredth(x float64) float64 { return math.Round(100*x) / 100 }
func (b *Controller) Spatial() Spatial {
	s := Spatial{Forward: hundredth(b.p.length()), Nearby: []string{}}
	var prev exposure
	for i, f := range b.views {
		s.Views = append(s.Views, View{f.id, hundredth(f.at.X), hundredth(f.at.Y),
			int(math.Round(math.Remainder(f.yaw/rad, 360))), hundredth(f.at.delta(prev.at).length()), hundredth(f.area - prev.area)})
		if i+1 < len(b.views) && f.at.delta(b.p).length() <= .15 && math.Abs(math.Remainder(f.yaw-b.heading, 2*math.Pi)) <= 20*rad {
			s.Nearby = append(s.Nearby, f.id)
		}
		prev = f
	}
	if !b.confirmed || !b.Ready() || b.frame == "" {
		return s
	}
	// Fixed angular samples of the existing map, including the rear. No
	// sensor, ray cast, sorting, target selection or new map writes.
	wall, _ := b.g.clearance()
	for deg := -150; deg <= 180; deg += 30 {
		s.Bearings = append(s.Bearings, deg)
		u := polar(b.heading + float64(deg)*rad)
		length := 0.
		for k := 1; k <= 40; k++ {
			d := float64(k) * resolution
			if !clearLine(wall, b.p, b.p.add(u.mul(d))) {
				break
			}
			length = d
		}
		s.Corridor = append(s.Corridor, hundredth(length))
	}
	return s
}
