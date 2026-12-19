package mysql

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

const validationCacheLimit = 128

type validationCacheEntry struct {
	err error
}

type Service struct {
	db   *stdsql.DB
	info driver.DatabaseInfo

	validationMu    sync.Mutex
	validationCache map[string]validationCacheEntry
	validationOrder []string
	validationEpoch uint64
}

func Open(ctx context.Context, dsn string) (*Service, error) {
	db, err := stdsql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening mysql database: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
	discoveryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(discoveryCtx); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, fmt.Errorf("pinging mysql database: %w", errors.Join(err, closeErr))
		}
		return nil, fmt.Errorf("pinging mysql database: %w", err)
	}
	var version string
	if err := db.QueryRowContext(discoveryCtx, "SELECT VERSION()").Scan(&version); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, fmt.Errorf("reading mysql version: %w", errors.Join(err, closeErr))
		}
		return nil, fmt.Errorf("reading mysql version: %w", err)
	}
	return &Service{db: db, info: driver.DatabaseInfo{Product: "MySQL", Version: version}}, nil
}

func (s *Service) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("closing mysql database: %w", err)
	}
	return nil
}

func (s *Service) Info() driver.DatabaseInfo { return s.info }

func (s *Service) ListSchema(ctx context.Context) ([]driver.SchemaObject, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT schemata.schema_name, tables.table_type, tables.table_name, tables.table_rows
		FROM information_schema.schemata AS schemata
		LEFT JOIN information_schema.tables AS tables
			ON tables.table_schema = schemata.schema_name
			AND tables.table_type IN ('BASE TABLE', 'VIEW', 'SEQUENCE')
		WHERE schemata.schema_name NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')
		ORDER BY schemata.schema_name, tables.table_type, tables.table_name`)
	if err != nil {
		return nil, fmt.Errorf("listing schema: %w", err)
	}
	objects := []driver.SchemaObject{}
	lastDatabase := ""
	for rows.Next() {
		var database string
		var tableType, tableName stdsql.NullString
		var tableRows stdsql.NullInt64
		if err := rows.Scan(&database, &tableType, &tableName, &tableRows); err != nil {
			return nil, closeRows(rows, "scanning schema", err)
		}
		database = sanitizeDisplay(database)
		if database != lastDatabase {
			objects = append(objects, driver.SchemaObject{Database: database, Type: "database", Name: database})
			lastDatabase = database
		}
		if tableName.Valid {
			objectType := "view"
			switch tableType.String {
			case "BASE TABLE":
				objectType = "table"
			case "SEQUENCE":
				objectType = "sequence"
			}
			object := driver.SchemaObject{
				Database: database,
				Type:     objectType,
				Name:     sanitizeDisplay(tableName.String),
			}
			// table_rows is exact for MyISAM, an estimate for InnoDB;
			// NULL for views.
			if tableType.String == "BASE TABLE" && tableRows.Valid {
				count := tableRows.Int64
				object.RowCount = &count
			}
			objects = append(objects, object)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating schema", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing schema rows: %w", err)
	}

	viewDefinitions, err := s.viewDefinitions(ctx)
	if err != nil {
		return nil, err
	}
	for index := range objects {
		if objects[index].Type != "view" {
			continue
		}
		if definition, ok := viewDefinitions[objects[index].Database+"\x00"+objects[index].Name]; ok {
			objects[index].Definition = definition
		}
	}
	extras, err := s.schemaDefinitions(ctx)
	if err != nil {
		return nil, err
	}
	// Supplementary objects (triggers, routines) must sit inside their
	// database's block: the sidebar tree renders objects in list order and
	// hides anything under a collapsed root.
	result := make([]driver.SchemaObject, 0, len(objects))
	for index := 0; index < len(objects); {
		database := objects[index].Database
		for index < len(objects) && objects[index].Database == database {
			result = append(result, objects[index])
			index++
		}
		result = append(result, extras[database]...)
	}
	return result, nil
}

// viewDefinitions maps database\x00view to the CREATE VIEW source built from
// information_schema.views. Nodes without EXECUTE/SHOW VIEW privilege may
// return a NULL definition; those views keep an empty definition.
func (s *Service) viewDefinitions(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT table_schema, table_name, view_definition
		FROM information_schema.views
		WHERE table_schema NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')`)
	if err != nil {
		return nil, fmt.Errorf("listing view definitions: %w", err)
	}
	definitions := map[string]string{}
	for rows.Next() {
		var schema, name string
		var definition stdsql.NullString
		if err := rows.Scan(&schema, &name, &definition); err != nil {
			return nil, closeRows(rows, "scanning view definitions", err)
		}
		if !definition.Valid || strings.TrimSpace(definition.String) == "" {
			continue
		}
		schema, name = sanitizeDisplay(schema), sanitizeDisplay(name)
		definitions[schema+"\x00"+name] = "CREATE VIEW " + name + " AS\n" + strings.TrimSpace(definition.String)
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating view definitions", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing view definitions: %w", err)
	}
	return definitions, nil
}

