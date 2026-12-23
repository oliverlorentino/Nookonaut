package motion

import (
	"database/sql"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
)

func TestCrashRecovery(t *testing.T) {
	t.Run("ram", func(t *testing.T) { checkGuard(t, &RAM{}) })
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("NOOK_TEST_DATABASE_URL")
		if dsn == "" {
			t.Skip("requires PostgreSQL")
		}
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		checkGuard(t, Postgres{db})
	})
}
func checkGuard(t *testing.T, l Ledger) {
	ctx := t.Context()
	robot := uuid.NewString()
	open := func(boot string) *Guard {
		g, err := Open(ctx, l, robot, boot)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := open("boot1")
	if _, err := g.Start(ctx, "X"); err == nil {
		t.Fatal("unarmed start")
	}
	if g.Arm(ctx, "wrong", true, true) == nil || g.Arm(ctx, "boot1", false, true) == nil || g.Arm(ctx, "boot1", true, true) != nil {
		t.Fatal("bad arm")
	}
	var n atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := g.Start(ctx, "op1"); err == nil {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatal(n.Load())
	}
	ticket := g.Snapshot()
	if g.Arm(ctx, "boot1", true, true) == nil {
		t.Fatal("pending operation")
	}
	next := open("boot2")
	if g.Finish(ctx, Ack{ticket, .04, true, false}) == nil {
		t.Fatal("late ack crossed boot")
	}
	if _, err := next.Start(ctx, "retry"); err == nil {
		t.Fatal("replayed after restart")
	}
	if err := next.Arm(ctx, "boot2", true, true); err != nil {
		t.Fatal(err)
	}
	fresh, err := next.Start(ctx, "op2")
	if err != nil {
		t.Fatal(err)
	}
	ack := Ack{fresh, .04, true, true}
	if next.Finish(ctx, ack) != nil || next.Finish(ctx, ack) == nil || next.Snapshot().State != Blocked {
		t.Fatal("partial move or replay")
	}
	if _, err := next.Start(ctx, "remainder"); err == nil {
		t.Fatal("resumed after collision")
	}
	if next.Arm(ctx, "boot2", true, true) != nil {
		t.Fatal("rearm")
	}
	if _, err := next.Start(ctx, "op2"); err == nil {
		t.Fatal("duplicate call")
	}
	last, err := next.Start(ctx, "op3")
	if err != nil || next.Finish(ctx, Ack{Ticket: last}) == nil || next.Snapshot().State != Unknown {
		t.Fatal("unconfirmed stop")
	}
}
