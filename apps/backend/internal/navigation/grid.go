// Package navigation builds a local map from wheel, gyro and range measurements.
// Coordinates are metres relative to the initial axle centre, +X forward, +Y left.
package navigation

import (
	"container/heap"
	"math"
	"sort"
)

const (
	side       = 241
	origin     = side / 2
	resolution = .05
	rad        = math.Pi / 180
)

type Point struct{ X, Y float64 }

func polar(h float64) Point         { return Point{math.Cos(h), math.Sin(h)} }
func (p Point) add(q Point) Point   { return Point{p.X + q.X, p.Y + q.Y} }
func (p Point) mul(k float64) Point { return Point{p.X * k, p.Y * k} }
func (p Point) length() float64     { return math.Hypot(p.X, p.Y) }
func (p Point) delta(q Point) Point { return Point{p.X - q.X, p.Y - q.Y} }
func index(x, y int) int {
	if x < 0 || y < 0 || x >= side || y >= side {
		return -1
	}
	return x*side + y
}
func cell(p Point) int {
	return index(origin+int(math.RoundToEven(p.X/resolution)), origin+int(math.RoundToEven(p.Y/resolution)))
}
func metres(i int) Point {
	return Point{float64(i/side-origin) * resolution, float64(i%side-origin) * resolution}
}

type Calibration struct {
	Height  int        `json:"tof_height_mm"`
	Forward int        `json:"tof_x_mm"`
	Pitch   float64    `json:"tof_down_deg"`
	Angles  [3]float64 `json:"tof_angles_deg"`
	Limit   int        `json:"tof_max_mm"`
	Wheel   int        `json:"wheel_mm"`
	Ticks   int        `json:"encoder_ticks"`
	VFOV    float64    `json:"vfov_deg"`
}

func (c Calibration) Valid() bool {
	return c.Height > 0 && c.Height <= 500 && c.Forward >= 0 && c.Forward <= 200 && c.Pitch >= 0 && c.Pitch < 45 && c.Limit >= 400 && c.Limit <= 2000 && c.Wheel >= 30 && c.Wheel <= 100 && c.Ticks >= 100 && c.Ticks <= 20000 && c.VFOV > 10 && c.VFOV < 150 && c.Angles[0] > 0 && c.Angles[0] <= 90 && c.Angles[1] == 0 && c.Angles[2] < 0 && c.Angles[2] >= -90
}

type grid struct {
	cells   [side * side]byte // unknown, observed free, hit
	visited []Point
	invalid int
	known   int
}

func (g *grid) integrate(c Calibration, p Point, h float64, mm [3]int) []int {
	prev := g.cells
	pitch := c.Pitch * rad
	ground := float64(c.Height) * .001 / math.Sin(pitch)
	set := func(i int, v byte) {
		if i >= 0 {
			g.cells[i] = v
		}
	}
	for k, d := range mm {
		if d == -1 {
			continue
		}
		if d <= 0 || d > c.Limit {
			g.invalid++
			continue
		}
		src := p.add(polar(h).mul(float64(c.Forward) * .001)).add(polar(h + math.Pi/2).mul(float64(1-k) * .034))
		u := polar(h + c.Angles[k]*rad)
		v := Point{-u.Y, u.X}
		length := float64(d) * .001 * math.Cos(pitch)
		// Only clear a narrow strip inside each cone. A return on the
		// predicted floor plane isn't evidence of a vertical wall.
		for i := 0; float64(i)*.025 < length-.045; i++ {
			s := float64(i) * .025
			center := src.add(u.mul(s))
			for a := -1; a <= 1; a++ {
				set(cell(center.add(v.mul(float64(a)*min(.045, .045*s)))), 1)
			}
		}
		if float64(d)*.001 < ground-.075 {
			set(cell(src.add(u.mul(length))), 2)
		}
	}
	center := cell(p)
	if center >= 0 {
		for a := -2; a <= 2; a++ {
			for b := -2; b <= 2; b++ {
				set(index(center/side+a, center%side+b), 1)
			}
		}
	}
	var changes []int
	for i, v := range g.cells {
		if prev[i] != v {
			if prev[i] == 0 {
				g.known++
			}
			changes = append(changes, 3*i+int(v))
		}
	}
	return changes
}

type node struct {
	id   int
	cost float64
}
type queue []node

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	return q[i].cost < q[j].cost || q[i].cost == q[j].cost && q[i].id < q[j].id
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(v any)   { *q = append(*q, v.(node)) }
func (q *queue) Pop() any     { n := len(*q) - 1; v := (*q)[n]; *q = (*q)[:n]; return v }

// Compute exact obstacle distance and cap unknown-space clearance at 40 cm.
func (g *grid) clearance() ([]float64, []bool) {
	wall := make([]float64, len(g.cells))
	goal := make([]bool, len(g.cells))
	var hits []int
	for i, v := range g.cells {
		if v == 2 {
			hits = append(hits, i)
		}
	}
	for i, v := range g.cells {
		if v != 1 {
			continue
		}
		x, y := i/side, i%side
		gap := 64
		for a := -7; a <= 7; a++ {
			for b := -7; b <= 7; b++ {
				if d := a*a + b*b; d < gap {
					j := index(x+a, y+b)
					if j < 0 || g.cells[j] == 0 {
						gap = d
					}
				}
			}
		}
		if gap < 4 {
			continue
		}
		best := 2 * side * side
		for _, j := range hits {
			a, b := x-j/side, y-j%side
			best = min(best, a*a+b*b)
		}
		dist := math.Sqrt(float64(best)) * resolution
		if dist > .41 {
			wall[i] = dist
			goal[i] = dist >= .49 && gap >= 52
		}
	}
	return wall, goal
}