// schemaDefinitions lists triggers and routines per database with their
// source, so the schema tree can show objects beyond tables and views.
func (s *Service) schemaDefinitions(ctx context.Context) (map[string][]driver.SchemaObject, error) {
	extras := map[string][]driver.SchemaObject{}
	triggerRows, err := s.db.QueryContext(ctx, `
		SELECT trigger_schema, trigger_name, action_timing, event_manipulation, event_object_table, action_statement
		FROM information_schema.triggers
		WHERE trigger_schema NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')
		ORDER BY trigger_schema, trigger_name`)
	if err != nil {
		return nil, fmt.Errorf("listing triggers: %w", err)
	}
	for triggerRows.Next() {
		var schema, name, timing, event, table, statement string
		if err := triggerRows.Scan(&schema, &name, &timing, &event, &table, &statement); err != nil {
			return nil, closeRows(triggerRows, "scanning triggers", err)
		}
		schema, name, table = sanitizeDisplay(schema), sanitizeDisplay(name), sanitizeDisplay(table)
		definition := "CREATE TRIGGER " + name + " " + timing + " " + event + " ON " + table + " FOR EACH ROW " + strings.TrimSpace(statement)
		extras[schema] = append(extras[schema], driver.SchemaObject{Database: schema, Type: "trigger", Name: name, Definition: definition})
	}
	if err := triggerRows.Err(); err != nil {
		return nil, closeRows(triggerRows, "iterating triggers", err)
	}
	if err := triggerRows.Close(); err != nil {
		return nil, fmt.Errorf("closing triggers: %w", err)
	}

	routineRows, err := s.db.QueryContext(ctx, `
		SELECT routine_schema, routine_name, routine_type, routine_definition
		FROM information_schema.routines
		WHERE routine_schema NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys')
		ORDER BY routine_schema, routine_type, routine_name`)
	if err != nil {
		return nil, fmt.Errorf("listing routines: %w", err)
	}
	for routineRows.Next() {
		var schema, name, routineType string
		var definition stdsql.NullString
		if err := routineRows.Scan(&schema, &name, &routineType, &definition); err != nil {
			return nil, closeRows(routineRows, "scanning routines", err)
		}
		schema, name = sanitizeDisplay(schema), sanitizeDisplay(name)
		kind := strings.ToLower(sanitizeDisplay(routineType))
		if kind != "function" && kind != "procedure" {
			kind = "routine"
		}
		body := ""
		if definition.Valid {
			body = strings.TrimSpace(definition.String)
		}
		source := "CREATE " + strings.ToUpper(kind) + " " + name
		if body != "" {
			source += "\n" + body
		}
		extras[schema] = append(extras[schema], driver.SchemaObject{Database: schema, Type: kind, Name: name, Definition: source})
	}
	if err := routineRows.Err(); err != nil {
		return nil, closeRows(routineRows, "iterating routines", err)
	}
	if err := routineRows.Close(); err != nil {
		return nil, fmt.Errorf("closing routines: %w", err)
	}
	return extras, nil
}

