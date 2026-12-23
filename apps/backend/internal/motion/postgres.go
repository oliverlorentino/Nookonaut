package motion

import (
	"context"
	"database/sql"
)

// Postgres is a one-row-per-robot ledger, independent of conversational memory.
type Postgres struct{ DB *sql.DB }

func (l Postgres) Claim(ctx context.Context, robot, boot string) (Record, error) {
	r := Record{Robot: robot, Boot: boot, State: Unknown}
	if _, err := l.DB.ExecContext(ctx, `SELECT pg_advisory_xact_lock(62724414); CREATE TABLE IF NOT EXISTS motion_guard (
 robot_id text PRIMARY KEY, boot_id text NOT NULL, generation bigint NOT NULL,
 operation_id text NOT NULL, state text NOT NULL, updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return r, err
	}
	err := l.DB.QueryRowContext(ctx, `INSERT INTO motion_guard(robot_id,boot_id,generation,operation_id,state)
 VALUES($1,$2,1,'','unknown') ON CONFLICT(robot_id) DO UPDATE SET
 generation=motion_guard.generation+1,boot_id=$2,state='unknown',updated_at=now()
 RETURNING generation,operation_id`, robot, boot).Scan(&r.Generation, &r.Operation)
	return r, err
}
func (l Postgres) Swap(ctx context.Context, old, next Record) error {
	res, err := l.DB.ExecContext(ctx, `UPDATE motion_guard SET generation=$1,state=$2,operation_id=$3,updated_at=now()
 WHERE robot_id=$4 AND boot_id=$5 AND generation=$6 AND state=$7 AND operation_id=$8`,
		next.Generation, next.State, next.Operation, old.Robot, old.Boot, old.Generation, old.State, old.Operation)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrUnsafe
	}
	return nil
}
