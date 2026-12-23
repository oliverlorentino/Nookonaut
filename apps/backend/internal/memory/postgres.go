package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

var ErrStale = errors.New("memory revision changed")

// One home per installation, one scope per paired credential. Neither part
// comes from model arguments. An administrator can erase across pairings.
type Store struct {
	db   *sql.DB
	home string
}
type Library struct {
	store *Store
	scope string
}

func Open(ctx context.Context, dsn, home string) (*Store, error) {
	if home == "" || dsn == "" {
		return nil, errors.New("missing memory configuration")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(6)
	_, err = db.ExecContext(ctx, `
 SELECT pg_advisory_xact_lock(62724413);
 CREATE TABLE IF NOT EXISTS nook_scopes (
 home_id text NOT NULL, scope_id text NOT NULL, version bigint NOT NULL DEFAULT 0,
 PRIMARY KEY(home_id,scope_id));
 CREATE TABLE IF NOT EXISTS nook_facts (
 home_id text NOT NULL, scope_id text NOT NULL, id text NOT NULL,
 body jsonb NOT NULL, retain_until timestamptz NOT NULL,
 PRIMARY KEY(home_id,scope_id,id),
 FOREIGN KEY (home_id,scope_id) REFERENCES nook_scopes);
 CREATE INDEX IF NOT EXISTS nook_expiry ON nook_facts(retain_until);
 CREATE TABLE IF NOT EXISTS nook_erased (
 home_id text NOT NULL, scope_id text NOT NULL, id text NOT NULL,
 PRIMARY KEY(home_id,scope_id,id));`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db, home}, nil
}
func (s *Store) Close() { s.db.Close() }
func (s *Store) For(scope string) *Library {
	if s == nil || scope == "" {
		return nil
	}
	return &Library{s, scope}
}

func (l *Library) Load(ctx context.Context) (Book, error) {
	var b Book
	s := l.store
	_, err := s.db.ExecContext(ctx, `INSERT INTO nook_scopes(home_id,scope_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.home, l.scope)
	if err != nil {
		return b, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.version,f.body
 FROM nook_scopes s LEFT JOIN nook_facts f ON f.home_id=s.home_id AND f.scope_id=s.scope_id
 AND f.retain_until>now() AND NOT EXISTS(SELECT 1 FROM nook_erased e WHERE (e.home_id,e.scope_id,e.id)=(f.home_id,f.scope_id,f.id))
 WHERE s.home_id=$1 AND s.scope_id=$2 ORDER BY f.id`, s.home, l.scope)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&b.Version, &raw); err != nil {
			return Book{}, err
		}
		if raw != nil {
			var f Fact
			if err = json.Unmarshal(raw, &f); err != nil {
				return Book{}, err
			}
			b.Facts = append(b.Facts, f)
		}
	}
	return b, rows.Err()
}

func (l *Library) Current(ctx context.Context, v int64) bool {
	var n int64
	err := l.store.db.QueryRowContext(ctx, "SELECT version FROM nook_scopes WHERE home_id=$1 AND scope_id=$2", l.store.home, l.scope).Scan(&n)
	return err == nil && n == v
}

// CAS fences old inference results. Deletion and its content-free tombstone
// are committed together. The database never receives audio, images or chat.
func (l *Library) Commit(ctx context.Context, base, next Book) error {
	if !next.Changed {
		return nil
	}
	s := l.store
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE nook_scopes SET version=version+1 WHERE home_id=$1 AND scope_id=$2 AND version=$3`, s.home, l.scope, base.Version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStale
	}
	old := map[string]Fact{}
	for _, f := range base.Facts {
		old[f.ID] = f
	}
	for _, f := range next.Facts {
		prev, exists := old[f.ID]
		delete(old, f.ID)
		if exists && prev == f {
			continue
		}
		data, err := json.Marshal(f)
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO nook_facts(home_id,scope_id,id,body,retain_until)
 SELECT $1,$2,$3,$4::jsonb,$5 WHERE NOT EXISTS
 (SELECT 1 FROM nook_erased WHERE home_id=$1 AND scope_id=$2 AND id=$3)
 ON CONFLICT(home_id,scope_id,id) DO UPDATE SET body=excluded.body`, s.home, l.scope, f.ID, string(data), f.Retain)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrStale
		}
	}
	for id := range old {
		if _, err = tx.ExecContext(ctx, `WITH gone AS (DELETE FROM nook_facts WHERE home_id=$1 AND scope_id=$2 AND id=$3 RETURNING home_id,scope_id,id)
 INSERT INTO nook_erased SELECT * FROM gone ON CONFLICT DO NOTHING`, s.home, l.scope, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Erase is only called from the operator CLI, including when phone recall is off.
func (s *Store) Erase(ctx context.Context, kind, id string) (int64, error) {
	if (kind != "fact" && kind != "task" && kind != "entity" && kind != "all") || kind != "all" && id == "" {
		return 0, fmt.Errorf("choose fact, task, entity or all")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE nook_scopes SET version=version+1 WHERE home_id=$1`, s.home); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `WITH gone AS (
 DELETE FROM nook_facts WHERE home_id=$1 AND
 ($2='all' OR ($2='fact' AND id=$3) OR ($2='entity' AND body->>'entity'=$3)
 OR ($2='task' AND body->'source'->>'task'=$3)) RETURNING home_id,scope_id,id)
 INSERT INTO nook_erased SELECT * FROM gone ON CONFLICT DO NOTHING`, s.home, kind, id)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}
func (s *Store) Sweep(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM nook_facts WHERE home_id=$1 AND
 (retain_until<=now() OR EXISTS(SELECT 1 FROM nook_erased e WHERE (e.home_id,e.scope_id,e.id)=(nook_facts.home_id,nook_facts.scope_id,nook_facts.id)))`, s.home)
	return err
}
func (s *Store) Maintain(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = s.Sweep(c)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