func (s *Service) Execute(ctx context.Context, statement string) (result driver.Result, err error) {
	if err := validateStatement(statement); err != nil {
		return driver.Result{}, err
	}
	started := time.Now()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return driver.Result{}, fmt.Errorf("acquiring mysql connection: %w", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			if err != nil {
				err = errors.Join(err, fmt.Errorf("closing mysql connection: %w", closeErr))
				return
			}
			result = driver.Result{}
			err = fmt.Errorf("closing mysql connection: %w", closeErr)
		}
	}()
	if !ReturnsRows(statement) {
		execution, err := conn.ExecContext(ctx, statement)
		if err != nil {
			return driver.Result{}, fmt.Errorf("executing statement: %w", err)
		}
		result.RowsAffected, err = execution.RowsAffected()
		if err != nil {
			return driver.Result{}, fmt.Errorf("reading affected rows: %w", err)
		}
		result.DurationNS = time.Since(started).Nanoseconds()
		s.clearValidationCache()
		return result, nil
	}
	rows, err := conn.QueryContext(ctx, statement)
	if err != nil {
		return driver.Result{}, fmt.Errorf("executing statement: %w", err)
	}
	result, err = collectRows(rows)
	if err != nil {
		return driver.Result{}, err
	}
	result.DurationNS = time.Since(started).Nanoseconds()
	s.clearValidationCache()
	return result, nil
}

func (s *Service) ExecuteReadOnly(ctx context.Context, statement string) (result driver.Result, err error) {
	if err := validateStatement(statement); err != nil {
		return driver.Result{}, err
	}

	started := time.Now()
	tx, err := s.db.BeginTx(ctx, &stdsql.TxOptions{ReadOnly: true})
	if err != nil {
		return driver.Result{}, fmt.Errorf("beginning read-only transaction: %w", err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, stdsql.ErrTxDone) && err == nil {
			err = fmt.Errorf("rolling back read-only transaction: %w", rollbackErr)
		}
	}()

	rows, err := tx.QueryContext(ctx, statement)
	if err != nil {
		return driver.Result{}, fmt.Errorf("executing read-only statement: %w", err)
	}
	result, err = collectRows(rows)
	if err != nil {
		return driver.Result{}, err
	}
	result.DurationNS = time.Since(started).Nanoseconds()
	return result, nil
}

// Validate prepares the statement against the open database without executing
// it, so syntax and schema errors surface without any side effects.
func (s *Service) Validate(ctx context.Context, statement string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateStatement(statement); err != nil {
		return err
	}
	cached, found, epoch := s.validationCacheGet(statement)
	if found {
		return cached
	}
	prepared, err := s.db.PrepareContext(ctx, statement)
	if err != nil {
		wrapped := fmt.Errorf("validating statement: %w", err)
		if !validationErrorCacheable(ctx, err) {
			return wrapped
		}
		s.validationCacheStore(statement, validationCacheEntry{err: wrapped}, epoch)
		return wrapped
	}
	if err := prepared.Close(); err != nil {
		return err
	}
	if ctx.Err() == nil {
		s.validationCacheStore(statement, validationCacheEntry{}, epoch)
	}
	return nil
}

