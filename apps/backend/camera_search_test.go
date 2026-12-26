package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/sim"
)

func cameraTask(t *testing.T, places ...string) task {
	t.Helper()
	floor := sim.Scenario{Grid: []string{"....."}, Cell: .1}
	for i, place := range places {
		floor.Views = append(floor.Views, sim.Scene{Point: sim.Point{X: i + 1}, Area: "客厅", Hint: place, Visible: "不得发送的隐藏标记"})
	}
	w, err := sim.New(floor)
	if err != nil {
		t.Fatal(err)
	}
	return task{world: w, phone: device{Lens: "front", Camera: true}, capture: func(context.Context) []byte { w.Observe(); return testJPEG() }}
}
func nav(id string) string {
	return fmt.Sprintf(`{"kind":"call","name":"navigate_to","arguments":{"target_id":%q}}`, id)
}

func TestCameraSearchUsesOnlyReturnedPlacesAndJPEG(t *testing.T) {
	j := cameraTask(t, "茶几", "电视柜", "书架")
	i := 0
	j.engine = fake(func(_ context.Context, _ *prompt, in input, imgs [][]byte) ([]byte, error) {
		raw, _ := json.Marshal(in)
		if strings.Contains(string(raw), "隐藏标记") || len(imgs) != i || in.Search == nil || len(in.Search.Next) != 3-i || len(in.Search.Checked) != i {
			t.Fatalf("bad camera input: %s", raw)
		}
		if i == 3 {
			return []byte(`{"assessment":{"frame_id":"F3","target":"found","entity":"蓝杯","place":"书架","clear":true},"kind":"answer","outcome":"success","evidence":["A3","F3"],"text":"蓝杯在书架上。"}`), nil
		}
		if !slices.Contains(in.Available, "navigate_to") {
			t.Fatal("cannot continue")
		}
		i++
		return []byte(nav(in.Search.Next[0].ID)), nil
	})
	out := j.run(t.Context(), "帮我找客厅的蓝杯")
	if j.plan.State != succeeded || len(j.book.Facts) != 1 || j.book.Facts[0].Place != "书架" || out.text != "蓝杯在书架上。" {
		t.Fatal(out, j.plan, j.book)
	}
}

func TestCameraSearchNoMotionAndPositionChecks(t *testing.T) {
	for _, text := range []string{"原地帮我找蓝杯", "帮我找蓝杯"} {
		j := cameraTask(t, "茶几")
		j.engine = scripted(t, nav("V2-0"), `{"assessment":{"frame_id":"F1","target":"found","entity":"蓝杯","place":"书架","clear":true},"decision":{"kind":"answer","outcome":"success","evidence":["A1","F1"],"text":"在书架。"}}`)
		j.run(t.Context(), text)
		if strings.HasPrefix(text, "原地") && j.world.(*sim.World).Position != j.world.(*sim.World).Origin || j.plan.State == succeeded || len(j.book.Facts) != 0 {
			t.Fatal(text, j.plan)
		}
	}
}

func TestCameraFinalRetryCannotAct(t *testing.T) {
	for _, again := range []bool{false, true} {
		j := cameraTask(t, "茶几")
		n := 0
		j.engine = fake(func(_ context.Context, _ *prompt, in input, _ [][]byte) ([]byte, error) {
			n++
			switch n {
			case 1:
				return []byte(nav(in.Search.Next[0].ID)), nil
			case 2:
				return []byte(`{"plan":{"requires":[]},"decision":{}}`), nil
			case 3:
				if len(in.Available) > 0 || in.Search.Correction == "" {
					t.Fatal(in)
				}
				if again {
					return []byte(nav("V2-0")), nil
				}
				return []byte(assessed("F1", "empty", `{"kind":"answer","outcome":"partial","text":"茶几没看到。","evidence":["F1"]}`)), nil
			default:
				t.Fatal("unbounded retry")
				return nil, nil
			}
		})
		j.run(t.Context(), "帮我找蓝杯")
		if n != 3 || again && j.plan.State != failed || !again && j.plan.State != partial {
			t.Fatal(j.plan)
		}
	}
}
func TestModelProxyIsCloudOptIn(t *testing.T) {
	for _, tc := range []struct {
		mode, flag string
		want       bool
	}{{"local", "1", false}, {"cloud", "", false}, {"cloud", "1", true}} {
		t.Setenv("NOOK_MODEL_USE_ENV_PROXY", tc.flag)
		c, err := newChat("https://127.0.0.1/v1", "", "test", tc.mode)
		if err != nil || (c.client.Transport.(*http.Transport).Proxy != nil) != tc.want {
			t.Fatal(tc, err)
		}
	}
}
