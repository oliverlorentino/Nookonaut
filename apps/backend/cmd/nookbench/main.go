// Command nookbench pairs a single R1 and permits only supervised, short stand tests.
package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

type IDs struct {
	Version    int    `json:"version"`
	Type       string `json:"type"`
	Device     string `json:"device_id"`
	Session    uint32 `json:"session_id"`
	Generation uint32 `json:"generation"`
	Operation  uint32 `json:"operation_id"`
	Lease      uint32 `json:"lease_id"`
	Seq        uint32 `json:"seq"`
}
type status struct {
	IDs
	Time     int64      `json:"device_ms"`
	State    string     `json:"state"`
	Stopped  bool       `json:"stop_confirmed"`
	Reason   string     `json:"reason"`
	Inhibit  *string    `json:"inhibit"`
	Ticks    [2]int64   `json:"ticks"`
	Ranges   [3]int     `json:"range_mm"`
	Bumper   [2]int     `json:"bumper"`
	Distance float64    `json:"actual_m"`
	Yaw      float64    `json:"yaw_rad"`
	Speed    [2]float64 `json:"velocity_mps"`
	Duty     [2]float64 `json:"duty"`
}

func (s status) valid() bool {
	return s.Version == 1 && s.Device == "NOOK-01" && s.Type == "motion.status" && s.Time > 0 && s.Session != 0 && s.Generation != 0 && s.Inhibit != nil && (s.State == "moving" || s.State == "idle" || s.State == "locked" || s.State == "stopping")
}

type velocity struct {
	IDs
	Issued int64   `json:"issued_at_device_ms"`
	TTL    int     `json:"ttl_ms"`
	V      float64 `json:"linear_mps"`
	W      float64 `json:"angular_radps"`
}
type operator struct {
	ctx   context.Context
	input chan string
	token string
	stand bool
	busy  atomic.Bool
}

func (o *operator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.RequestURI() != "/r1" || r.TLS == nil || r.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+o.token)) != 1 {
		http.Error(w, "denied", http.StatusForbidden)
		return
	}
	if !o.busy.CompareAndSwap(false, true) {
		http.Error(w, "device already connected", http.StatusConflict)
		return
	}
	defer o.busy.Store(false)
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(2048)
	log.Println("R1 connected")
	o.run(c)
	log.Println("R1 disconnected")
}

func send(c *websocket.Conn, value any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, b)
}

func read(ctx context.Context, c *websocket.Conn, ch chan<- status) {
	defer close(ch)
	for {
		kind, b, err := c.Read(ctx)
		var s status
		if err != nil || kind != websocket.MessageText || json.Unmarshal(b, &s) != nil || !s.valid() {
			return
		}
		select {
		case ch <- s:
		case <-ctx.Done():
			return
		}
	}
}

