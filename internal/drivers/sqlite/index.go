package sqlite

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"slices"
	"strings"

	plugindriver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func (s *Service) ListIndexes(ctx context.Context, table string) ([]plugindriver.IndexInfo, error) {
	// One query instead of 1+N: join pragma_index_list with
	// pragma_index_info via the table-valued pragma functions.
	rows, err := s.db.QueryContext(ctx,
		"SELECT il.name, il.\"unique\", il.origin, ii.name FROM pragma_index_list("+sqlLiteral(table)+") il JOIN pragma_index_info(il.name) ii ORDER BY il.seq, ii.seqno")
	if err != nil {
		return nil, fmt.Errorf("reading indexes: %w", err)
	}
	type listedIndex struct {
		name       string
		unique     bool
		primaryKey bool
	}
	indexes := make([]plugindriver.IndexInfo, 0, 8)
	var primary plugindriver.IndexInfo
	var current *listedIndex
	columns := []string{}
	flush := func() {
		if current == nil {
			return
		}
		info := plugindriver.IndexInfo{
			Name:       sanitizeDisplay(current.name),
			Unique:     current.unique,
			PrimaryKey: current.primaryKey,
			Columns:    columns,
		}
		if info.PrimaryKey {
			info.Name = "PRIMARY"
			primary = info
		} else {
			indexes = append(indexes, info)
		}
	}
	for rows.Next() {
		var unique int
		var indexName, origin string
		var column stdsql.NullString
		if err := rows.Scan(&indexName, &unique, &origin, &column); err != nil {
			return nil, CloseRows(rows, "scanning indexes", err)
		}
		if origin != "c" && origin != "pk" {
			continue
		}
		if current == nil || current.name != indexName {
			flush()
			current = &listedIndex{name: indexName, unique: unique != 0, primaryKey: origin == "pk"}
			columns = []string{}
		}
		if column.Valid {
			columns = append(columns, sanitizeDisplay(column.String))
		}
	}
	flush()
	if err := rows.Err(); err != nil {
		return nil, CloseRows(rows, "iterating indexes", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing indexes: %w", err)
	}

	if len(primary.Columns) == 0 {
		pk, err := tablePKColumns(ctx, s.db, table)
		if err != nil {
			return nil, err
		}
		if len(pk) > 0 {
			primary = plugindriver.IndexInfo{Name: "PRIMARY", PrimaryKey: true, Columns: pk}
		}
	}
	if len(primary.Columns) > 0 {
		indexes = append([]plugindriver.IndexInfo{primary}, indexes...)
	}
	return indexes, nil
}

func tablePKColumns(ctx context.Context, queryer tableInfoQuerier, table string) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, "PRAGMA table_xinfo("+quoteIdentifier(table)+")")
	if err != nil {
		return nil, fmt.Errorf("reading table info: %w", err)
	}
	type pkCol struct {
		name     string
		position int
	}
	var pks []pkCol
	for rows.Next() {
		var cid, notNull, primaryKey, hidden int
		var name, colType string
		var defaultValue stdsql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultValue, &primaryKey, &hidden); err != nil {
			return nil, CloseRows(rows, "scanning table info", err)
		}
		if primaryKey > 0 {
			pks = append(pks, pkCol{name: sanitizeDisplay(name), position: primaryKey})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, CloseRows(rows, "iterating table info", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing table info rows: %w", err)
	}
	slices.SortFunc(pks, func(a, b pkCol) int { return a.position - b.position })
	columns := make([]string, len(pks))
	for index, primaryKey := range pks {
		columns[index] = primaryKey.name
	}
	return columns, nil
}

func sqliteIndexColumns(ctx context.Context, queryer interface {
	QueryContext(context.Context, string, ...any) (*stdsql.Rows, error)
}, name string) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, "PRAGMA index_info("+quoteIdentifier(name)+")")
	if err != nil {
		return nil, fmt.Errorf("reading index %q columns: %w", name, err)
	}
	columns := []string{}
	for rows.Next() {
		var sequence, columnID int
		var column stdsql.NullString
		if err := rows.Scan(&sequence, &columnID, &column); err != nil {
			return nil, CloseRows(rows, "scanning index columns", err)
		}
		if !column.Valid {
			return nil, CloseRows(rows, "scanning index columns", fmt.Errorf("index %q uses an expression", name))
		}
		columns = append(columns, sanitizeDisplay(column.String))
	}
	if err := rows.Err(); err != nil {
		return nil, CloseRows(rows, "iterating index columns", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing index columns: %w", err)
	}
	return columns, nil
}