// Count unknown cells visible from a candidate on the *estimated grid*.
// This scoring pass has no sensor or physics interface.
func (g *grid) gain(i int) float64 {
	n := 0
	for k := 0; k < 48; k++ {
		u := polar(2 * math.Pi * float64(k) / 48)
		for r := 1; r < 40; r++ {
			j := index(int(math.RoundToEven(float64(i/side)+u.X*float64(r))), int(math.RoundToEven(float64(i%side)+u.Y*float64(r))))
			if j < 0 || g.cells[j] == 2 {
				break
			}
			if g.cells[j] == 0 {
				n++
			}
		}
	}
	return float64(n)
}

type option struct {
	path  []Point
	score float64
}

// One traversal. Keep distinct directions so the caller can choose, including none.
func (g *grid) options(pos Point) []option {
	start := cell(pos)
	if start < 0 || g.cells[start] != 1 {
		return nil
	}
	wall, goal := g.clearance()
	var sectors [8]node
	parent := walk(wall, start, func(i int, cost float64) bool {
		if goal[i] && i != start {
			novelty := metres(i).delta(pos).length()
			for _, p := range g.visited {
				novelty = min(novelty, metres(i).delta(p).length())
			}
			if novelty >= .56 {
				value := (g.gain(i) + 150*min(novelty, 1.5)) * min(novelty/.85, 1) / (1 + .20*cost)
				v := metres(i).delta(pos)
				k := (int(math.Round(math.Atan2(v.Y, v.X)/(math.Pi/4))) + 8) % 8
				if value > sectors[k].cost {
					sectors[k] = node{i, value}
				}
			}
		}

		return false
	})
	sort.SliceStable(sectors[:], func(i, j int) bool { return sectors[i].cost > sectors[j].cost })
	var choices []option
	for _, n := range sectors {
		if n.cost < 100 {
			continue
		}
		path := shortcut(wall, parent, start, n.id, pos)
		if len(path) == 0 {
			continue
		}
		distinct := true
		for _, old := range choices {
			if path[len(path)-1].delta(old.path[len(old.path)-1]).length() < .36 {
				distinct = false
			}
		}
		if distinct {
			choices = append(choices, option{path, n.cost})
		}
	}
	return choices
}
func shortcut(wall []float64, parent map[int]int, start, best int, pos Point) []Point {
	// Trace back, shortcut only over known clear floor, then cap the
	// distance before the next camera check.
	var path []int
	for i := best; i != start; i = parent[i] {
		path = append(path, i)
	}
	var result []Point
	remaining := 1.35
	for len(path) > 0 {
		found := false
		for j, id := range path {
			dst := metres(id)
			if !clearLine(wall, pos, dst) {
				continue
			}
			v := dst.delta(pos)
			d := v.length()
			if d > remaining {
				if remaining > .12 {
					result = append(result, pos.add(v.mul(remaining/d)))
				}
				return result
			}
			result = append(result, dst)
			remaining -= d
			pos = dst
			path = path[:j]
			found = true
			break
		}
		if !found || len(result) > 20 {
			return nil
		}
	}
	return result
}
func clearLine(wall []float64, src, dst Point) bool {
	v := dst.delta(src)
	n := int(math.Ceil(v.length() / (resolution / 4)))
	prev := cell(src)
	if prev < 0 || wall[prev] == 0 {
		return false
	}
	for i := 1; i <= n; i++ {
		id := cell(src.add(v.mul(float64(i) / float64(n))))
		if id < 0 || wall[id] == 0 || wall[index(id/side, prev%side)] == 0 || wall[index(prev/side, id%side)] == 0 {
			return false
		}
		prev = id
	}
	return true
}

// Dijkstra shared by candidate generation and fixed-goal replanning.
// Diagonal steps require both adjacent orthogonal cells to be traversable.
func walk(wall []float64, start int, visit func(int, float64) bool) map[int]int {
	cost := map[int]float64{start: 0}
	parent := map[int]int{}
	todo := queue{{start, 0}}
	for len(todo) > 0 {
		n := heap.Pop(&todo).(node)
		i := n.id
		if n.cost != cost[i] {
			continue
		}

		if visit(i, n.cost) {
			break
		}
		for a := -1; a <= 1; a++ {
			for b := -1; b <= 1; b++ {
				j := index(i/side+a, i%side+b)
				if i == j || j < 0 || wall[j] == 0 || a*b != 0 && (wall[i+a*side] == 0 || wall[i+b] == 0) {
					continue
				}
				d := n.cost + resolution*math.Hypot(float64(a), float64(b))*(1+.09/max(.07, wall[j]-.36))
				if old, seen := cost[j]; !seen || d < old {
					cost[j] = d
					parent[j] = i
					heap.Push(&todo, node{j, d})
				}
			}
		}
	}

	return parent
}

func (g *grid) routeTo(src, dst Point, budget float64) []Point {
	wall, _ := g.clearance()
	start, end := cell(src), cell(dst)
	if start < 0 || end < 0 || wall[start] == 0 || wall[end] == 0 || dst.delta(src).length() > budget {
		return nil
	}
	if clearLine(wall, src, dst) {
		return []Point{dst}
	}
	parent := walk(wall, start, func(i int, _ float64) bool { return i == end })
	if _, ok := parent[end]; !ok {
		return nil
	}
	route := shortcut(wall, parent, start, end, src)
	if len(route) == 0 || route[len(route)-1].delta(dst).length() > .04 {
		return nil
	}
	route[len(route)-1] = dst
	for _, p := range route {
		budget -= p.delta(src).length()
		if budget < 0 || !clearLine(wall, src, p) {
			return nil
		}
		src = p
	}
	return route
}