func validationErrorCacheable(ctx context.Context, err error) bool {
	return ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (s *Service) validationCacheGet(statement string) (error, bool, uint64) {
	s.validationMu.Lock()
	defer s.validationMu.Unlock()
	entry, found := s.validationCache[statement]
	return entry.err, found, s.validationEpoch
}

func (s *Service) validationCacheStore(statement string, entry validationCacheEntry, epoch uint64) {
	s.validationMu.Lock()
	defer s.validationMu.Unlock()
	if epoch != s.validationEpoch {
		return
	}
	if s.validationCache == nil {
		s.validationCache = make(map[string]validationCacheEntry, validationCacheLimit)
	}
	if _, exists := s.validationCache[statement]; exists {
		s.validationCache[statement] = entry
		return
	}
	if len(s.validationOrder) >= validationCacheLimit {
		evicted := s.validationOrder[0]
		s.validationOrder = s.validationOrder[1:]
		delete(s.validationCache, evicted)
	}
	s.validationCache[statement] = entry
	s.validationOrder = append(s.validationOrder, statement)
}

func (s *Service) clearValidationCache() {
	s.validationMu.Lock()
	s.validationCache = nil
	s.validationOrder = nil
	s.validationEpoch++
	s.validationMu.Unlock()
}

func mysqlTableParts(table string) (database, name string) {
	database, name, found := strings.Cut(table, ".")
	if !found {
		return "", table
	}
	return database, name
}

func mysqlTableIdentifier(table string) string {
	database, name := mysqlTableParts(table)
	if database == "" {
		return quoteIdentifier(name)
	}
	return quoteIdentifier(database) + "." + quoteIdentifier(name)
}

func (s *Service) TableInfo(ctx context.Context, name string) ([]driver.ColumnInfo, error) {
	database, table := mysqlTableParts(name)
	rows, err := s.db.QueryContext(ctx, `
		SELECT column_name, column_type, is_nullable, column_default, column_key, extra
		FROM information_schema.columns
		WHERE BINARY table_schema = BINARY COALESCE(NULLIF(?, ''), DATABASE()) AND BINARY table_name = BINARY ?
		ORDER BY ordinal_position`, database, table)
	if err != nil {
		return nil, fmt.Errorf("reading table info: %w", err)
	}
	columns := []driver.ColumnInfo{}
	for rows.Next() {
		var column driver.ColumnInfo
		var nullable, key string
		var defaultValue stdsql.NullString
		if err := rows.Scan(&column.Name, &column.Type, &nullable, &defaultValue, &key, &column.Attributes); err != nil {
			return nil, closeRows(rows, "scanning table info", err)
		}
		column.Name = sanitizeDisplay(column.Name)
		column.Type = sanitizeDisplay(column.Type)
		column.Attributes = sanitizeDisplay(column.Attributes)
		column.Nullable = nullable == "YES"
		switch key {
		case "PRI":
			column.PrimaryKey = 1
			column.Indexes = []driver.IndexKind{driver.IndexPrimaryKey}
		case "UNI":
			column.Indexes = []driver.IndexKind{driver.IndexUnique}
		case "MUL":
			column.Indexes = []driver.IndexKind{driver.IndexRegular}
		}
		if defaultValue.Valid {
			value := sanitizeDisplay(defaultValue.String)
			column.DefaultValue = &value
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating table info", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing table info rows: %w", err)
	}
	return columns, nil
}

func (s *Service) AlterColumn(ctx context.Context, table string, change driver.ColumnChange) error {
	if err := validateColumnChange(change); err != nil {
		return err
	}
	columns, err := s.TableInfo(ctx, table)
	if err != nil {
		return err
	}
	var current driver.ColumnInfo
	found := false
	for _, column := range columns {
		if column.Name == change.PreviousName {
			current, found = column, true
			break
		}
	}
	if !found {
		return fmt.Errorf("column %q was not found", change.PreviousName)
	}
	if change.Name == change.PreviousName && change.Type == current.Type && change.Nullable == current.Nullable && mysqlDefaultsEqual(change.DefaultValue, current.DefaultValue) && (change.Attributes == nil || *change.Attributes == current.Attributes) {
		return nil
	}
	if current.PrimaryKey > 0 {
		if change.Name != change.PreviousName && change.Type == current.Type && change.Nullable == current.Nullable && mysqlDefaultsEqual(change.DefaultValue, current.DefaultValue) && (change.Attributes == nil || *change.Attributes == current.Attributes) {
			_, err := s.db.ExecContext(ctx, "ALTER TABLE "+mysqlTableIdentifier(table)+" RENAME COLUMN "+quoteIdentifier(change.PreviousName)+" TO "+quoteIdentifier(change.Name))
			if err == nil {
				s.clearValidationCache()
			}
			return err
		}
		return errors.New("primary-key columns can only be renamed without other changes")
	}
	if change.Name != change.PreviousName && change.Type == current.Type && change.Nullable == current.Nullable && mysqlDefaultsEqual(change.DefaultValue, current.DefaultValue) && (change.Attributes == nil || *change.Attributes == current.Attributes) {
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+mysqlTableIdentifier(table)+" RENAME COLUMN "+quoteIdentifier(change.PreviousName)+" TO "+quoteIdentifier(change.Name)); err != nil {
			return fmt.Errorf("renaming column: %w", err)
		}
		s.clearValidationCache()
		return nil
	}
	attributes, err := s.columnAttributes(ctx, table, change.PreviousName)
	if err != nil {
		return err
	}
	if attributes.extra != "" {
		return fmt.Errorf("column %q has unsupported attributes: %s", change.PreviousName, attributes.extra)
	}
	statement := "ALTER TABLE " + mysqlTableIdentifier(table) + " CHANGE COLUMN " + quoteIdentifier(change.PreviousName) + " " + quoteIdentifier(change.Name) + " " + mysqlColumnDeclaration(change, attributes)
	if _, err := s.db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("altering column: %w", err)
	}
	s.clearValidationCache()
	return nil
}

