// Package driver defines the public DTOs and handler contracts for perk/v1 plugins.
// Based on github.com/l3aro/perk-workbench-plugin-sdk-go/driver v0.1.1.
package driver

import "context"

const ProtocolVersion = 1

const (
	MaxFrameBytes               = 16 << 20
	MaxQueryCommands            = 512
	MaxQueryCommandNameRunes    = 64
	MaxQueryCommandUsageRunes   = 256
	MaxQueryCommandSummaryRunes = 256
	MaxCustomWorkspaceViews     = 8
	MaxWorkspaceViewIDRunes     = 64
	MaxWorkspaceViewLabelRunes  = 32
)

type TargetPattern struct {
	Prefix     string `json:"prefix"`
	KeepTarget bool   `json:"keep_target,omitempty"`
}
type FormFieldKind int

const (
	FormFieldInput FormFieldKind = iota
	FormFieldPassword
	FormFieldSelect
)

type FormValidation int

const (
	FormValidationNone FormValidation = iota
	FormValidationRequired
	FormValidationPort
)

type FormOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}
type FormField struct {
	Key         string         `json:"key"`
	Title       string         `json:"title"`
	Kind        FormFieldKind  `json:"kind"`
	Placeholder string         `json:"placeholder,omitempty"`
	Default     string         `json:"default,omitempty"`
	Options     []FormOption   `json:"options,omitempty"`
	Validate    FormValidation `json:"validate"`
	Error       string         `json:"error,omitempty"`
}
type FormSpec struct {
	Fields []FormField `json:"fields"`
	Prefix string      `json:"prefix,omitempty"`
}
type DocumentFormat string

const DocumentFormatMongoExtendedJSON DocumentFormat = "application/vnd.perk.mongodb.extjson+json;version=2;mode=relaxed"

type DocumentWriteCapability struct {
	Format DocumentFormat `json:"format"`
	Text   bool           `json:"text"`
}
type WriteCapabilities struct {
	RowWriter bool                     `json:"row_writer"`
	Document  *DocumentWriteCapability `json:"document,omitempty"`
}
type QueryCommand struct {
	Name    string `json:"name"`
	Usage   string `json:"usage"`
	Summary string `json:"summary"`
}
type QueryLanguage struct {
	Name        string         `json:"name"`
	EditorLabel string         `json:"editor_label"`
	Placeholder string         `json:"placeholder"`
	Lexer       string         `json:"lexer,omitempty"`
	Examples    []string       `json:"examples,omitempty"`
	Commands    []QueryCommand `json:"commands,omitempty"`
}
type StandardWorkspaceTab string

const (
	StandardWorkspaceTabColumns     StandardWorkspaceTab = "columns"
	StandardWorkspaceTabIndexes     StandardWorkspaceTab = "indexes"
	StandardWorkspaceTabForeignKeys StandardWorkspaceTab = "foreign_keys"
	StandardWorkspaceTabDiagram     StandardWorkspaceTab = "diagram"
)

type WorkspaceViewScope string

const (
	WorkspaceViewDatabase WorkspaceViewScope = "database"
	WorkspaceViewSchema   WorkspaceViewScope = "schema"
	WorkspaceViewTable    WorkspaceViewScope = "table"
)

type CustomWorkspaceView struct {
	ID     string               `json:"id"`
	Label  string               `json:"label"`
	Scopes []WorkspaceViewScope `json:"scopes"`
}
type WorkspaceCapability struct {
	StandardTabs []StandardWorkspaceTab `json:"standard_tabs,omitempty"`
	CustomViews  []CustomWorkspaceView  `json:"custom_views,omitempty"`
}

// ExplainCategory is the closed visual category of one plan node. An
// empty category lets the host derive one from NodeType.
type ExplainCategory string

const (
	ExplainCategoryResult      ExplainCategory = "result"
	ExplainCategorySort        ExplainCategory = "sort"
	ExplainCategoryJoin        ExplainCategory = "join"
	ExplainCategoryTableScan   ExplainCategory = "tscan"
	ExplainCategoryIndexScan   ExplainCategory = "iscan"
	ExplainCategoryLookup      ExplainCategory = "lookup"
	ExplainCategoryMaterialize ExplainCategory = "mat"
	ExplainCategoryAggregate   ExplainCategory = "agg"
	ExplainCategoryExchange    ExplainCategory = "xchg"
	ExplainCategoryModify      ExplainCategory = "mod"
	ExplainCategoryOther       ExplainCategory = "other"
)

const (
	ExplainCostCumulative = ""
	ExplainCostSelf       = "self"
	ExplainCostUnknown    = "unknown"
)

