package mysql

import (
	"context"
	"fmt"
	"strings"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func (s *Service) ListIndexes(ctx context.Context, table string) ([]driver.IndexInfo, error) {
	database, name := mysqlTableParts(table)
	rows, err := s.db.QueryContext(ctx, `
		SELECT index_name, non_unique, column_name
		FROM information_schema.statistics
		WHERE BINARY table_schema = BINARY COALESCE(NULLIF(?, ''), DATABASE()) AND BINARY table_name = BINARY ?
		ORDER BY index_name, seq_in_index`, database, name)
	if err != nil {
		return nil, fmt.Errorf("reading indexes: %w", err)
	}
	indexes := []driver.IndexInfo{}
	for rows.Next() {
		var name, column string
		var nonUnique int
		if err := rows.Scan(&name, &nonUnique, &column); err != nil {
			return nil, closeRows(rows, "scanning indexes", err)
		}
		if len(indexes) == 0 || indexes[len(indexes)-1].Name != name {
			indexes = append(indexes, driver.IndexInfo{Name: sanitizeDisplay(name), Unique: nonUnique == 0 && name != "PRIMARY", PrimaryKey: name == "PRIMARY"})
		}
		last := len(indexes) - 1
		indexes[last].Columns = append(indexes[last].Columns, sanitizeDisplay(column))
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating indexes", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing indexes: %w", err)
	}
	return indexes, nil
}

// ListIndexesAll returns every index in the connected server, keyed by
// the indexed table's qualified name (database.table). It scans every
// non-system schema instead of relying on the DSN's default database, so
// diagrams keep their cardinality data no matter which database the user
// browses — matching how PostgreSQL keys its bulk maps.
func (s *Service) ListIndexesAll(ctx context.Context) (map[string][]driver.IndexInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT table_schema, table_name, index_name, non_unique, column_name
		FROM information_schema.statistics
		WHERE table_schema NOT IN ('mysql', 'information_schema', 'performance_schema', 'sys')
		ORDER BY table_schema, table_name, index_name, seq_in_index`)
	if err != nil {
		return nil, fmt.Errorf("reading indexes: %w", err)
	}
	indexes := map[string][]driver.IndexInfo{}
	var lastTable, lastName string
	var info *driver.IndexInfo
	finish := func() {
		if info != nil {
			indexes[lastTable] = append(indexes[lastTable], *info)
		}
	}
	for rows.Next() {
		var schema, table, name, column string
		var nonUnique int
		if err := rows.Scan(&schema, &table, &name, &nonUnique, &column); err != nil {
			return nil, closeRows(rows, "scanning indexes", err)
		}
		qualified := schema + "." + table
		if info == nil || qualified != lastTable || name != lastName {
			finish()
			lastTable, lastName = qualified, name
			info = &driver.IndexInfo{Name: sanitizeDisplay(name), Unique: nonUnique == 0 && name != "PRIMARY", PrimaryKey: name == "PRIMARY"}
		}
		info.Columns = append(info.Columns, sanitizeDisplay(column))
	}
	finish()
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating indexes", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing indexes: %w", err)
	}
	return indexes, nil
}

func (s *Service) CreateIndex(ctx context.Context, table string, change driver.IndexChange) error {
	if err := validateIndexChange(change); err != nil {
		return err
	}
	if change.PrimaryKey {
		if _, err := s.db.ExecContext(ctx, mysqlAddPrimaryKeyStatement(table, change.Columns)); err != nil {
			return fmt.Errorf("creating primary key: %w", err)
		}
		s.clearValidationCache()
		return nil
	}
	if _, err := s.db.ExecContext(ctx, mysqlCreateIndexStatement(table, change)); err != nil {
		return fmt.Errorf("creating index: %w", err)
	}
	s.clearValidationCache()
	return nil
}

func (s *Service) ReplaceIndex(ctx context.Context, table, previous string, change driver.IndexChange) error {
	if strings.TrimSpace(previous) == "" {
		return fmt.Errorf("previous index name is required")
	}
	if err := validateIndexChange(change); err != nil {
		return err
	}
	if previous == "PRIMARY" {
		if !change.PrimaryKey {
			return fmt.Errorf("replace a primary key with another primary key, or delete it first")
		}
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+mysqlTableIdentifier(table)+" DROP PRIMARY KEY, ADD PRIMARY KEY ("+indexColumns(change.Columns)+")"); err != nil {
			return fmt.Errorf("replacing primary key: %w", err)
		}
		s.clearValidationCache()
		return nil
	}
	if change.PrimaryKey {
		return fmt.Errorf("create a primary key separately before replacing this index")
	}
	if _, err := s.db.ExecContext(ctx, "DROP INDEX "+quoteIdentifier(previous)+" ON "+mysqlTableIdentifier(table)); err != nil {
		return fmt.Errorf("dropping index: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, mysqlCreateIndexStatement(table, change)); err != nil {
		return fmt.Errorf("creating replacement index: %w", err)
	}
	s.clearValidationCache()
	return nil
}

func (s *Service) DropIndex(ctx context.Context, table, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("index name is required")
	}
	if name == "PRIMARY" {
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+mysqlTableIdentifier(table)+" DROP PRIMARY KEY"); err != nil {
			return fmt.Errorf("dropping primary key: %w", err)
		}
		s.clearValidationCache()
		return nil
	}
	if _, err := s.db.ExecContext(ctx, "DROP INDEX "+quoteIdentifier(name)+" ON "+mysqlTableIdentifier(table)); err != nil {
		return fmt.Errorf("dropping index: %w", err)
	}
	s.clearValidationCache()
	return nil
}

func mysqlCreateIndexStatement(table string, change driver.IndexChange) string {
	prefix := "CREATE INDEX "
	if change.Unique {
		prefix = "CREATE UNIQUE INDEX "
	}
	return prefix + quoteIdentifier(change.Name) + " ON " + mysqlTableIdentifier(table) + " (" + indexColumns(change.Columns) + ")"
}

func mysqlAddPrimaryKeyStatement(table string, columns []string) string {
	return "ALTER TABLE " + mysqlTableIdentifier(table) + " ADD PRIMARY KEY (" + indexColumns(columns) + ")"
}

func indexColumns(columns []string) string {
	quoted := make([]string, len(columns))
	for index, column := range columns {
		quoted[index] = quoteIdentifier(strings.TrimSpace(column))
	}
	return strings.Join(quoted, ", ")
}
