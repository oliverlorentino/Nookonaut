package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func profile(t *testing.T) Pair {
	t.Helper()
	p, e := newPair()
	if e != nil {
		t.Fatal(e)
	}
	p.URL = "wss://192.168.1.10:9443/r1"
	p.SSID = "合成测试"
	p.Password = "test-only"
	return p
}
func TestPack(t *testing.T) {
	t.Chdir(t.TempDir())
	if run([]string{"init"}) != nil || run([]string{"init"}) == nil {
		t.Fatal("init overwrote key")
	}
	if run([]string{"pack"}) == nil {
		t.Fatal("accepted incomplete credentials")
	}
	p := profile(t)
	b, _ := json.Marshal(p)
	if err := os.WriteFile(pairFile, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pack"}); err != nil {
		t.Fatal(err)
	}
	data, e := os.ReadFile(profileFile)
	if e != nil || len(data) != 4096 || string(data[:4]) != "NR1A" || bytes.Contains(data, []byte("PRIVATE KEY")) {
		t.Fatal("bad partition")
	}
	raw := data[12 : 12+binary.LittleEndian.Uint32(data[4:])]
	var d Device
	if crc32.ChecksumIEEE(raw) != binary.LittleEndian.Uint32(data[8:]) || json.Unmarshal(raw, &d) != nil || d != p.Device || d.Enabled {
		t.Fatal("bad payload")
	}
	if run([]string{"serve", "-stand"}) == nil {
		t.Fatal("monitor unlocked")
	}
	p.Enabled = true
	if _, err := p.blob(); err == nil {
		t.Fatal("enabled without calibration")
	}
	p.Track = 120
	p.LT = 600
	p.RT = 600
	if _, err := p.blob(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Device){
		func(d *Device) { d.LM = 0 }, func(d *Device) { d.Track = 0 }, func(d *Device) { d.Stop = 1 }, func(d *Device) { d.Token = "bad" }, func(d *Device) { d.URL = "ws://192.168.1.1:9443/r1" }, func(d *Device) { d.SSID = "" }, func(d *Device) { d.RT = 0 },
	} {
		bad := p.Device
		mutate(&bad)
		if _, err := bad.blob(); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
}
func TestWSS(t *testing.T) {
	p := profile(t)
	cert, e := tls.X509KeyPair([]byte(p.Cert), []byte(p.Key))
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	o := &operator{ctx: ctx, token: p.Token, stand: true, input: make(chan string)}
	server := httptest.NewUnstartedServer(o)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(p.Cert))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "nookbench.local", MaxVersion: tls.VersionTLS12}}}
	dial := func(token string, want int) *websocket.Conn {
		t.Helper()
		c, r, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https")+"/r1", &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
		if r == nil || r.StatusCode != want || (want == 101 && err != nil) {
			t.Fatalf("dial %v %v", r, err)
		}
		return c
	}
	dial("wrong", 403)
	c := dial(p.Token, 101)
	defer c.CloseNow()
	dial(p.Token, 409)
	clear := ""
	s := status{IDs: IDs{Version: 1, Type: "motion.status", Device: "NOOK-01", Session: 100, Generation: 1}, State: "idle", Stopped: true, Inhibit: &clear}
	report := func() {
		t.Helper()
		s.Time += 50
		if err := send(c, s); err != nil {
			t.Fatal(err)
		}
	}
	get := func(typ string) velocity {
		t.Helper()
		_, b, err := c.Read(ctx)
		var v velocity
		var m map[string]any
		if err != nil || json.Unmarshal(b, &v) != nil || v.Type != typ || json.Unmarshal(b, &m) != nil || typ != "motion.stop" && len(m) != 12 {
			t.Fatalf("unexpected %s %v", b, err)
		}
		return v
	}
	key := func(k string) {
		t.Helper()
		select {
		case o.input <- k:
		case <-ctx.Done():
			t.Fatal("timeout")
		}
	}
	report()
	get("motion.stop")
	key("forward") // no confirmation of the stop yet
	s.Generation++
	report()
	// Send a stop as a synchronization barrier for asynchronous reads.
	key("stop")
	get("motion.stop")
	s.Generation++
	report()
	for range 3 {
		time.Sleep(10 * time.Millisecond)
		report()
	}
	key("left")
	v := get("motion.set_velocity")
	if v.W != .8 || v.V != 0 || v.Seq != 1 || v.TTL != 200 || v.Session != s.Session || v.Generation != s.Generation || v.Operation != 1 || v.Lease != 1 {
		t.Fatal(v)
	}
	s.IDs = v.IDs
	s.Type = "motion.status"
	s.State = "moving"
	s.Stopped = false
	report()
	if got := get("motion.set_velocity"); got.Seq != 2 || got.Issued != s.Time {
		t.Fatal(got)
	}
	get("motion.stop") // telemetry lost
	key("right")
	key("stop")
	get("motion.stop")
	s.Time -= 50
	report() // replay closes the session
	get("motion.stop")
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("session not terminated")
	}
}
