package postgres

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

const (
	validationCacheCapacity = 128
	openOperationTimeout    = 10 * time.Second
)

type validationCacheEntry struct {
	err error
}

type validationCache struct {
	mu      sync.Mutex
	entries map[string]validationCacheEntry
	order   []string
}

func (c *validationCache) lookup(statement string) (error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[statement]
	if !ok {
		return nil, false
	}
	return entry.err, true
}

func (c *validationCache) store(statement string, entry validationCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]validationCacheEntry, validationCacheCapacity)
	}
	if _, exists := c.entries[statement]; exists {
		c.entries[statement] = entry
		return
	}
	c.entries[statement] = entry
	c.order = append(c.order, statement)
	if len(c.order) <= validationCacheCapacity {
		return
	}
	delete(c.entries, c.order[0])
	c.order = c.order[1:]
}

func (c *validationCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.order = nil
	c.mu.Unlock()
}

func validationCacheable(err error) bool {
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

type Service struct {
	db              *stdsql.DB
	info            driver.DatabaseInfo
	validationCache validationCache
}

func Open(ctx context.Context, dsn string) (*Service, error) {
	db, err := stdsql.Open("pgx", dsn)
	if err != nil {
		return nil, connectionError(fmt.Errorf("opening postgresql database: %w", err))
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, openOperationTimeout)
	err = db.PingContext(pingCtx)
	cancel()
	if err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, connectionError(fmt.Errorf("pinging postgresql database: %w", errors.Join(err, closeErr)))
		}
		return nil, connectionError(fmt.Errorf("pinging postgresql database: %w", err))
	}

	versionCtx, cancel := context.WithTimeout(ctx, openOperationTimeout)
	var version string
	err = db.QueryRowContext(versionCtx, "SHOW server_version").Scan(&version)
	cancel()
	if err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, connectionError(fmt.Errorf("reading postgresql version: %w", errors.Join(err, closeErr)))
		}
		return nil, connectionError(fmt.Errorf("reading postgresql version: %w", err))
	}
	return &Service{db: db, info: driver.DatabaseInfo{Product: "PostgreSQL", Version: version}}, nil
}

func (s *Service) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("closing postgresql database: %w", err)
	}
	return nil
}

func (s *Service) Info() driver.DatabaseInfo { return s.info }

// ListSchema reports every connectable database as a root, followed by the
// connected database's schemas and tables. PostgreSQL can only address
// objects in the current database, so only its children are listed; the
// other roots exist so the sidebar mirrors MySQL (where created databases
// appear immediately) without pretending to browse into them. Roots sort
// alphabetically, not connected-first: reconnecting to another database
// must not reshuffle the sidebar under the selection.
func (s *Service) ListSchema(ctx context.Context) ([]driver.SchemaObject, error) {
	var current string
	if err := s.db.QueryRowContext(ctx, "SELECT current_database()").Scan(&current); err != nil {
		return nil, fmt.Errorf("reading current database: %w", err)
	}
	// Schemas (even empty ones) and their tables, limited to the connected
	// database; the sidebar qualifies tables as schema.table.
	children, err := s.listCurrentDatabase(ctx, current)
	if err != nil {
		return nil, err
	}
	objects := []driver.SchemaObject{}
	databaseRows, err := s.db.QueryContext(ctx, `
		SELECT datname
		FROM pg_database
		WHERE datallowconn
		ORDER BY datname`)
	if err != nil {
		return nil, fmt.Errorf("listing databases: %w", err)
	}
	for databaseRows.Next() {
		var database string
		if err := databaseRows.Scan(&database); err != nil {
			return nil, closeRows(databaseRows, "scanning database", err)
		}
		// The connected database's children follow its root, wherever it
		// sorts alphabetically.
		connected := database == current
		// Root names are also connection identifiers. Never offer a lossy
		// display alias that could reconnect to a different database.
		if sanitizeDisplay(database) != database {
			continue
		}
		objects = append(objects, driver.SchemaObject{Database: database, Type: "database", Name: database})
		if connected {
			objects = append(objects, children...)
		}
	}
	if err := databaseRows.Err(); err != nil {
		return nil, closeRows(databaseRows, "iterating databases", err)
	}
	if err := databaseRows.Close(); err != nil {
		return nil, fmt.Errorf("closing database rows: %w", err)
	}
	return objects, nil
}