// ListIndexesAll returns every index in the database, keyed by the
// indexed table's name. Every table gets an entry (empty when it has no
// indexes); rowid tables without a declared primary key get no PRIMARY
// entry, matching ListIndexes per table.
func (s *Service) ListIndexesAll(ctx context.Context) (map[string][]plugindriver.IndexInfo, error) {
	tableRows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("reading tables: %w", err)
	}
	indexes := map[string][]plugindriver.IndexInfo{}
	for tableRows.Next() {
		var table string
		if err := tableRows.Scan(&table); err != nil {
			return nil, CloseRows(tableRows, "scanning tables", err)
		}
		indexes[table] = []plugindriver.IndexInfo{}
	}
	if err := tableRows.Err(); err != nil {
		return nil, CloseRows(tableRows, "iterating tables", err)
	}
	if err := tableRows.Close(); err != nil {
		return nil, fmt.Errorf("closing table rows: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.name, il.name, il."unique", il.origin, ii.name
		FROM sqlite_schema AS m
		JOIN pragma_index_list(m.name) AS il
		JOIN pragma_index_info(il.name) AS ii
		WHERE m.type = 'table'
		ORDER BY m.name, il.seq, ii.seqno`)
	if err != nil {
		return nil, fmt.Errorf("reading indexes: %w", err)
	}
	var lastTable, lastName string
	var info *plugindriver.IndexInfo
	finish := func() {
		if info != nil {
			indexes[lastTable] = append(indexes[lastTable], *info)
		}
	}
	for rows.Next() {
		var unique int
		var table, name, origin string
		var column stdsql.NullString
		if err := rows.Scan(&table, &name, &unique, &origin, &column); err != nil {
			return nil, CloseRows(rows, "scanning indexes", err)
		}
		if origin != "c" && origin != "pk" {
			continue
		}
		if info == nil || table != lastTable || name != lastName {
			finish()
			lastTable, lastName = table, name
			info = &plugindriver.IndexInfo{Name: sanitizeDisplay(name), Unique: unique != 0, PrimaryKey: origin == "pk"}
			if info.PrimaryKey {
				info.Name = "PRIMARY"
			}
		}
		if column.Valid {
			info.Columns = append(info.Columns, sanitizeDisplay(column.String))
		}
	}
	finish()
	if err := rows.Err(); err != nil {
		return nil, CloseRows(rows, "iterating indexes", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing indexes: %w", err)
	}
	rows, err = s.db.QueryContext(ctx, `
		SELECT m.name, x.name, x.pk
		FROM sqlite_schema AS m
		JOIN pragma_table_xinfo(m.name) AS x ON x.pk > 0
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		ORDER BY m.name, x.pk`)
	if err != nil {
		return nil, fmt.Errorf("reading table info: %w", err)
	}
	primaryColumns := map[string][]string{}
	for rows.Next() {
		var table, column string
		var primaryKey int
		if err := rows.Scan(&table, &column, &primaryKey); err != nil {
			return nil, CloseRows(rows, "scanning table info", err)
		}
		primaryColumns[table] = append(primaryColumns[table], sanitizeDisplay(column))
	}
	if err := rows.Err(); err != nil {
		return nil, CloseRows(rows, "iterating table info", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing table info rows: %w", err)
	}
	for table, tableIndexes := range indexes {
		for _, index := range tableIndexes {
			if index.PrimaryKey {
				delete(primaryColumns, table)
				break
			}
		}
	}
	for table, columns := range primaryColumns {
		if len(columns) > 0 {
			indexes[table] = append([]plugindriver.IndexInfo{{Name: "PRIMARY", PrimaryKey: true, Columns: columns}}, indexes[table]...)
		}
	}
	return indexes, nil
}

func (s *Service) CreateIndex(ctx context.Context, table string, change plugindriver.IndexChange) error {
	if err := ValidateIndexChange(change); err != nil {
		return err
	}
	if change.PrimaryKey {
		return s.changePrimaryKey(ctx, table, change.Columns, false)
	}
	if _, err := s.db.ExecContext(ctx, sqliteCreateIndexStatement(table, change)); err != nil {
		return fmt.Errorf("creating index: %w", err)
	}
	return nil
}

func (s *Service) ReplaceIndex(ctx context.Context, table, previous string, change plugindriver.IndexChange) error {
	if strings.TrimSpace(previous) == "" {
		return fmt.Errorf("previous index name is required")
	}
	if err := ValidateIndexChange(change); err != nil {
		return err
	}
	if previous == "PRIMARY" {
		if !change.PrimaryKey {
			return fmt.Errorf("replace a primary key with another primary key, or delete it first")
		}
		return s.changePrimaryKey(ctx, table, change.Columns, true)
	}
	if change.PrimaryKey {
		return fmt.Errorf("create a primary key separately before replacing this index")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting index replacement: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DROP INDEX "+quoteIdentifier(previous)); err != nil {
		return fmt.Errorf("dropping index: %w", err)
	}
	if _, err := tx.ExecContext(ctx, sqliteCreateIndexStatement(table, change)); err != nil {
		return fmt.Errorf("creating replacement index: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing index replacement: %w", err)
	}
	return nil
}

func (s *Service) DropIndex(ctx context.Context, table, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("index name is required")
	}
	if name == "PRIMARY" {
		return s.changePrimaryKey(ctx, table, nil, true)
	}
	if _, err := s.db.ExecContext(ctx, "DROP INDEX "+quoteIdentifier(name)); err != nil {
		return fmt.Errorf("dropping index: %w", err)
	}
	return nil
}

func sqliteCreateIndexStatement(table string, change plugindriver.IndexChange) string {
	prefix := "CREATE INDEX "
	if change.Unique {
		prefix = "CREATE UNIQUE INDEX "
	}
	columns := make([]string, len(change.Columns))
	for index, column := range change.Columns {
		columns[index] = quoteIdentifier(strings.TrimSpace(column))
	}
	return prefix + quoteIdentifier(change.Name) + " ON " + quoteIdentifier(table) + " (" + strings.Join(columns, ", ") + ")"
}
