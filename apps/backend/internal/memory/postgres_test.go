package memory

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestM07M08M10PostgresIsolationRecoveryAndDeletion(t *testing.T) {
	dsn := os.Getenv("NOOK_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set NOOK_TEST_DATABASE_URL for PostgreSQL")
	}
	ctx := t.Context()
	home := uuid.NewString()
	open := func(h string) *Store {
		db, err := Open(ctx, dsn, h)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open(home)
	l := db.For("phone")
	base, err := l.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cur := base.Clone()
	id := shot(&cur, time.Now().UTC(), "first", "碗")
	if err = l.Commit(ctx, base, cur); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = open(home)
	defer db.Close()
	other := open(home + "2")
	defer other.Close()
	for _, lib := range []*Library{db.For("different"), other.For("phone")} {
		b, err := lib.Load(ctx)
		if err != nil || len(b.Facts) != 0 {
			t.Fatal("isolation", err, b)
		}
	}
	l = db.For("phone")
	saved, err := l.Load(ctx)
	if err != nil || len(saved.Facts) != 1 || saved.Facts[0].ID != id || !l.Current(ctx, saved.Version) {
		t.Fatal(err, saved)
	}
	// Administrative erase races an older inference.
	pending := saved.Clone()
	shot(&pending, time.Now(), "second", "桌")
	n, err := db.Erase(ctx, "task", "first")
	if n != 1 || err != nil || l.Current(ctx, saved.Version) {
		t.Fatal(n, err)
	}
	if !errors.Is(l.Commit(ctx, saved, pending), ErrStale) {
		t.Fatal("accepted stale snapshot")
	}
	empty, err := l.Load(ctx)
	if err != nil || len(empty.Facts) > 0 {
		t.Fatal(err)
	}
	saved.Changed = true
	if !errors.Is(l.Commit(ctx, empty, saved), ErrStale) || !l.Current(ctx, empty.Version) {
		t.Fatal("revival or incomplete rollback")
	}
	// Restoring the old facts table while retaining the erasure ledger must not resurrect it.
	_, err = db.db.ExecContext(ctx, "INSERT INTO nook_facts VALUES($1,'phone',$2,'{}',now()+interval '1 day')", home, id)
	if err != nil {
		t.Fatal(err)
	}
	cleared, err := l.Load(ctx)
	if err != nil || len(cleared.Facts) != 0 {
		t.Fatal(err, cleared)
	}
	if err = db.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	next := cleared.Clone()
	shot(&next, time.Now(), "fresh", "碗")
	if err = l.Commit(ctx, cleared, next); err != nil {
		t.Fatal(err)
	}
	newest, err := l.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gone := newest.Clone()
	gone.Erase("all", "")
	if err = l.Commit(ctx, newest, gone); err != nil {
		t.Fatal(err)
	}
	if b, err := l.Load(ctx); err != nil || len(b.Facts) != 0 {
		t.Fatal(err, b)
	}
}