func (o *operator) run(c *websocket.Conn) {
	ctx, cancel := context.WithCancel(o.ctx)
	defer cancel()
	reports := make(chan status)
	go read(ctx, c, reports)
	stop := map[string]string{"type": "motion.stop"}
	defer send(c, stop)
	// Fence buffered traffic on every connection. Wait for the next generation
	// before admitting input, including after a manual stop.
	var latest status
	var pending uint32
	var active velocity
	var until, printed time.Time
	received := time.Now()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	halt := func() bool {
		pending = latest.Generation
		active = velocity{}
		return send(c, stop) == nil
	}
	for {
		if ctx.Err() != nil || time.Since(received) > 2*time.Second {
			return
		}
		if active.Seq != 0 && (!time.Now().Before(until) || time.Since(received) > 120*time.Millisecond) {
			if !halt() {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			continue
		case s, ok := <-reports:
			if !ok || s.Time <= latest.Time || (latest.Session != 0 && latest.Session != s.Session) {
				return
			}
			first := latest.Session == 0
			changed := s.State != latest.State || s.Reason != latest.Reason || s.Stopped != latest.Stopped || s.Bumper != latest.Bumper
			received = time.Now()
			latest = s
			if first {
				if !halt() {
					return
				}
				continue
			}
			if s.Generation > pending && s.Stopped && (s.State == "idle" || s.State == "locked") {
				pending = 0
			}
			if changed || time.Since(printed) > 300*time.Millisecond {
				log.Printf("%s %s inhibit=%q quiet=%t ticks=%v mm=%v bump=%v speed=%v duty=%v travel=%.3fm yaw=%.3frad", s.State, s.Reason, *s.Inhibit, s.Stopped, s.Ticks, s.Ranges, s.Bumper, s.Speed, s.Duty, s.Distance, s.Yaw)
				printed = received
			}
			if active.Seq == 0 {
				continue
			}
			if s.Generation != active.Generation || *s.Inhibit != "" || s.State == "locked" || s.State == "stopping" || !time.Now().Before(until) {
				if !halt() {
					return
				}
				continue
			}
			if s.Seq < active.Seq {
				continue
			} // wait for the previous command to be acknowledged
			if s.Seq != active.Seq || s.State != "moving" || s.Operation != active.Operation || s.Lease != active.Lease {
				return
			}
			active.Seq++
			active.Issued = s.Time
			if send(c, active) != nil {
				return
			}
		case key := <-o.input:
			if key == "stop" {
				if !halt() {
					return
				}
				continue
			}
			if !o.stand || pending != 0 || active.Seq != 0 || latest.State != "idle" || !latest.Stopped || *latest.Inhibit != "" || time.Since(received) > 100*time.Millisecond {
				log.Println("inhibited; wait for a new idle report, check stand mode and sensors")
				continue
			}
			cmd := velocity{IDs: latest.IDs, Issued: latest.Time, TTL: 200}
			cmd.Type = "motion.set_velocity"
			cmd.Lease++
			cmd.Operation++
			cmd.Seq++
			switch key {
			case "forward":
				cmd.V = .06
			case "left":
				cmd.W = .8
			case "right":
				cmd.W = -.8
			default:
				continue
			}
			active = cmd
			until = time.Now().Add(500 * time.Millisecond)
			if send(c, active) != nil {
				return
			}
		}
	}
}

func serve(p Pair, cert tls.Certificate, stand bool) error {
	if stand && !p.Enabled {
		return errors.New("device is configured for monitoring only")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	o := &operator{ctx: ctx, input: make(chan string), stand: stand, token: p.Token}
	srv := http.Server{Addr: ":9443", Handler: o, ReadHeaderTimeout: 3 * time.Second, MaxHeaderBytes: 4096, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}}
	go func() {
		defer cancel()
		scan := bufio.NewScanner(os.Stdin)
		for scan.Scan() {
			key := strings.TrimSpace(scan.Text())
			if key == "quit" {
				return
			}
			if key == "stop" {
				select {
				case o.input <- key:
				case <-time.After(100 * time.Millisecond):
					return
				}
				continue
			}
			select {
			case o.input <- key:
			default:
				log.Println("busy or offline; discarded")
			}
		}
	}()
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("Listening for %s, stand=%t. forward / left / right (500ms) / stop / quit", p.URL, stand)
	if err := srv.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	for i := 0; i < 30 && o.busy.Load(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}
func run(args []string) error {
	switch strings.Join(args, " ") {
	case "init":
		return savePair()
	case "pack", "serve", "serve -stand":
		p, cert, blob, err := load()
		if err != nil {
			return err
		}
		if args[0] == "pack" {
			if err = os.WriteFile(profileFile, blob, 0600); err != nil {
				return err
			}
			log.Printf("wrote %s for offset 0x410000, bench_enabled=%t", profileFile, p.Enabled)
			return nil
		}
		return serve(p, cert, len(args) == 2)
	default:
		return fmt.Errorf("usage: nookbench init | pack | serve [-stand]")
	}
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