func (s *Service) listCurrentDatabase(ctx context.Context, current string) ([]driver.SchemaObject, error) {
	objects := []driver.SchemaObject{}
	rows, err := s.db.QueryContext(ctx, `
		SELECT schemata.schema_name, tables.table_type, tables.table_name, class.reltuples
		FROM information_schema.schemata AS schemata
		LEFT JOIN information_schema.tables AS tables
			ON tables.table_schema = schemata.schema_name
			AND tables.table_type IN ('BASE TABLE', 'VIEW')
		LEFT JOIN pg_catalog.pg_namespace AS namespaces
			ON namespaces.nspname = tables.table_schema
		LEFT JOIN pg_catalog.pg_class AS class
			ON class.relnamespace = namespaces.oid
			AND class.relname = tables.table_name
		WHERE schemata.schema_name NOT IN ('information_schema', 'pg_catalog')
			AND schemata.schema_name NOT LIKE 'pg_toast%'
			AND schemata.schema_name NOT LIKE 'pg_temp%'
		ORDER BY schemata.schema_name, tables.table_type, tables.table_name`)
	if err != nil {
		return nil, fmt.Errorf("listing schema: %w", err)
	}
	lastSchema := ""
	for rows.Next() {
		var schema string
		var tableType, tableName stdsql.NullString
		var relTuples stdsql.NullFloat64
		if err := rows.Scan(&schema, &tableType, &tableName, &relTuples); err != nil {
			return nil, closeRows(rows, "scanning schema", err)
		}
		schema = sanitizeDisplay(schema)
		if schema != lastSchema {
			objects = append(objects, driver.SchemaObject{Database: current, Type: "schema", Name: schema})
			lastSchema = schema
		}
		if tableName.Valid {
			objectType := "view"
			if tableType.String == "BASE TABLE" {
				objectType = "table"
			}
			object := driver.SchemaObject{
				Database: current,
				Type:     objectType,
				Name:     schema + "." + sanitizeDisplay(tableName.String),
			}
			// reltuples is the planner's estimate; negative means unknown.
			// Views are excluded: their reltuples is meaningless.
			if tableType.String == "BASE TABLE" && relTuples.Valid && relTuples.Float64 > 0 {
				count := int64(relTuples.Float64)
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
	if err := s.attachViewDefinitions(ctx, objects); err != nil {
		return nil, err
	}
	extras, err := s.schemaDefinitions(ctx, current)
	if err != nil {
		return nil, err
	}
	return interleaveSchemaExtras(objects, extras), nil
}

// attachViewDefinitions fills Definition on the listed views from pg_views.
func (s *Service) attachViewDefinitions(ctx context.Context, objects []driver.SchemaObject) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT schemaname, viewname, definition
		FROM pg_catalog.pg_views
		WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
			AND schemaname NOT LIKE 'pg_toast%'
			AND schemaname NOT LIKE 'pg_temp%'`)
	if err != nil {
		return fmt.Errorf("listing view definitions: %w", err)
	}
	definitions := map[string]string{}
	for rows.Next() {
		var schema, name string
		var definition stdsql.NullString
		if err := rows.Scan(&schema, &name, &definition); err != nil {
			return closeRows(rows, "scanning view definitions", err)
		}
		if !definition.Valid || strings.TrimSpace(definition.String) == "" {
			continue
		}
		schema, name = sanitizeDisplay(schema), sanitizeDisplay(name)
		definitions[schema+"."+name] = "CREATE OR REPLACE VIEW " + name + " AS\n" + strings.TrimSpace(definition.String)
	}
	if err := rows.Err(); err != nil {
		return closeRows(rows, "iterating view definitions", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("closing view definitions: %w", err)
	}
	for index := range objects {
		if objects[index].Type != "view" {
			continue
		}
		if definition, ok := definitions[objects[index].Name]; ok {
			objects[index].Definition = definition
		}
	}
	return nil
}

// schemaDefinitions lists triggers, routines, and sequences of the connected
// database per schema. Distribution objects keep their source definition.
func (s *Service) schemaDefinitions(ctx context.Context, current string) (map[string][]driver.SchemaObject, error) {
	extras := map[string][]driver.SchemaObject{}
	triggerRows, err := s.db.QueryContext(ctx, `
		SELECT n.nspname, c.relname, t.tgname, pg_catalog.pg_get_triggerdef(t.oid)
		FROM pg_catalog.pg_trigger AS t
		JOIN pg_catalog.pg_class AS c ON c.oid = t.tgrelid
		JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
		WHERE NOT t.tgisinternal
			AND n.nspname NOT IN ('pg_catalog', 'information_schema')
			AND n.nspname NOT LIKE 'pg_toast%'
			AND n.nspname NOT LIKE 'pg_temp%'
		ORDER BY n.nspname, c.relname, t.tgname`)
	if err != nil {
		return nil, fmt.Errorf("listing triggers: %w", err)
	}
	for triggerRows.Next() {
		var schema, table, name, definition string
		if err := triggerRows.Scan(&schema, &table, &name, &definition); err != nil {
			return nil, closeRows(triggerRows, "scanning triggers", err)
		}
		schema, table, name = sanitizeDisplay(schema), sanitizeDisplay(table), sanitizeDisplay(name)
		objectName := schema + "." + table + "." + name
		extras[schema] = append(extras[schema], driver.SchemaObject{Database: current, Type: "trigger", Name: objectName, Definition: strings.TrimSpace(definition)})
	}
	if err := triggerRows.Err(); err != nil {
		return nil, closeRows(triggerRows, "iterating triggers", err)
	}
	if err := triggerRows.Close(); err != nil {
		return nil, fmt.Errorf("closing triggers: %w", err)
	}

	routineRows, err := s.db.QueryContext(ctx, `
		SELECT n.nspname, p.proname, pg_catalog.pg_get_function_identity_arguments(p.oid), p.prokind::text, pg_catalog.pg_get_functiondef(p.oid)
		FROM pg_catalog.pg_proc AS p
		JOIN pg_catalog.pg_namespace AS n ON n.oid = p.pronamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
			AND n.nspname NOT LIKE 'pg_toast%'
			AND n.nspname NOT LIKE 'pg_temp%'
			AND p.prokind IN ('f', 'p')
		ORDER BY n.nspname, p.proname, 3`)
	if err != nil {
		return nil, fmt.Errorf("listing routines: %w", err)
	}
	for routineRows.Next() {
		var schema, name, args, kind, definition string
		if err := routineRows.Scan(&schema, &name, &args, &kind, &definition); err != nil {
			return nil, closeRows(routineRows, "scanning routines", err)
		}
		schema, name, args = sanitizeDisplay(schema), sanitizeDisplay(name), sanitizeDisplay(args)
		objectType := "function"
		if kind == "p" {
			objectType = "procedure"
		}
		objectName := schema + "." + name + "(" + args + ")"
		extras[schema] = append(extras[schema], driver.SchemaObject{Database: current, Type: objectType, Name: objectName, Definition: strings.TrimSpace(definition)})
	}
	if err := routineRows.Err(); err != nil {
		return nil, closeRows(routineRows, "iterating routines", err)
	}
	if err := routineRows.Close(); err != nil {
		return nil, fmt.Errorf("closing routines: %w", err)
	}

	sequenceRows, err := s.db.QueryContext(ctx, `
		SELECT schemaname, sequencename
		FROM pg_catalog.pg_sequences
		WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
			AND schemaname NOT LIKE 'pg_toast%'
			AND schemaname NOT LIKE 'pg_temp%'
		ORDER BY schemaname, sequencename`)
	if err != nil {
		return nil, fmt.Errorf("listing sequences: %w", err)
	}
	for sequenceRows.Next() {
		var schema, name string
		if err := sequenceRows.Scan(&schema, &name); err != nil {
			return nil, closeRows(sequenceRows, "scanning sequences", err)
		}
		schema, name = sanitizeDisplay(schema), sanitizeDisplay(name)
		extras[schema] = append(extras[schema], driver.SchemaObject{Database: current, Type: "sequence", Name: schema + "." + name})
	}
	if err := sequenceRows.Err(); err != nil {
		return nil, closeRows(sequenceRows, "iterating sequences", err)
	}
	if err := sequenceRows.Close(); err != nil {
		return nil, fmt.Errorf("closing sequences: %w", err)
	}
	return extras, nil
}

// interleaveSchemaExtras appends each schema's supplementary objects after
// the schema's table/view rows so the sidebar tree renders them inside the
// right collapsed group.
func interleaveSchemaExtras(objects []driver.SchemaObject, extras map[string][]driver.SchemaObject) []driver.SchemaObject {
	if len(extras) == 0 {
		return objects
	}
	result := make([]driver.SchemaObject, 0, len(objects))
	for index := 0; index < len(objects); {
		if objects[index].Type != "schema" {
			result = append(result, objects[index])
			index++
			continue
		}
		schema := objects[index].Name
		result = append(result, objects[index])
		index++
		for index < len(objects) && objects[index].Type != "schema" {
			result = append(result, objects[index])
			index++
		}
		result = append(result, extras[schema]...)
	}
	return result
}

func (s *Service) Execute(ctx context.Context, statement string) (result driver.Result, err error) {
	if err := validateStatement(statement); err != nil {
		return driver.Result{}, validationError(err)
	}
	started := time.Now()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return driver.Result{}, connectionError(fmt.Errorf("acquiring postgresql connection: %w", err))
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			if err != nil {
				err = errors.Join(err, fmt.Errorf("closing postgresql connection: %w", closeErr))
				return
			}
			result = driver.Result{}
			err = fmt.Errorf("closing postgresql connection: %w", closeErr)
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
		s.validationCache.clear()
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
	s.validationCache.clear()
	return result, nil
}

func (s *Service) ExecuteReadOnly(ctx context.Context, statement string) (result driver.Result, err error) {
	if err := validateStatement(statement); err != nil {
		return driver.Result{}, validationError(err)
	}

	started := time.Now()
	tx, err := s.db.BeginTx(ctx, &stdsql.TxOptions{ReadOnly: true})
	if err != nil {
		return driver.Result{}, connectionError(fmt.Errorf("beginning read-only transaction: %w", err))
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
		return validationError(err)
	}
	if err := validateStatement(statement); err != nil {
		return validationError(err)
	}
	if cached, ok := s.validationCache.lookup(statement); ok {
		return cached
	}
	prepared, err := s.db.PrepareContext(ctx, statement)
	if err != nil {
		wrapped := validationError(fmt.Errorf("validating statement: %w", err))
		if validationCacheable(err) && ctx.Err() == nil {
			s.validationCache.store(statement, validationCacheEntry{err: wrapped})
		}
		return wrapped
	}
	closeErr := prepared.Close()
	if closeErr != nil {
		return closeErr
	}
	if ctx.Err() == nil {
		s.validationCache.store(statement, validationCacheEntry{})
	}
	return nil
}

func postgresTableParts(table string) (schema, name string) {
	schema, name, found := strings.Cut(table, ".")
	if !found {
		return "public", table
	}
	return schema, name
}

func postgresTableIdentifier(table string) string {
	schema, name := postgresTableParts(table)
	return quoteIdentifier(schema) + "." + quoteIdentifier(name)
}

func quoteIdentifier(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func indexColumns(columns []string) string {
	quoted := make([]string, len(columns))
	for index, column := range columns {
		quoted[index] = quoteIdentifier(strings.TrimSpace(column))
	}
	return strings.Join(quoted, ", ")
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
	keyword := statement
	if index := strings.IndexAny(keyword, " \t\n\r("); index >= 0 {
		keyword = keyword[:index]
	}
	switch strings.ToUpper(keyword) {
	case "SELECT", "SHOW", "EXPLAIN", "WITH", "VALUES", "TABLE":
		return true
	case "INSERT", "UPDATE", "DELETE", "MERGE":
		return strings.Contains(strings.ToUpper(statement), "RETURNING")
	default:
		return false
	}
}

func (s *Service) BrowseTable(ctx context.Context, name string, options driver.BrowseOptions) (driver.Result, error) {
	if options.Offset < 0 || options.Limit < 1 || options.Limit > maxRows {
		return driver.Result{}, validationError(fmt.Errorf("invalid browse range: offset=%d limit=%d", options.Offset, options.Limit))
	}
	statement := "SELECT * FROM " + postgresTableIdentifier(name)
	args := make([]any, 0, len(options.Filters)+2)
	valid := make(map[string]bool, len(options.Columns))
	for _, column := range options.Columns {
		valid[column] = true
	}
	if len(options.Filters) > 0 {
		terms := make([]string, 0, len(options.Filters))
		for _, filter := range options.Filters {
			if !valid[filter.Column] {
				return driver.Result{}, validationError(fmt.Errorf("invalid browse filter column: %s", filter.Column))
			}
			column := quoteIdentifier(filter.Column)
			switch filter.Operator {
			case browseFilterLike, browseFilterNotLike:
				terms = append(terms, column+" "+string(filter.Operator)+" $"+fmt.Sprint(len(args)+1))
				args = append(args, filter.Value)
			case browseFilterPattern, browseFilterNotPattern:
				like := "LIKE"
				if filter.Operator == browseFilterNotPattern {
					like = "NOT LIKE"
				}
				terms = append(terms, column+" "+like+" $"+fmt.Sprint(len(args)+1)+" ESCAPE '\\'")
				args = append(args, globToLike(filter.Value))
			case browseFilterEqual, browseFilterNotEqual, browseFilterLess, browseFilterLessEqual, browseFilterGreater, browseFilterGreaterEqual:
				terms = append(terms, column+" "+string(filter.Operator)+" $"+fmt.Sprint(len(args)+1))
				args = append(args, filter.Value)
			case browseFilterIsNull, browseFilterIsNotNull:
				terms = append(terms, column+" "+string(filter.Operator))
			default:
				return driver.Result{}, validationError(fmt.Errorf("invalid browse filter operator: %q", filter.Operator))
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
	rows, err := s.db.QueryContext(ctx, statement+" LIMIT $"+fmt.Sprint(len(args)-1)+" OFFSET $"+fmt.Sprint(len(args)), args...)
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

func (s *Service) TableInfo(ctx context.Context, name string) ([]driver.ColumnInfo, error) {
	schema, table := postgresTableParts(name)
	rows, err := s.db.QueryContext(ctx, `
		SELECT attributes.attname, pg_catalog.format_type(attributes.atttypid, attributes.atttypmod),
			NOT attributes.attnotnull, pg_get_expr(defaults.adbin, defaults.adrelid),
			COALESCE(primary_key.ordinality, 0), attributes.attidentity, attributes.attgenerated
		FROM pg_attribute AS attributes
		JOIN pg_class AS relation ON relation.oid = attributes.attrelid
		JOIN pg_namespace AS namespace ON namespace.oid = relation.relnamespace
		LEFT JOIN pg_attrdef AS defaults ON defaults.adrelid = relation.oid AND defaults.adnum = attributes.attnum
		LEFT JOIN LATERAL (
			SELECT keys.ordinality
			FROM pg_index AS indexes
			CROSS JOIN LATERAL unnest(indexes.indkey) WITH ORDINALITY AS keys(attribute_number, ordinality)
			WHERE indexes.indrelid = relation.oid AND indexes.indisprimary AND keys.attribute_number = attributes.attnum
		) AS primary_key ON true
		WHERE namespace.nspname = $1 AND relation.relname = $2 AND attributes.attnum > 0 AND NOT attributes.attisdropped
		ORDER BY attributes.attnum`, schema, table)
	if err != nil {
		return nil, fmt.Errorf("reading table info: %w", err)
	}
	columns := []driver.ColumnInfo{}
	for rows.Next() {
		var column driver.ColumnInfo
		var defaultValue stdsql.NullString
		var identity, generated string
		if err := rows.Scan(&column.Name, &column.Type, &column.Nullable, &defaultValue, &column.PrimaryKey, &identity, &generated); err != nil {
			return nil, closeRows(rows, "scanning table info", err)
		}
		column.Name, column.Type = sanitizeDisplay(column.Name), sanitizeDisplay(column.Type)
		switch identity {
		case "a":
			column.Attributes = "IDENTITY ALWAYS"
		case "d":
			column.Attributes = "IDENTITY BY DEFAULT"
		}
		if generated == "s" {
			column.Attributes = strings.TrimSpace(column.Attributes + " GENERATED STORED")
		}
		if column.PrimaryKey > 0 {
			column.Indexes = []driver.IndexKind{driver.IndexPrimaryKey}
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
		return validationError(err)
	}
	columns, err := s.TableInfo(ctx, table)
	if err != nil {
		return err
	}
	var currentInfo driver.ColumnInfo
	for _, column := range columns {
		if column.Name == change.PreviousName {
			currentInfo = column
			break
		}
	}
	if currentInfo.Name == "" {
		return validationError(fmt.Errorf("column %q was not found", change.PreviousName))
	}
	typeChanged := !strings.EqualFold(strings.TrimSpace(change.Type), strings.TrimSpace(currentInfo.Type))
	defaultChanged := !postgresDefaultsEqual(change.DefaultValue, currentInfo.DefaultValue)
	if change.Name == change.PreviousName && !typeChanged && change.Nullable == currentInfo.Nullable && !defaultChanged && (change.Attributes == nil || *change.Attributes == currentInfo.Attributes) {
		return nil
	}
	if err := validateColumnAttributeChange(change.Attributes, currentInfo.Attributes); err != nil {
		return validationError(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return connectionError(fmt.Errorf("starting column alteration: %w", err))
	}
	defer func() { _ = tx.Rollback() }()
	identifier := postgresTableIdentifier(table)
	previous, current := quoteIdentifier(change.PreviousName), quoteIdentifier(change.Name)
	if change.Name != change.PreviousName {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+identifier+" RENAME COLUMN "+previous+" TO "+current); err != nil {
			return fmt.Errorf("renaming column: %w", err)
		}
	}
	if typeChanged {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+identifier+" ALTER COLUMN "+current+" TYPE "+strings.TrimSpace(change.Type)+" USING "+current+"::"+strings.TrimSpace(change.Type)); err != nil {
			return fmt.Errorf("changing column type: %w", err)
		}
	}
	if change.Nullable != currentInfo.Nullable {
		nullability := "SET NOT NULL"
		if change.Nullable {
			nullability = "DROP NOT NULL"
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+identifier+" ALTER COLUMN "+current+" "+nullability); err != nil {
			return fmt.Errorf("changing column nullability: %w", err)
		}
	}
	if defaultChanged {
		defaultStatement := "DROP DEFAULT"
		if change.DefaultValue != nil {
			defaultStatement = "SET DEFAULT " + postgresDefault(*change.DefaultValue)
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+identifier+" ALTER COLUMN "+current+" "+defaultStatement); err != nil {
			return fmt.Errorf("changing column default: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing column alteration: %w", err)
	}
	s.validationCache.clear()
	return nil
}

func (s *Service) AddColumn(ctx context.Context, table string, col driver.ColumnDef) error {
	if err := validateColumnDef(col); err != nil {
		return validationError(err)
	}
	identifier := postgresTableIdentifier(table)
	statement := "ALTER TABLE " + identifier + " ADD COLUMN " + quoteIdentifier(col.Name) + " " + strings.TrimSpace(col.Type)
	if !col.Nullable {
		statement += " NOT NULL"
	}
	if col.DefaultValue != nil {
		statement += " DEFAULT " + postgresDefault(*col.DefaultValue)
	}
	if col.Attributes != nil && *col.Attributes != "" {
		statement += " " + *col.Attributes
	}
	if _, err := s.db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("adding column: %w", err)
	}
	s.validationCache.clear()
	return nil
}

func (s *Service) DropColumn(ctx context.Context, table, name string) error {
	if strings.TrimSpace(name) == "" {
		return validationError(fmt.Errorf("column name is required"))
	}
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+postgresTableIdentifier(table)+" DROP COLUMN "+quoteIdentifier(name)); err != nil {
		return fmt.Errorf("dropping column: %w", err)
	}
	s.validationCache.clear()
	return nil
}

func postgresDefault(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "''"
	}
	if strings.EqualFold(trimmed, "NULL") || strings.EqualFold(trimmed, "CURRENT_DATE") || strings.EqualFold(trimmed, "CURRENT_TIME") || strings.EqualFold(trimmed, "CURRENT_TIMESTAMP") || numericDefault(trimmed) {
		return trimmed
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func postgresDefaultsEqual(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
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
