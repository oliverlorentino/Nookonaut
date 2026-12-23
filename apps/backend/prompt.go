package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

//go:embed prompts/agent.md
var builtin string

type prompt struct {
	text    string
	version string
}

type prompts struct {
	current atomic.Pointer[prompt]
	file    string
}

func (p *prompts) load() error {
	s := builtin
	if p.file != "" {
		f, err := os.Open(p.file)
		if err != nil {
			return err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 65537))
		if err != nil {
			return err
		}
		if len(b) > 65536 {
			return fmt.Errorf("prompt exceeds 64 KiB")
		}
		s = string(b)
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	body, ok := strings.CutPrefix(s, "# Nookonaut v1\n")
	if !ok || len(s) > 65536 || strings.TrimSpace(body) == "" || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return fmt.Errorf("invalid prompt header, encoding or size")
	}
	if old := p.current.Load(); old != nil && old.text == s {
		return nil
	}
	v := fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:12]
	p.current.Store(&prompt{text: s, version: v})
	log.Printf("activated prompt %s", v)
	return nil
}

func (p *prompts) watch(ctx context.Context, interval time.Duration) {
	if p.file == "" {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	failed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			err := p.load()
			if err != nil && !failed {
				log.Printf("keeping last good prompt: %v", err)
			}
			failed = err != nil
		}
	}
}
