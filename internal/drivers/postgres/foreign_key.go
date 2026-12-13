package postgres

import (
	"context"
	"fmt"
	"strings"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

// Constraint names are only unique within a table, so all three listings use
// constraint OIDs and paired column numbers rather than joining by name.
const postgresForeignKeysQuery = `
	SELECT source_schema.nspname, source_table.relname, fk.conname, source_column.attname,
		target_schema.nspname, target_table.relname, target_column.attname,
		CASE fk.confdeltype WHEN 'a' THEN 'NO ACTION' WHEN 'r' THEN 'RESTRICT' WHEN 'c' THEN 'CASCADE' WHEN 'n' THEN 'SET NULL' WHEN 'd' THEN 'SET DEFAULT' END,
		CASE fk.confupdtype WHEN 'a' THEN 'NO ACTION' WHEN 'r' THEN 'RESTRICT' WHEN 'c' THEN 'CASCADE' WHEN 'n' THEN 'SET NULL' WHEN 'd' THEN 'SET DEFAULT' END
	FROM pg_catalog.pg_constraint AS fk
	JOIN pg_catalog.pg_class AS source_table ON source_table.oid = fk.conrelid
	JOIN pg_catalog.pg_namespace AS source_schema ON source_schema.oid = source_table.relnamespace
	JOIN pg_catalog.pg_class AS target_table ON target_table.oid = fk.confrelid
	JOIN pg_catalog.pg_namespace AS target_schema ON target_schema.oid = target_table.relnamespace
	CROSS JOIN LATERAL unnest(fk.conkey, fk.confkey) WITH ORDINALITY AS fk_columns(source_number, target_number, position)
	JOIN pg_catalog.pg_attribute AS source_column ON source_column.attrelid = fk.conrelid AND source_column.attnum = fk_columns.source_number
	JOIN pg_catalog.pg_attribute AS target_column ON target_column.attrelid = fk.confrelid AND target_column.attnum = fk_columns.target_number
	WHERE fk.contype = 'f'
		AND (pg_catalog.pg_has_role(source_table.relowner, 'USAGE')
			OR pg_catalog.has_table_privilege(source_table.oid, 'INSERT, UPDATE, DELETE, REFERENCES')
			OR pg_catalog.has_any_column_privilege(source_table.oid, 'INSERT, UPDATE, REFERENCES'))`

const postgresForeignKeysOrder = ` ORDER BY source_schema.nspname, source_table.relname, fk.conname, fk_columns.position`

func (s *Service) ListForeignKeys(ctx context.Context, table string) ([]driver.ForeignKeyInfo, error) {
	schema, name := postgresTableParts(table)
	rows, err := s.db.QueryContext(ctx, postgresForeignKeysQuery+
		` AND source_schema.nspname = $1 AND source_table.relname = $2`+postgresForeignKeysOrder, schema, name)
	if err != nil {
		return nil, fmt.Errorf("reading foreign keys: %w", err)
	}
	foreignKeys := []driver.ForeignKeyInfo{}
	for rows.Next() {
		var sourceSchema, sourceTable, id, column, referenceSchema, referenceTable, referenceColumn, onDelete, onUpdate string
		if err := rows.Scan(&sourceSchema, &sourceTable, &id, &column, &referenceSchema, &referenceTable, &referenceColumn, &onDelete, &onUpdate); err != nil {
			return nil, closeRows(rows, "scanning foreign keys", err)
		}
		if len(foreignKeys) == 0 || foreignKeys[len(foreignKeys)-1].ID != id {
			foreignKeys = append(foreignKeys, driver.ForeignKeyInfo{ID: sanitizeDisplay(id), ReferenceTable: sanitizeDisplay(referenceSchema + "." + referenceTable), OnDelete: onDelete, OnUpdate: onUpdate})
		}
		foreignKeys[len(foreignKeys)-1].Columns = append(foreignKeys[len(foreignKeys)-1].Columns, sanitizeDisplay(column))
		foreignKeys[len(foreignKeys)-1].ReferenceColumns = append(foreignKeys[len(foreignKeys)-1].ReferenceColumns, sanitizeDisplay(referenceColumn))
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating foreign keys", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing foreign-key rows: %w", err)
	}
	return foreignKeys, nil
}

