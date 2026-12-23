package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func env(name, defaultValue string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return defaultValue
}

func main() {
	addr := env("NOOK_ADDR", "127.0.0.1:8080")
	dir := env("NOOK_DATA_DIR", "./data")
	if len(os.Args) == 2 && os.Args[1] == "health" {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			os.Exit(1)
		}
		client := http.Client{Timeout: 2 * time.Second}
		res, err := client.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || res.StatusCode != 200 {
			os.Exit(1)
		}
		res.Body.Close()
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "pair":
			code, err := issue(dir)
			if err != nil {
				log.Fatal(err)
			}
			fmt.Println(code)
		case "revoke":
			for _, name := range []string{"pair", "device"} {
				if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
					log.Fatal(err)
				}
			}
		default:
			log.Fatal("usage: nookd [pair|revoke|health]")
		}
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	p := &prompts{file: os.Getenv("NOOK_PROMPT_FILE")}
	if err := p.load(); err != nil {
		log.Fatal(err)
	}
	go p.watch(ctx, 2*time.Second)
	g := &gateway{dir: dir, prompts: p}
	mode := env("NOOK_MODEL_MODE", "off")
	if mode != "off" {
		m, err := newChat(os.Getenv("NOOK_MODEL_URL"), os.Getenv("NOOK_MODEL_KEY"), os.Getenv("NOOK_MODEL_NAME"), mode)
		if err != nil {
			log.Fatal(err)
		}
		g.engine = m
		g.cloud = m.cloud
	}
	server := &http.Server{Addr: addr, Handler: g, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() {
		<-ctx.Done()
		g.close()
		shutdown, finish := context.WithTimeout(context.Background(), 4*time.Second)
		defer finish()
		server.Shutdown(shutdown)
	}()
	log.Printf("nookd listening on %s, model=%s, no chassis", addr, mode)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