type ExplainMode struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Analyze     bool   `json:"analyze,omitempty"`
}
type ExplainCapability struct {
	Modes []ExplainMode `json:"modes,omitempty"`
}
type ExplainRequest struct {
	Statement string `json:"statement"`
	Mode      string `json:"mode,omitempty"`
}
type ExplainNode struct {
	ID         string          `json:"id,omitempty"`
	NodeType   string          `json:"node_type"`
	Title      string          `json:"title,omitempty"`
	Category   ExplainCategory `json:"category,omitempty"`
	Relation   string          `json:"relation,omitempty"`
	Index      string          `json:"index,omitempty"`
	Cost       *float64        `json:"cost,omitempty"`
	CostModel  string          `json:"cost_model,omitempty"`
	Rows       *float64        `json:"rows,omitempty"`
	ActualRows *float64        `json:"actual_rows,omitempty"`
	Width      *float64        `json:"width,omitempty"`
	Details    []string        `json:"details,omitempty"`
	Children   []ExplainNode   `json:"children,omitempty"`
}
type ExplainPlan struct {
	Statement string        `json:"statement,omitempty"`
	Mode      string        `json:"mode,omitempty"`
	Nodes     []ExplainNode `json:"nodes"`
	Raw       string        `json:"raw,omitempty"`
	RawFormat string        `json:"raw_format,omitempty"`
	Warnings  []string      `json:"warnings,omitempty"`
}

type Capabilities struct {
	Name    string `json:"name"`
	Display string `json:"display"`
	// Driver is the non-unique database-family key. It is optional for
	// backwards compatibility; when omitted, hosts use Name.
	Driver            string               `json:"driver,omitempty"`
	Targets           []TargetPattern      `json:"targets,omitempty"`
	Form              *FormSpec            `json:"form,omitempty"`
	QueryLanguage     *QueryLanguage       `json:"query_language,omitempty"`
	WriteCapabilities WriteCapabilities    `json:"write_capabilities"`
	Workspace         *WorkspaceCapability `json:"workspace,omitempty"`
	Explain           *ExplainCapability   `json:"explain,omitempty"`
	// QueryConfirmation marks a driver whose statements are classified by
	// the plugin before execution instead of by the host's SQL keywords.
	QueryConfirmation bool `json:"query_confirmation,omitempty"`
}
type FormValues struct {
	Host     string            `json:"host,omitempty"`
	Port     string            `json:"port,omitempty"`
	User     string            `json:"user,omitempty"`
	Pass     string            `json:"pass,omitempty"`
	Database string            `json:"database,omitempty"`
	TLS      string            `json:"tls,omitempty"`
	Extras   map[string]string `json:"extras,omitempty"`
}
type DatabaseInfo struct {
	Product string `json:"product"`
	Version string `json:"version"`
}
type SchemaObject struct {
	Database   string `json:"database"`
	Type       string `json:"type"`
	Name       string `json:"name"`
	RowCount   *int64 `json:"row_count,omitempty"`
	Definition string `json:"definition,omitempty"`
}
type DocumentPayload struct {
	Format DocumentFormat `json:"format"`
	Data   []byte         `json:"data"`
}
type StatementMetadata struct {
	Language   string `json:"language"`
	Replayable bool   `json:"replayable"`
	Sensitive  bool   `json:"sensitive"`
}
type Result struct {
	Columns           []string           `json:"columns"`
	ColumnTypes       []string           `json:"column_types"`
	Rows              [][]*string        `json:"rows"`
	UntruncatedRows   [][]*string        `json:"untruncated_rows"`
	TypedRows         [][]Value          `json:"typed_rows,omitempty"`
	RowsAffected      int64              `json:"rows_affected"`
	HasMore           bool               `json:"has_more"`
	DurationNS        int64              `json:"duration_ns"`
	Truncated         bool               `json:"truncated"`
	DocumentIDs       []DocumentPayload  `json:"document_ids,omitempty"`
	Statement         string             `json:"statement,omitempty"`
	StatementMetadata *StatementMetadata `json:"statement_metadata,omitempty"`
}
type IndexKind int

const (
	IndexPrimaryKey IndexKind = 1
	IndexUnique     IndexKind = 2
	IndexRegular    IndexKind = 3
)