func (s *Service) ListReferencingForeignKeys(ctx context.Context, table string) ([]driver.ReferencingForeignKeyInfo, error) {
	schema, name := postgresTableParts(table)
	rows, err := s.db.QueryContext(ctx, postgresForeignKeysQuery+
		` AND target_schema.nspname = $1 AND target_table.relname = $2`+postgresForeignKeysOrder, schema, name)
	if err != nil {
		return nil, fmt.Errorf("reading referencing foreign keys: %w", err)
	}
	references := []driver.ReferencingForeignKeyInfo{}
	for rows.Next() {
		var tableSchema, tableName, id, column, referenceSchema, referenceTable, referenceColumn, onDelete, onUpdate string
		if err := rows.Scan(&tableSchema, &tableName, &id, &column, &referenceSchema, &referenceTable, &referenceColumn, &onDelete, &onUpdate); err != nil {
			return nil, closeRows(rows, "scanning referencing foreign keys", err)
		}
		foreignTable := sanitizeDisplay(tableSchema + "." + tableName)
		if len(references) == 0 || references[len(references)-1].Table != foreignTable || references[len(references)-1].ID != id {
			references = append(references, driver.ReferencingForeignKeyInfo{Table: foreignTable, ForeignKeyInfo: driver.ForeignKeyInfo{ID: sanitizeDisplay(id), ReferenceTable: schema + "." + name, OnDelete: onDelete, OnUpdate: onUpdate}})
		}
		references[len(references)-1].Columns = append(references[len(references)-1].Columns, sanitizeDisplay(column))
		references[len(references)-1].ReferenceColumns = append(references[len(references)-1].ReferenceColumns, sanitizeDisplay(referenceColumn))
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating referencing foreign keys", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing referencing-foreign-key rows: %w", err)
	}
	return references, nil
}

// ListForeignKeysAll returns every foreign key in the connected database,
// keyed by the declaring table's qualified name (schema.table).
func (s *Service) ListForeignKeysAll(ctx context.Context) (map[string][]driver.ForeignKeyInfo, error) {
	rows, err := s.db.QueryContext(ctx, postgresForeignKeysQuery+postgresForeignKeysOrder)
	if err != nil {
		return nil, fmt.Errorf("reading foreign keys: %w", err)
	}
	foreignKeys := map[string][]driver.ForeignKeyInfo{}
	var lastTable, lastID string
	var info *driver.ForeignKeyInfo
	finish := func() {
		if info != nil {
			foreignKeys[lastTable] = append(foreignKeys[lastTable], *info)
		}
	}
	for rows.Next() {
		var tableSchema, tableName, id, column, referenceSchema, referenceTable, referenceColumn, onDelete, onUpdate string
		if err := rows.Scan(&tableSchema, &tableName, &id, &column, &referenceSchema, &referenceTable, &referenceColumn, &onDelete, &onUpdate); err != nil {
			return nil, closeRows(rows, "scanning foreign keys", err)
		}
		table := tableSchema + "." + tableName
		if info == nil || table != lastTable || id != lastID {
			finish()
			lastTable, lastID = table, id
			info = &driver.ForeignKeyInfo{ID: sanitizeDisplay(id), ReferenceTable: sanitizeDisplay(referenceSchema + "." + referenceTable), OnDelete: onDelete, OnUpdate: onUpdate}
		}
		info.Columns = append(info.Columns, sanitizeDisplay(column))
		info.ReferenceColumns = append(info.ReferenceColumns, sanitizeDisplay(referenceColumn))
	}
	finish()
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating foreign keys", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing foreign-key rows: %w", err)
	}
	return foreignKeys, nil
}

func (s *Service) CreateForeignKey(ctx context.Context, table string, change driver.ForeignKeyChange) error {
	if err := validateForeignKeyChange(change); err != nil {
		return validationError(err)
	}
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+postgresTableIdentifier(table)+" ADD "+postgresForeignKeyClause(change)); err != nil {
		return fmt.Errorf("creating foreign key: %w", err)
	}
	s.validationCache.clear()
	return nil
}

func (s *Service) ReplaceForeignKey(ctx context.Context, table, previous string, change driver.ForeignKeyChange) error {
	if err := validateForeignKeyChange(change); err != nil {
		return validationError(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting foreign-key replacement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "ALTER TABLE "+postgresTableIdentifier(table)+" DROP CONSTRAINT "+quoteIdentifier(previous)); err != nil {
		return fmt.Errorf("dropping foreign key: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE "+postgresTableIdentifier(table)+" ADD "+postgresForeignKeyClause(change)); err != nil {
		return fmt.Errorf("creating replacement foreign key: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing foreign-key replacement: %w", err)
	}
	s.validationCache.clear()
	return nil
}

func (s *Service) DropForeignKey(ctx context.Context, table, previous string) error {
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+postgresTableIdentifier(table)+" DROP CONSTRAINT "+quoteIdentifier(previous)); err != nil {
		return fmt.Errorf("dropping foreign key: %w", err)
	}
	s.validationCache.clear()
	return nil
}

func postgresForeignKeyClause(change driver.ForeignKeyChange) string {
	return "FOREIGN KEY (" + indexColumns(change.Columns) + ") REFERENCES " + postgresTableIdentifier(change.ReferenceTable) + " (" + indexColumns(change.ReferenceColumns) + ") ON DELETE " + strings.ToUpper(strings.TrimSpace(change.OnDelete)) + " ON UPDATE " + strings.ToUpper(strings.TrimSpace(change.OnUpdate))
}
