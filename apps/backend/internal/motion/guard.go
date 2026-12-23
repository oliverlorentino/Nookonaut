// Package motion fences an operation across cancellations and process restarts.
// Only the most recent safety state must survive a crash.
package motion

import (
	"context"
	"errors"
	"math"
	"sync"

	"github.com/google/uuid"
)

type State string

const (
	Unknown State = "unknown"
	Ready   State = "ready"
	Pending State = "pending"
	Blocked State = "blocked"
)

var ErrUnsafe = errors.New("motion disabled or stale acknowledgement")

type Record struct {
	Robot, Boot, Operation string
	Generation             int64
	State                  State
}
type Ledger interface {
	Claim(context.Context, string, string) (Record, error)
	Swap(ctx context.Context, before, after Record) error
}
type Ack struct {
	Ticket             Record
	Actual             float64
	Stopped, Protected bool
}
type Guard struct {
	mu      sync.Mutex
	ledger  Ledger
	current Record
	used    map[string]bool
}

func Open(ctx context.Context, l Ledger, robot, boot string) (*Guard, error) {
	if robot == "" || boot == "" {
		return nil, ErrUnsafe
	}
	rec, err := l.Claim(ctx, robot, boot)
	if err != nil {
		return nil, err
	}
	return &Guard{ledger: l, current: rec, used: map[string]bool{}}, nil
}
func (g *Guard) Snapshot() Record { g.mu.Lock(); defer g.mu.Unlock(); return g.current }
func (g *Guard) transition(ctx context.Context, state State, id string) error {
	next := g.current
	next.Generation++
	next.State = state
	next.Operation = id
	if err := g.ledger.Swap(ctx, g.current, next); err != nil {
		// Ambiguous commit. Do not issue or repeat anything on this guard.
		g.current.State = Unknown
		return err
	}
	g.current = next
	return nil
}

// Arm requires a fresh independent status check, never an LLM decision.
func (g *Guard) Arm(ctx context.Context, boot string, stationary, safe bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !safe || !stationary || boot != g.current.Boot || g.current.State == Pending {
		return ErrUnsafe
	}
	return g.transition(ctx, Ready, "")
}
func (g *Guard) Start(ctx context.Context, call string) (Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ctx.Err() != nil || call == "" || g.current.State != Ready || g.used[call] {
		return Record{}, ErrUnsafe
	}
	if err := g.transition(ctx, Pending, uuid.NewString()); err != nil {
		return Record{}, err
	}
	g.used[call] = true
	return g.current, nil
}
func (g *Guard) Finish(ctx context.Context, a Ack) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.Ticket != g.current || g.current.State != Pending {
		return ErrUnsafe
	}
	next := Ready
	if a.Protected {
		next = Blocked
	}
	if !a.Stopped || a.Actual < 0 || math.IsNaN(a.Actual) || math.IsInf(a.Actual, 0) {
		next = Unknown
	}
	if err := g.transition(ctx, next, g.current.Operation); err != nil {
		return err
	}
	if next == Unknown {
		return ErrUnsafe
	}
	return nil
}

// RAM is for isolated simulation only.
type RAM struct {
	mu     sync.Mutex
	record Record
}

func (l *RAM) Claim(ctx context.Context, robot, boot string) (Record, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.record = Record{Robot: robot, Boot: boot, State: Unknown, Generation: l.record.Generation + 1}
	return l.record, ctx.Err()
}
func (l *RAM) Swap(ctx context.Context, old, next Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx.Err() != nil || old != l.record {
		return ErrUnsafe
	}
	l.record = next
	return nil
}
