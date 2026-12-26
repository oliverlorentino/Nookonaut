package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/navigation"
)

type model interface {
	decide(context.Context, *prompt, input, [][]byte) ([]byte, error)
}

var errModelEnvelope = errors.New("invalid model response")

type chat struct {
	endpoint, key, name string
	cloud               bool
	client              *http.Client
}

func newChat(endpoint, key, name, mode string) (*chat, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || name == "" {
		return nil, errors.New("configure NOOK_MODEL_URL and NOOK_MODEL_NAME")
	}
	switch mode {
	case "local":
		ip := net.ParseIP(u.Hostname())
		local := ip.IsLoopback() || ip.IsPrivate() || u.Hostname() == "localhost" || u.Hostname() == "host.docker.internal"
		if !local || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("local model must use loopback, host.docker.internal or a private IP")
		}
	case "cloud":
		if u.Scheme != "https" {
			return nil, errors.New("cloud model requires HTTPS")
		}
	default:
		return nil, errors.New("NOOK_MODEL_MODE must be local or cloud")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	// Managed cloud runners may require an HTTPS proxy. Never forward
	// local model requests or their credentials through that proxy.
	if mode == "cloud" && os.Getenv("NOOK_MODEL_USE_ENV_PROXY") == "1" {
		tr.Proxy = http.ProxyFromEnvironment
	}
	tr.MaxConnsPerHost = 4
	client := &http.Client{
		Transport:     tr,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &chat{endpoint: endpoint, key: key, name: name, cloud: mode == "cloud", client: client}, nil
}

const contract = `
每轮只输出一个 JSON 对象，顶层必须有 decision，另可包含 plan、assessment。kind、text、outcome、evidence、name、arguments 等决定字段只能放在 decision 内。每次只选一种决定，不要输出 Markdown。
普通回答 {"decision":{"kind":"answer","outcome":"success","text":"你好","evidence":[]}}
观察目标 {"plan":{"intent":"observe","goal":"看蓝杯","scope":"客厅","subgoals":["核对现场"]},"assessment":{"frame_id":"F1","target":"found","entity":"蓝杯","place":"茶几","clear":true},"decision":{"kind":"answer","outcome":"success","text":"蓝杯在茶几上。","evidence":["F1"]}}
仅描述画面时可省略 assessment，仍要引用最新真实帧。outcome 也可为 partial 或 failed。
追问 {"decision":{"kind":"ask_user","question":"哪一个杯子？","missing":"颜色"}}
有 interrupted 时，第一轮除 ignore 外必须在顶层 plan 内写 relation。回答上次追问时用 amend，例如 {"plan":{"relation":"amend"},"decision":{"kind":"call","name":"observe","arguments":{}}}，仅在 available 有 observe 时可用。普通闲聊直接 answer，无需创建后续任务。
忽略 {"decision":{"kind":"ignore"}}
调用 {"decision":{"kind":"call","name":"observe","arguments":{}}}。只用 available 及 tools 中列出的工具与参数。剩一步直接回答或澄清。
intent 取 dialogue、observe、history、locate、explain、search、navigate、device 或 memory。只有插话才填 relation，取 resume、amend、replace、side、wait、cancel。最多六个子目标。
assessment 只针对最后一张图，target 取 found、empty 或 unknown。用原话的对象名称。遮挡或不确定填 unknown 和 clear=false。
`

func (c *chat) decide(ctx context.Context, p *prompt, in input, frames [][]byte) ([]byte, error) {
	meta, err := json.Marshal(struct {
		input
		Tools []toolSpec `json:"tools"`
	}{in, availableSpecs(in.Available)})
	if err != nil {
		return nil, err
	}
	parts := []any{map[string]string{"type": "text", "text": string(meta)}}
	for i, img := range frames {
		if spatial, ok := in.Motion["spatial"].(navigation.Spatial); ok {
			if len(in.Frames) != len(frames) {
				return nil, errors.New("frame count mismatch")
			}
			idx := slices.IndexFunc(spatial.Views, func(v navigation.View) bool { return v.ID == in.Frames[i] })
			if idx < 0 || i+1 == len(frames) && idx != len(spatial.Views)-1 {
				return nil, errors.New("camera pose and frame mismatch")
			}
			v := spatial.Views[idx]
			label := "历史"
			if i+1 == len(frames) {
				label = "当前"
			}
			caption := fmt.Sprintf("%s %s，局部位置 (%.2f, %.2f) m，朝向 %d°", label, v.ID, v.X, v.Y, v.Yaw)
			parts = append(parts, map[string]string{"type": "text", "text": caption})
		}
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img)}})
	}
	payload := map[string]any{"model": c.name, "messages": []any{
		map[string]string{"role": "system", "content": p.text + contract},
		map[string]any{"role": "user", "content": parts}},
		"response_format": map[string]string{"type": "json_object"}, "max_tokens": 700}
	if c.cloud && c.endpoint == "https://api.deepseek.com/chat/completions" && c.name == "deepseek-flash" && os.Getenv("NOOK_DEEPSEEK_FAST") == "1" {
		payload["thinking"] = map[string]string{"type": "disabled"}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	r, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("model status %d", r.StatusCode)
	}
	var reply struct {
		Choices []struct{ Message struct{ Content string } }
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 128<<10))
	if err = dec.Decode(&reply); errors.Is(err, context.DeadlineExceeded) {
		// A timeout may occur after the HTTP headers, while reading JSON.
		return nil, context.DeadlineExceeded
	}
	if err != nil || len(reply.Choices) != 1 {
		return nil, errModelEnvelope
	}
	return []byte(strings.TrimSpace(reply.Choices[0].Message.Content)), nil
}