func (s *Service) AddColumn(ctx context.Context, table string, col driver.ColumnDef) error {
	if err := validateColumnDef(col); err != nil {
		return err
	}
	statement := "ALTER TABLE " + mysqlTableIdentifier(table) + " ADD COLUMN " + quoteIdentifier(col.Name) + " " + strings.TrimSpace(col.Type)
	if !col.Nullable {
		statement += " NOT NULL"
	}
	if col.Nullable {
		statement += " NULL"
	}
	if col.DefaultValue != nil {
		statement += " DEFAULT " + mysqlDefault(*col.DefaultValue)
	}
	if col.Attributes != nil && *col.Attributes != "" {
		statement += " " + *col.Attributes
	}
	if _, err := s.db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("adding column: %w", err)
	}
	s.clearValidationCache()
	return nil
}

func (s *Service) DropColumn(ctx context.Context, table, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("column name is required")
	}
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+mysqlTableIdentifier(table)+" DROP COLUMN "+quoteIdentifier(name)); err != nil {
		return fmt.Errorf("dropping column: %w", err)
	}
	s.clearValidationCache()
	return nil
}

func mysqlColumnDeclaration(change driver.ColumnChange, attributes mysqlColumnAttributes) string {
	declaration := strings.TrimSpace(change.Type)
	if attributes.characterSet.Valid {
		declaration += " CHARACTER SET " + attributes.characterSet.String
	}
	if attributes.collation.Valid {
		declaration += " COLLATE " + attributes.collation.String
	}
	if change.Nullable {
		declaration += " NULL"
	} else {
		declaration += " NOT NULL"
	}
	if change.DefaultValue != nil {
		declaration += " DEFAULT " + mysqlDefault(*change.DefaultValue)
	}
	if change.Attributes != nil && *change.Attributes != "" {
		declaration += " " + *change.Attributes
	} else if attributes.comment.Valid && attributes.comment.String != "" {
		declaration += " COMMENT " + mysqlDefault(attributes.comment.String)
	}
	return declaration
}

type mysqlColumnAttributes struct {
	extra                            string
	comment, characterSet, collation stdsql.NullString
}

func (s *Service) columnAttributes(ctx context.Context, table, column string) (mysqlColumnAttributes, error) {
	database, name := mysqlTableParts(table)
	var attributes mysqlColumnAttributes
	err := s.db.QueryRowContext(ctx, `
		SELECT extra, column_comment, character_set_name, collation_name
		FROM information_schema.columns
		WHERE BINARY table_schema = BINARY COALESCE(NULLIF(?, ''), DATABASE()) AND BINARY table_name = BINARY ? AND BINARY column_name = BINARY ?`, database, name, column).Scan(&attributes.extra, &attributes.comment, &attributes.characterSet, &attributes.collation)
	if err != nil {
		return mysqlColumnAttributes{}, fmt.Errorf("reading column attributes: %w", err)
	}
	return attributes, nil
}

