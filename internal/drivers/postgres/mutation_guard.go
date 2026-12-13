package postgres

import (
	"context"
	"fmt"
	"strings"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

// Inheritance and partitioning make a parent key insufficient to identify a
// physical row. Lock the explicitly qualified relation before checking its
// descendants, and roll back unless the mutation affects exactly one row.
func (s *Service) mutateRow(ctx context.Context, table, where string, keyArgs []any, statement string, args []any) (driver.Result, error) {
	if strings.Count(table, ".") > 1 {
		return driver.Result{}, fmt.Errorf("ambiguous schema-qualified table name")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return driver.Result{}, fmt.Errorf("starting row mutation: %w", err)
	}
	defer tx.Rollback()
	identifier := postgresTableIdentifier(table)
	if _, err := tx.ExecContext(ctx, "LOCK TABLE "+identifier+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return driver.Result{}, fmt.Errorf("locking table: %w", err)
	}
	var hasChildren bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_inherits WHERE inhparent = $1::regclass)", identifier).Scan(&hasChildren); err != nil {
		return driver.Result{}, fmt.Errorf("checking table inheritance: %w", err)
	}
	if hasChildren {
		return driver.Result{}, fmt.Errorf("safe row mutation of inherited or partitioned tables is not supported")
	}
	rows, err := tx.QueryContext(ctx, "SELECT 1 FROM "+identifier+" WHERE "+where+" LIMIT 2 FOR UPDATE", keyArgs...)
	if err != nil {
		return driver.Result{}, fmt.Errorf("locking row: %w", err)
	}
	count := 0
	for rows.Next() {
		count++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return driver.Result{}, fmt.Errorf("reading matching rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return driver.Result{}, fmt.Errorf("closing matching rows: %w", err)
	}
	if count != 1 {
		return driver.Result{}, fmt.Errorf("row key matched %d rows; expected exactly one", count)
	}
	execution, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return driver.Result{}, fmt.Errorf("mutating row: %w", err)
	}
	affected, err := execution.RowsAffected()
	if err != nil {
		return driver.Result{}, fmt.Errorf("reading affected rows: %w", err)
	}
	if affected != 1 {
		return driver.Result{}, fmt.Errorf("row mutation affected %d rows; expected exactly one", affected)
	}
	if err := tx.Commit(); err != nil {
		return driver.Result{}, fmt.Errorf("committing row mutation: %w", err)
	}
	return driver.Result{RowsAffected: affected}, nil
}
