package mysql

import (
	"context"
	"fmt"
	"strings"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

// Lock and identify exactly one row before writing. Only InnoDB is accepted:
// otherwise rollback and row locks cannot provide the required guarantees.
func (s *Service) mutateRow(ctx context.Context, table, where string, keyArgs []any, statement string, args []any) (driver.Result, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return driver.Result{}, fmt.Errorf("starting row mutation: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT 1 FROM "+mysqlTableIdentifier(table)+" WHERE "+where+" LIMIT 2 FOR UPDATE", keyArgs...)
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
	database, name := mysqlTableParts(table)
	var engine string
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(engine, '') FROM information_schema.tables WHERE BINARY table_schema = BINARY COALESCE(NULLIF(?, ''), DATABASE()) AND BINARY table_name = BINARY ?", database, name).Scan(&engine); err != nil {
		return driver.Result{}, fmt.Errorf("checking table engine: %w", err)
	}
	if !strings.EqualFold(engine, "InnoDB") {
		return driver.Result{}, fmt.Errorf("safe row mutation requires an InnoDB table")
	}
	execution, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return driver.Result{}, fmt.Errorf("mutating row: %w", err)
	}
	affected, err := execution.RowsAffected()
	if err != nil {
		return driver.Result{}, fmt.Errorf("reading affected rows: %w", err)
	}
	if affected > 1 {
		return driver.Result{}, fmt.Errorf("row mutation affected %d rows; rolling back", affected)
	}
	if err := tx.Commit(); err != nil {
		return driver.Result{}, fmt.Errorf("committing row mutation: %w", err)
	}
	return driver.Result{RowsAffected: affected}, nil
}