func mysqlDefault(value string) string {
	trimmed := strings.TrimSpace(value)
	switch strings.ToUpper(trimmed) {
	case "NULL", "CURRENT_DATE", "CURRENT_TIME", "CURRENT_TIMESTAMP":
		return trimmed
	}
	if numericDefault(trimmed) {
		return trimmed
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func numericDefault(value string) bool {
	if value == "" {
		return false
	}
	for index, character := range value {
		if character == '+' || character == '-' {
			if index == 0 {
				continue
			}
			return false
		}
		if character == '.' {
			continue
		}
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func (s *Service) BrowseTable(ctx context.Context, name string, options driver.BrowseOptions) (driver.Result, error) {
	if options.Offset < 0 || options.Limit < 1 || options.Limit > maxRows {
		return driver.Result{}, fmt.Errorf("invalid browse range: offset=%d limit=%d", options.Offset, options.Limit)
	}
	statement := "SELECT * FROM " + mysqlTableIdentifier(name)
	args := make([]any, 0, len(options.Filters)+2)
	valid := make(map[string]bool, len(options.Columns))
	for _, column := range options.Columns {
		valid[column] = true
	}
	if len(options.Filters) > 0 {
		terms := make([]string, 0, len(options.Filters))
		for _, filter := range options.Filters {
			if !valid[filter.Column] {
				return driver.Result{}, fmt.Errorf("invalid browse filter column: %s", filter.Column)
			}
			column := quoteIdentifier(filter.Column)
			switch filter.Operator {
			case browseFilterLike, browseFilterNotLike:
				terms = append(terms, column+" "+string(filter.Operator)+" ?")
				args = append(args, filter.Value)
			case browseFilterPattern, browseFilterNotPattern:
				like := "LIKE"
				if filter.Operator == browseFilterNotPattern {
					like = "NOT LIKE"
				}
				// MySQL escapes backslashes inside string literals, so the
				// ESCAPE clause needs a doubled backslash in the SQL text.
				terms = append(terms, column+" "+like+" ? ESCAPE '\\\\'")
				args = append(args, globToLike(filter.Value))
			case browseFilterEqual, browseFilterNotEqual, browseFilterLess, browseFilterLessEqual, browseFilterGreater, browseFilterGreaterEqual:
				terms = append(terms, column+" "+string(filter.Operator)+" ?")
				args = append(args, filter.Value)
			case browseFilterIsNull, browseFilterIsNotNull:
				terms = append(terms, column+" "+string(filter.Operator))
			default:
				return driver.Result{}, fmt.Errorf("invalid browse filter operator: %q", filter.Operator)
			}
		}
		statement += " WHERE " + strings.Join(terms, " AND ")
	}
	if len(options.Sorts) > 0 {
		orders := make([]string, 0, len(options.Sorts))
		for _, sort := range options.Sorts {
			if !valid[sort.Column] {
				continue
			}
			order := quoteIdentifier(sort.Column)
			if sort.Descending {
				order += " DESC"
			}
			orders = append(orders, order)
		}
		if len(orders) > 0 {
			statement += " ORDER BY " + strings.Join(orders, ", ")
		}
	}
	args = append(args, options.Limit+1, options.Offset)
	rows, err := s.db.QueryContext(ctx, statement+" LIMIT ? OFFSET ?", args...)
	if err != nil {
		return driver.Result{}, fmt.Errorf("browsing table: %w", err)
	}
	result, err := collectRows(rows, true)
	if err != nil {
		return driver.Result{}, err
	}
	result.HasMore = len(result.Rows) > options.Limit
	if result.HasMore {
		result.Rows = result.Rows[:options.Limit]
		result.UntruncatedRows = result.UntruncatedRows[:options.Limit]
		result.TypedRows = result.TypedRows[:options.Limit]
	}
	return result, nil
}

func ReturnsRows(statement string) bool {
	for {
		statement = strings.TrimSpace(strings.TrimLeft(statement, "("))
		switch {
		case strings.HasPrefix(statement, "--"):
			if index := strings.IndexByte(statement, '\n'); index >= 0 {
				statement = statement[index+1:]
				continue
			}
			return false
		case strings.HasPrefix(statement, "/*"):
			index := strings.Index(statement[2:], "*/")
			if index < 0 {
				return false
			}
			statement = statement[index+4:]
			continue
		}
		break
	}
	if index := strings.IndexAny(statement, " \t\n\r("); index >= 0 {
		statement = statement[:index]
	}
	switch strings.ToUpper(statement) {
	case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "WITH":
		return true
	default:
		return false
	}
}

func quoteIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func mysqlDefaultsEqual(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}
