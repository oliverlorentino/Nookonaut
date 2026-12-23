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
	"strings"
	"time"
)

type model interface {
	decide(context.Context, *prompt, input, [][]byte) ([]byte, error)
}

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
	tr.MaxConnsPerHost = 4
	client := &http.Client{
		Transport:     tr,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &chat{endpoint: endpoint, key: key, name: name, cloud: mode == "cloud", client: client}, nil
}

const contract = `
每次只输出以下一种 JSON 对象，不能混合或增加字段。
{"kind":"answer","outcome":"success","text":"简短回答","evidence":[]}，outcome 也可以为 partial 或 failed。evidence 只引用已返回的编号，不编造来源。
{"kind":"ask_user","question":"澄清问题","missing":"缺失项"}
{"kind":"ignore"}
{"kind":"call","name":"observe","arguments":{}} 请求当前镜头新图。
{"kind":"call","name":"get_device_status","arguments":{}} 读取手机状态。
{"kind":"call","name":"search_memory","arguments":{"query":"关键词"}} 搜索最近对话。
只能使用 available 中的工具。附图顺序对应 frames，最后一步直接回答或澄清。
`

func (c *chat) decide(ctx context.Context, p *prompt, in input, frames [][]byte) ([]byte, error) {
	meta, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	parts := []any{map[string]string{"type": "text", "text": string(meta)}}
	for _, img := range frames {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img)}})
	}
	payload := map[string]any{"model": c.name, "messages": []any{
		map[string]string{"role": "system", "content": p.text + contract},
		map[string]any{"role": "user", "content": parts}},
		"response_format": map[string]string{"type": "json_object"}, "max_tokens": 700}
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
	if err = dec.Decode(&reply); err != nil || len(reply.Choices) != 1 {
		return nil, errors.New("invalid model response")
	}
	return []byte(strings.TrimSpace(reply.Choices[0].Message.Content)), nil
}
