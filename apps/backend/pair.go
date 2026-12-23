package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

func digest(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func store(path, secret string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(digest(secret))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Only the operator running the CLI sees the plaintext code.
func issue(dir string) (string, error) {
	code := rand.Text()
	return code, store(filepath.Join(dir, "pair"), code)
}

func matches(path, secret string) bool {
	b, err := os.ReadFile(path)
	return err == nil && subtle.ConstantTimeCompare(b, []byte(digest(secret))) == 1
}

// Caller serializes pairing and session replacement for this single-phone gateway.
func (g *gateway) redeem(code string) string {
	path := filepath.Join(g.dir, "pair")
	fi, err := os.Stat(path)
	if err != nil || time.Since(fi.ModTime()) > 5*time.Minute {
		return ""
	}
	if !matches(path, code) {
		g.attempts++
		if g.attempts >= 10 {
			os.Remove(path)
			g.attempts = 0
		}
		return ""
	}
	token := rand.Text()
	if os.Remove(path) != nil || store(filepath.Join(g.dir, "device"), token) != nil {
		return ""
	}
	g.attempts = 0
	if g.active != nil {
		g.active.cancel()
		g.active = nil
	}
	return token
}
