package sqlite

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	plugindriver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

// WriteCapabilities reports the SQL row-write capability; the sqlite
// driver has no document store.
func (s *Service) WriteCapabilities() plugindriver.WriteCapabilities {
	return plugindriver.WriteCapabilities{RowWriter: true}
}

// InsertRow inserts one row, binding values as parameters instead of
// quoting them by hand. ValueDefault columns are omitted so engine
// defaults and auto-increment apply; a row of pure defaults uses
// DEFAULT VALUES.
func (s *Service) InsertRow(ctx context.Context, table string, values []plugindriver.RowValue) (plugindriver.Result, error) {
	columns := make([]string, 0, len(values))
	args := make([]any, 0, len(values))
	for _, row := range values {
		if row.Value.Kind == plugindriver.ValueDefault {
			continue
		}
		arg, err := rowWriteArg(row.Value)
		if err != nil {
			return plugindriver.Result{}, err
		}
		columns = append(columns, quoteIdentifier(row.Name))
		args = append(args, arg)
	}
	var statement string
	if len(columns) == 0 {
		statement = "INSERT INTO " + quoteIdentifier(table) + " DEFAULT VALUES"
	} else {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ")
		statement = "INSERT INTO " + quoteIdentifier(table) + " (" + strings.Join(columns, ", ") + ") VALUES (" + placeholders + ")"
	}
	execution, err := s.db.ExecContext(ctx, statement, args...)
	if err != nil {
		return plugindriver.Result{}, fmt.Errorf("inserting row: %w", err)
	}
	affected, err := execution.RowsAffected()
	if err != nil {
		return plugindriver.Result{}, fmt.Errorf("reading affected rows: %w", err)
	}
	return plugindriver.Result{RowsAffected: affected}, nil
}

// UpdateRow sets the given columns on the row identified by key. A
// ValueDefault update value is rejected: DEFAULT is an insert-only state.
func (s *Service) UpdateRow(ctx context.Context, table string, key []plugindriver.RowValue, values []plugindriver.RowValue) (plugindriver.Result, error) {
	sets := make([]string, 0, len(values))
	args := make([]any, 0, len(values)+len(key))
	for _, row := range values {
		if row.Value.Kind == plugindriver.ValueDefault {
			return plugindriver.Result{}, fmt.Errorf("cannot update %s to DEFAULT", row.Name)
		}
		arg, err := rowWriteArg(row.Value)
		if err != nil {
			return plugindriver.Result{}, err
		}
		sets = append(sets, quoteIdentifier(row.Name)+" = ?")
		args = append(args, arg)
	}
	if len(sets) == 0 {
		return plugindriver.Result{}, nil
	}
	where, whereArgs, err := rowKeyCondition(key)
	if err != nil {
		return plugindriver.Result{}, err
	}
	tableName := quoteIdentifier(table)
	statement := "UPDATE " + tableName + " SET " + strings.Join(sets, ", ") + " WHERE " + where +
		" AND (SELECT count(*) FROM " + tableName + " WHERE " + where + ") = 1"
	args = append(args, whereArgs...)
	args = append(args, whereArgs...)
	execution, err := s.db.ExecContext(ctx, statement, args...)
	if err != nil {
		return plugindriver.Result{}, fmt.Errorf("updating row: %w", err)
	}
	affected, err := execution.RowsAffected()
	if err != nil {
		return plugindriver.Result{}, fmt.Errorf("reading affected rows: %w", err)
	}
	return plugindriver.Result{RowsAffected: affected}, nil
}

// DeleteRow removes the row identified by a storage-class-preserving key.
func (s *Service) DeleteRow(ctx context.Context, table string, key []plugindriver.RowValue) (plugindriver.Result, error) {
	where, args, err := rowKeyCondition(key)
	if err != nil {
		return plugindriver.Result{}, err
	}
	tableName := quoteIdentifier(table)
	statement := "DELETE FROM " + tableName + " WHERE " + where +
		" AND (SELECT count(*) FROM " + tableName + " WHERE " + where + ") = 1"
	args = append(args, args...)
	execution, err := s.db.ExecContext(ctx, statement, args...)
	if err != nil {
		return plugindriver.Result{}, fmt.Errorf("deleting row: %w", err)
	}
	affected, err := execution.RowsAffected()
	if err != nil {
		return plugindriver.Result{}, fmt.Errorf("reading affected rows: %w", err)
	}
	return plugindriver.Result{RowsAffected: affected}, nil
}

// rowWriteArg maps one UI-produced tagged value to a bound driver argument.
// Typed kinds (bool, integer, ...) are rejected until a typed editor emits
// them; the tri-state form only produces DEFAULT, NULL, and String.
func rowWriteArg(value plugindriver.Value) (any, error) {
	switch value.Kind {
	case plugindriver.ValueNull:
		return nil, nil
	case plugindriver.ValueString:
		return value.String, nil
	default:
		return nil, fmt.Errorf("unsupported row value kind %s", value.Kind)
	}
}

// rowKeyCondition compares both SQLite storage class and exact value.
// Stringified legacy keys cannot prove their storage class.
func rowKeyCondition(key []plugindriver.RowValue) (string, []any, error) {
	if len(key) == 0 {
		return "", nil, fmt.Errorf("row key is empty")
	}
	terms := make([]string, 0, len(key))
	args := make([]any, 0, len(key))
	for _, row := range key {
		column := quoteIdentifier(row.Name)
		switch row.Value.Kind {
		case plugindriver.ValueNull:
			return "", nil, fmt.Errorf("cannot write row: SQLite key %q is NULL and cannot prove row identity", row.Name)
		case plugindriver.ValueInteger:
			terms = append(terms, "typeof("+column+") = 'integer' AND +"+column+" = ?")
			args = append(args, row.Value.Integer)
		case plugindriver.ValueIntegerText:
			value, err := strconv.ParseInt(row.Value.String, 10, 64)
			if err != nil {
				return "", nil, fmt.Errorf("invalid integer SQLite key %q: %w", row.Name, err)
			}
			terms = append(terms, "typeof("+column+") = 'integer' AND +"+column+" = ?")
			args = append(args, value)
		case plugindriver.ValueFloat:
			terms = append(terms, "typeof("+column+") = 'real' AND +"+column+" = ?")
			args = append(args, row.Value.Float)
		case plugindriver.ValueSQLiteReal:
			value, err := strconv.ParseFloat(row.Value.String, 64)
			if err != nil || !math.IsInf(value, 0) {
				return "", nil, fmt.Errorf("invalid infinite SQLite key %q", row.Name)
			}
			terms = append(terms, "typeof("+column+") = 'real' AND +"+column+" = ?")
			args = append(args, value)
		case plugindriver.ValueSQLiteText, plugindriver.ValueBytes:
			storage := "blob"
			if row.Value.Kind == plugindriver.ValueSQLiteText {
				storage = "text"
			}
			terms = append(terms, "typeof("+column+") = '"+storage+"' AND CAST("+column+" AS BLOB) = ?")
			// JSON omits empty bytes; bind an empty BLOB rather than NULL.
			bytes := row.Value.Bytes
			if bytes == nil {
				bytes = []byte{}
			}
			args = append(args, bytes)
		default:
			return "", nil, fmt.Errorf("cannot write row: SQLite key %q lacks an unambiguous storage class", row.Name)
		}
	}
	return strings.Join(terms, " AND "), args, nil
}