type ColumnInfo struct {
	Name         string      `json:"name"`
	Type         string      `json:"type"`
	Attributes   string      `json:"attributes"`
	Nullable     bool        `json:"nullable"`
	DefaultValue *string     `json:"default_value"`
	PrimaryKey   int         `json:"primary_key"`
	Indexes      []IndexKind `json:"indexes"`
}
type ColumnDef struct {
	Name         string  `json:"name"`
	Type         string  `json:"type"`
	Nullable     bool    `json:"nullable"`
	DefaultValue *string `json:"default_value"`
	Attributes   *string `json:"attributes"`
}
type ColumnChange struct {
	PreviousName string  `json:"previous_name"`
	Name         string  `json:"name"`
	Type         string  `json:"type"`
	Nullable     bool    `json:"nullable"`
	DefaultValue *string `json:"default_value"`
	Attributes   *string `json:"attributes"`
}
type IndexInfo struct {
	Name       string   `json:"name"`
	Unique     bool     `json:"unique"`
	PrimaryKey bool     `json:"primary_key"`
	Columns    []string `json:"columns"`
}
type IndexChange = IndexInfo
type ForeignKeyInfo struct {
	ID             string   `json:"id"`
	Columns        []string `json:"columns"`
	ReferenceTable string   `json:"reference_table"`
	// ReferenceSchema is the referenced database or schema when supplied separately.
	ReferenceSchema  string   `json:"reference_schema,omitempty"`
	ReferenceColumns []string `json:"reference_columns"`
	OnDelete         string   `json:"on_delete"`
	OnUpdate         string   `json:"on_update"`
}
type ReferencingForeignKeyInfo struct {
	ForeignKeyInfo
	Table string `json:"table"`
}
type ForeignKeyChange struct {
	Columns          []string `json:"columns"`
	ReferenceTable   string   `json:"reference_table"`
	ReferenceColumns []string `json:"reference_columns"`
	OnDelete         string   `json:"on_delete"`
	OnUpdate         string   `json:"on_update"`
}
type BrowseFilter struct {
	Column   string `json:"column"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}
type BrowseSort struct {
	Column     string `json:"column"`
	Descending bool   `json:"descending"`
}
type BrowseOptions struct {
	Columns []string       `json:"columns,omitempty"`
	Filters []BrowseFilter `json:"filters,omitempty"`
	Sorts   []BrowseSort   `json:"sorts,omitempty"`
	Offset  int            `json:"offset,omitempty"`
	Limit   int            `json:"limit,omitempty"`
}
type ValueKind string

const (
	ValueDefault     ValueKind = "default"
	ValueNull        ValueKind = "null"
	ValueString      ValueKind = "string"
	ValueSQLiteText  ValueKind = "sqlite_text"
	ValueSQLiteReal  ValueKind = "sqlite_real"
	ValueBool        ValueKind = "bool"
	ValueInteger     ValueKind = "integer"
	ValueIntegerText ValueKind = "integer_text"
	ValueFloat       ValueKind = "float"
	ValueBytes       ValueKind = "bytes"
	ValueDecimal     ValueKind = "decimal"
	ValueTimestamp   ValueKind = "timestamp"
	ValueArray       ValueKind = "array"
	ValueObject      ValueKind = "object"
)

type Value struct {
	Kind      ValueKind    `json:"kind"`
	String    string       `json:"string,omitempty"`
	Bool      bool         `json:"bool,omitempty"`
	Integer   int64        `json:"integer,omitempty"`
	Float     float64      `json:"float,omitempty"`
	Bytes     []byte       `json:"bytes,omitempty"`
	Decimal   string       `json:"decimal,omitempty"`
	Timestamp string       `json:"timestamp,omitempty"`
	Array     []Value      `json:"array,omitempty"`
	Object    []NamedValue `json:"object,omitempty"`
}
type NamedValue struct {
	Name  string `json:"name"`
	Value Value  `json:"value"`
}
type RowValue struct {
	Name  string `json:"name"`
	Value Value  `json:"value"`
}
type RowWriteOperation string

const (
	RowWriteInsert RowWriteOperation = "insert"
	RowWriteUpdate RowWriteOperation = "update"
	RowWriteDelete RowWriteOperation = "delete"
)

type RowWriteRequest struct {
	Operation RowWriteOperation `json:"operation"`
	Table     string            `json:"table"`
	Key       []RowValue        `json:"key,omitempty"`
	Values    []RowValue        `json:"values,omitempty"`
}
type WriteResult struct {
	RowsAffected      int64              `json:"rows_affected"`
	Statement         string             `json:"statement,omitempty"`
	StatementMetadata *StatementMetadata `json:"statement_metadata,omitempty"`
}
type RowWriteResponse struct {
	Result WriteResult `json:"result"`
}
type DocumentWriteOperation string

const (
	DocumentWriteRead    DocumentWriteOperation = "read"
	DocumentWriteInsert  DocumentWriteOperation = "insert"
	DocumentWriteReplace DocumentWriteOperation = "replace"
	DocumentWriteDelete  DocumentWriteOperation = "delete"
)

type DocumentWriteRequest struct {
	Operation  DocumentWriteOperation `json:"operation"`
	Collection string                 `json:"collection"`
	ID         *DocumentPayload       `json:"id,omitempty"`
	Document   *DocumentPayload       `json:"document,omitempty"`
}
type DocumentWriteResponse struct {
	Result   WriteResult      `json:"result"`
	Document *DocumentPayload `json:"document,omitempty"`
}
type HandlerContext struct{ Context context.Context }
type BuildTargetResult struct {
	Target string `json:"target"`
	OK     bool   `json:"ok"`
}
type OpenResult struct {
	Info    DatabaseInfo
	Service SessionService
}
type StatementRequest struct {
	Statement string `json:"statement"`
}
type TableRequest struct {
	Table string `json:"table"`
}
type IndexChangeRequest struct {
	Table  string      `json:"table"`
	Change IndexChange `json:"change"`
}
type ReplaceIndexRequest struct {
	Table   string      `json:"table"`
	OldName string      `json:"old_name"`
	Change  IndexChange `json:"change"`
}
type DropRequest struct {
	Table string `json:"table"`
	Name  string `json:"name"`
}
type ForeignKeyChangeRequest struct {
	Table  string           `json:"table"`
	Change ForeignKeyChange `json:"change"`
}
type ReplaceForeignKeyRequest struct {
	Table   string           `json:"table"`
	OldName string           `json:"old_name"`
	Change  ForeignKeyChange `json:"change"`
}
type ColumnChangeRequest struct {
	Table  string       `json:"table"`
	Change ColumnChange `json:"change"`
}
type AddColumnRequest struct {
	Table string    `json:"table"`
	Def   ColumnDef `json:"def"`
}
type BrowseTableRequest struct {
	Table   string        `json:"table"`
	Options BrowseOptions `json:"options"`
}
type WorkspaceViewTarget struct {
	Kind     WorkspaceViewScope `json:"kind"`
	Database string             `json:"database,omitempty"`
	Schema   string             `json:"schema,omitempty"`
	Table    string             `json:"table,omitempty"`
}
type WorkspaceViewRequest struct {
	ViewID string              `json:"view_id"`
	Target WorkspaceViewTarget `json:"target"`
}
type EmptyRequest struct{}

type SessionService interface {
	Execute(context.Context, StatementRequest) (Result, error)
	ExecuteReadOnly(context.Context, StatementRequest) (Result, error)
	Validate(context.Context, StatementRequest) error
	ListSchema(context.Context, EmptyRequest) ([]SchemaObject, error)
	TableInfo(context.Context, TableRequest) ([]ColumnInfo, error)
	ListIndexes(context.Context, TableRequest) ([]IndexInfo, error)
	CreateIndex(context.Context, IndexChangeRequest) error
	ReplaceIndex(context.Context, ReplaceIndexRequest) error
	DropIndex(context.Context, DropRequest) error
	ListForeignKeys(context.Context, TableRequest) ([]ForeignKeyInfo, error)
	ListReferencingForeignKeys(context.Context, TableRequest) ([]ReferencingForeignKeyInfo, error)
	ListForeignKeysAll(context.Context, EmptyRequest) (map[string][]ForeignKeyInfo, error)
	ListIndexesAll(context.Context, EmptyRequest) (map[string][]IndexInfo, error)
	CreateForeignKey(context.Context, ForeignKeyChangeRequest) error
	ReplaceForeignKey(context.Context, ReplaceForeignKeyRequest) error
	DropForeignKey(context.Context, DropRequest) error
	AlterColumn(context.Context, ColumnChangeRequest) error
	DropColumn(context.Context, DropRequest) error
	AddColumn(context.Context, AddColumnRequest) error
	BrowseTable(context.Context, BrowseTableRequest) (Result, error)
	Close() error
}
type RowWriter interface {
	RowWrite(context.Context, RowWriteRequest) (RowWriteResponse, error)
}
type DocumentWriter interface {
	DocumentWrite(context.Context, DocumentWriteRequest) (DocumentWriteResponse, error)
}
type WorkspaceViewProvider interface {
	WorkspaceView(context.Context, WorkspaceViewRequest) (Result, error)
}
type ExplainProvider interface {
	ExplainOptions(context.Context, string) ([]ExplainMode, error)
	Explain(context.Context, ExplainRequest) (ExplainPlan, error)
}

// QueryConfirmationProvider is the optional session handler for drivers that
// advertise query_confirmation. It reports whether a statement modifies data
// and needs confirmation before execution.
type QueryConfirmationProvider interface {
	RequiresQueryConfirmation(context.Context, StatementRequest) (bool, error)
}
type Factory interface {
	Capabilities() Capabilities
	BuildTarget(context.Context, FormValues) (BuildTargetResult, error)
	Open(context.Context, string) (OpenResult, error)
}
