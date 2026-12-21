// Package ternview displays and edits workbench queries in a Tern surface.
package ternview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	explainmodel "github.com/l3aro/perk-workbench/internal/explain"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// ErrConfirmationRequired asks the viewer to confirm a destructive statement.
var ErrConfirmationRequired = errors.New("destructive query requires confirmation")

// Snapshot is the schema, statement, and query result shown in the viewer.
type Snapshot struct {
	// Revision orders authoritative snapshots across update and query channels.
	// Callers not using live updates may leave it at zero.
	Revision                  uint64
	Schema                    []SchemaItem
	SchemaForeignKeysRevision uint64
	SchemaIndexesRevision     uint64
	ScopeDiagramRevision      uint64
	Columns                   []string
	Rows                      [][]string
	// RawRows parallels Rows; a nil cell represents SQL NULL.
	RawRows [][]*string
	// Nulls parallels Rows when the source supplies null information.
	Nulls [][]bool
	// BrowseKeys parallels RawRows with each row's typed identity; a nil
	// entry cannot be edited or deleted.
	BrowseKeys []BrowseRowKey
	// BrowseWriteInfo describes the page's write surface.
	BrowseWriteInfo *BrowseWriteInfo
	// Status is the caller's transient status message (a notification's
	// text), shown at the dock's start while it is set.
	Status string
	// ResultsStatus describes the last result set, shown at the workspace
	// status line's end like the TUI's pane status.
	ResultsStatus string
	// ReadOnly marks a locked connection in the footer.
	ReadOnly bool
	// VimMode makes the query editor modal, with the program owning every
	// key (config.json's vim_mode).
	VimMode bool
	// Product and Version name the connected database in the footer.
	Product, Version string
	Statement        string
	// History contains previously run statements, newest first.
	History []string
	// QueryLog contains sanitized query log entries in display order.
	QueryLog                    []QueryLogEntry
	QueryLogPageSize            int
	Notifications               []NotificationEntry
	NotificationPopup           *NotificationEntry
	NotificationPopupGeneration uint64
	// ExplainOptions returns the explain modes supported for one statement.
	ExplainOptions func(string) []sharedsql.ExplainMode
	// Explain runs one explain mode asynchronously and returns the updated
	// snapshot carrying ExplainPlan (or the failure).
	Explain func(context.Context, string, string) (Snapshot, error)
	// ExplainPlan is the active visual plan shown in the result area; nil
	// shows the ordinary result grid.
	ExplainPlan *sharedsql.ExplainPlan
	// QuoteIdentifier and QuoteTable apply the connected product's quoting.
	QuoteIdentifier func(string) string
	QuoteTable      func(SchemaItem) string
	// Quit asks the host to quit the workbench; the host decides whether it
	// may, so a locked session can refuse.
	Quit func()
	// Disconnect asks the host to close the connection and keep the session
	// open on its connection screen.
	Disconnect func()
	// Native marks a surface that is the app's whole interface: Escape then
	// closes its modals but never the surface itself.
	Native bool
	// EditorLabel names the query tab ("SQL", "Command"); empty means SQL.
	EditorLabel string
	// CompletionWords are language-specific candidates (commands, builtins)
	// in addition to schema objects and result columns.
	CompletionWords []string
	// Browse loads a bounded, read-only page for a schema object.
	Browse BrowseFunc
	// BrowseWrite executes a confirmed row write; nil leaves browse read-only.
	BrowseWrite BrowseWriteFunc
	// SchemaChange executes one confirmed native schema mutation. A nil
	// function leaves schema editing unavailable.
	SchemaChange SchemaChangeFunc
	// Database is the connected database name, used to keep the database
	// actions safe (no rename or drop of the connected database).
	Database string
	// Document describes the browse object's whole-document write surface.
	Document      *sharedsql.DocumentWriteCapability
	DocumentIDs   []sharedsql.DocumentPayload
	DocumentRead  func(context.Context, SchemaItem, sharedsql.DocumentPayload) (sharedsql.DocumentPayload, error)
	DocumentWrite func(context.Context, sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error)
	// ScopeDiagram loads the objects and foreign keys in a database or schema.
	ScopeDiagram func(context.Context, SchemaItem) (ScopeDiagramData, error)
	// TableDiagram builds the selected table's focus flowchart for the given
	// item, ring depth and mode (false relationships, true indexes).
	TableDiagram      func(item SchemaItem, depth int, indexMode bool) (diagram.Graph, bool)
	Chat              ChatSnapshot
	ChatRequest       func(context.Context, ChatRequest)
	LoadAISettings    func() (*AISettings, error)
	SaveAISettings    func(context.Context, AISettings) error
	Connection        *ConnectionSnapshot
	ConnectionRequest func(context.Context, ConnectionRequest)
	// Lineage returns a plain-text dependency report for one schema object.
	// It runs locally against the loaded schema metadata.
	Lineage func(SchemaItem) (string, error)
	// DataAction runs one confirmable data operation initiated from the
	// native UI (export/import files, SQL scripts, schema diff).
	DataAction    DataActionFunc
	Plugin        *PluginSnapshot
	PluginRequest func(context.Context, PluginRequest)
}

// NotificationEntry is one captured notification from the authoritative model.
type NotificationEntry struct {
	ID                                         int64
	Timestamp, Time, Title, Description, Level string
}

// QueryLogEntry is one sanitized query log entry.
type QueryLogEntry struct {
	Statement, Status, Message, Time string
	DateTime, Duration               string
	Hint, SuggestedStatement         string
	Replayable                       bool
	// DirectReplay is true only when the execution target is known to match
	// the target on which this entry was originally executed.
	DirectReplay bool
}

// SchemaItem is one entry in the schema list.
type SchemaItem struct{ Name, Database, Kind, Definition string }

// DataActionRequest is one native data operation request.
type DataActionRequest struct {
	Action   string // export, import, run-sql, schema-diff
	Path     string
	Format   string
	Profile  string
	Table    string
	Database string
	Kind     string
}

// DataActionFunc executes one data operation and returns a status line.
type DataActionFunc func(context.Context, DataActionRequest) (string, error)

// nativeDataForm is the single-field prompt used by native data actions.
type nativeDataForm struct {
	action, title, label, placeholder, meta string
	value, table, database, kind, err       string
}

// SchemaColumn describes a column or field in an inspected schema item.
type SchemaColumn struct {
	Name, Type, Attributes string
	Nullable               bool
	Default                *string
	PrimaryKey             int
}

// SchemaSection identifies a section of a schema item's structure.
type SchemaSection string

const (
	SchemaColumns     SchemaSection = "columns"
	SchemaIndexes     SchemaSection = "indexes"
	SchemaForeignKeys SchemaSection = "foreign-keys"
)

// SchemaIndex describes an index and its ordered columns.
type SchemaIndex struct {
	Name               string
	Unique, PrimaryKey bool
	Columns            []string
}

// SchemaForeignKey describes a foreign key and its reference.
type SchemaForeignKey struct {
	ID                 string
	Columns            []string
	ReferenceTable     string
	ReferenceSchema    string
	ReferenceColumns   []string
	OnDelete, OnUpdate string
}

// SchemaInspection contains the requested section of a schema item's structure.
type SchemaInspection struct {
	Columns     []SchemaColumn
	Indexes     []SchemaIndex
	ForeignKeys []SchemaForeignKey
}

// SchemaInspectFunc retrieves one section of a table, view, or collection.
type SchemaInspectFunc func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error)

// BrowseFunc loads a page of rows without changing database state.
type BrowseFunc func(context.Context, SchemaItem, sharedsql.BrowseOptions) (Snapshot, bool, error)

// BrowseColumn describes one writable column of a browsed table.
type BrowseColumn struct {
	Name, Type string
	Nullable   bool
	PrimaryKey int
}

// BrowseWrite describes the write surface of a browsed object.
type BrowseWriteInfo struct {
	Enabled  bool
	ReadOnly bool
	Reason   string
	Columns  []BrowseColumn
}

// BrowseRowKey is one row's typed primary-key identity.
type BrowseRowKey []sharedsql.RowValue

// BrowseWriteRequest is one row write the viewer asks the app to execute.
// A nil Key means insert; updates and deletes carry the row identity.
type BrowseWriteRequest struct {
	Action string // insert, update, delete
	Item   SchemaItem
	Key    BrowseRowKey
	Values []sharedsql.RowValue
}

// BrowseWriteResult reports one executed write.
type BrowseWriteResult struct {
	Err     error
	Status  string
	Changed int64
}

// BrowseWriteFunc executes a confirmed row write.
type BrowseWriteFunc func(context.Context, BrowseWriteRequest) BrowseWriteResult

type browseWriteResult struct {
	result BrowseWriteResult
}

type browseResult struct {
	snapshot Snapshot
	hasMore  bool
	err      error
}

type inspectResult struct {
	inspection SchemaInspection
	err        error
}

// ScopeRelationship is one foreign key declared by Child. Cardinality is
// parent-to-child, for example "1 : N" for a many-to-one foreign key or
// "1 : 1" when a unique child index covers the foreign-key columns.
type ScopeRelationship struct {
	Child       SchemaItem
	Key         SchemaForeignKey
	Cardinality string
}

// ScopeDiagramData contains the objects and actual foreign keys in a scope.
type ScopeDiagramData struct {
	Items         []SchemaItem
	Relationships []ScopeRelationship
}

type scopeDiagramResult struct {
	data ScopeDiagramData
	err  error
}

type queryResult struct {
	snapshot  Snapshot
	err       error
	statement string
}
type queryFunc func(context.Context, string, bool) (Snapshot, error)

// cellDetail is the full, untruncated value of one selected result cell or
// another read-only text detail (definition, lineage, result-set copy).
type cellDetail struct {
	heading string
	title   string
	value   string
}

type externalEditResult struct {
	value string
	err   error
}

type schemaField struct {
	key, label, placeholder string
}

type schemaForm struct {
	kind       string
	table      SchemaItem
	title      string
	fields     []schemaField
	values     []string
	focus      int
	cursor     int
	confirming bool
	err        string
	// previous is the entity the form edits: a column name, index name,
	// foreign-key id, or the original database/schema name.
	previous string
	// nullable and indexKind back the non-text controls.
	nullable  bool
	indexKind string
	// preview is the confirmation line for service-backed mutations, which
	// have no single SQL statement.
	preview string
}

type documentEditorState struct {
	mode       string // insert or edit
	item       SchemaItem
	identity   sharedsql.DocumentPayload
	text       []rune
	cursor     int
	loading    bool
	saving     bool
	confirming bool
	err        string
}

type documentReadResult struct {
	payload sharedsql.DocumentPayload
	err     error
}

type documentWriteResult struct {
	result sharedsql.WriteResult
	err    error
}

type editorUndo struct {
	from, inserted int
	deleted        []rune
	cursor         int
}

type savedDraft struct {
	draft                    []rune
	cursor                   int
	undo, redo               []editorUndo
	historyIndex             int
	historyDraft             string
	historyCursor            int
	historyUndo, historyRedo []editorUndo
	historyActive            bool
}

type viewer struct {
	snapshot                 Snapshot
	draft                    []rune
	cursor                   int
	anchor                   int
	selecting                bool
	verticalColumn           int
	verticalColumnSet        bool
	undo                     []editorUndo
	redo                     []editorUndo
	historyIndex             int // zero is the draft; entries are one-based
	historyDraft             string
	historyCursor            int
	historyUndo              []editorUndo
	historyRedo              []editorUndo
	historyActive            bool
	displacedDrafts          []savedDraft
	focus                    int // editor, schema, results, query log, schema filter, browse filter
	filter                   []rune
	filterCursor             int
	results                  bool
	logView                  bool
	logRow                   int
	logGeneration            uint64
	notificationsOpen        bool
	notificationRow          int
	notificationGeneration   uint64
	chatView                 bool // fullscreen chat; default is the right dock
	chatHidden               bool
	chatDraft                []rune
	chatCursor               int
	chatDrafts               map[string]string
	chatPendingID            uint64
	chatPendingConversation  string
	chatPendingEdited        bool
	chatSwitchPending        uint64
	chatHistoryIndex         int
	chatHistoryDraft         string
	chatSlashIndex           int
	chatSlashDismissed       string
	chatControl              string
	chatResumeOpen           bool
	chatResumeID             string
	chatGeneration           uint64
	chatApprovalGeneration   uint64
	chatApproval             ChatApproval
	chatApprovalPresent      bool
	chatApprovalConversation string
	chatApprovalHandled      bool
	schemaRow, resultRow     int
	collapsedDatabases       map[string]bool
	collapsedSchemas         map[string]bool
	resultCol                int
	confirm                  string
	explainStatement         string
	explainChoices           []sharedsql.ExplainMode
	explainChoice            int
	planModel                explainmodel.Model
	planSignature            string
	planView                 string
	planSelected             int
	planVisible              bool
	message                  string
	cancel                   context.CancelFunc
	cellDetail               *cellDetail
	dataForm                 *nativeDataForm
	logDetail                *QueryLogEntry
	externalEditor           chan externalEditResult
	paletteOpen              bool
	completionOpen           bool
	completionItems          []string
	completionIndex          int
	completionPrefixStart    int
	paletteQuery             []rune
	paletteCursor            int
	paletteIndex             int
	helpOpen                 bool
	settingsOpen             bool
	fullscreen               int
	quitDialog               bool
	schemaForm               *schemaForm
	schemaChoice             *schemaChoiceState
	pendingSchemaChoice      string
	aiSettings               *aiSettingsState
	document                 *documentEditorState
	documentReadDone         chan documentReadResult
	documentWriteDone        chan documentWriteResult
	cancelling               bool
	done                     chan queryResult
	inspect                  SchemaInspectFunc
	inspectOpen              bool
	inspectItem              int
	// targetItem is the object whose tabs the workspace shows, kept across
	// closing the structure, browse, or diagram view like the TUI target.
	targetItem           SchemaItem
	targetOpen           bool
	inspectSection       SchemaSection
	inspection           SchemaInspection
	inspectErr           error
	inspectCancel        context.CancelFunc
	inspectDone          chan inspectResult
	inspectReload        SchemaSection
	inspectReloadPending SchemaSection
	inspectWorkers       sync.WaitGroup
	relationshipDiagram  bool
	indexDiagram         bool
	diagramDepth         int
	explorer             diagramExplorer
	scopeOpen            bool
	scopeItem            SchemaItem
	scopeData            ScopeDiagramData
	scopeRow             int
	scopeGeneration      uint64
	scopeErr             error
	scopeCancel          context.CancelFunc
	scopeDone            chan scopeDiagramResult
	scopeWorkers         sync.WaitGroup
	browse               BrowseFunc
	browseOpen           bool
	browseView           bool
	browseItem           SchemaItem
	browseSnapshot       Snapshot
	browseColumns        []string
	browseSort           *sharedsql.BrowseSort
	browseFilters        []sharedsql.BrowseFilter
	browseFilterOperator sharedsql.BrowseFilterOperator
	browseFilterValue    []rune
	browseFilterCursor   int
	browseFilterOpen     bool
	suppressAutoInspect  bool
	browseOffset         int
	browseLimit          int
	browseMore           bool
	browseErr            error
	browseCancel         context.CancelFunc
	browseDone           chan browseResult
	browseWorkers        sync.WaitGroup
	browseRow, browseCol int
	browseWriteFn        BrowseWriteFunc
	browseWrite          *browseWriteState
	viewportCols         int
	narrow               bool
	narrowPane           string
	focusRequest         *string
	vimMode              bool
	vimInsert            bool
	writeFocused         bool
	cellEditSaveFocus    bool
	browseWriteDone      chan browseWriteResult
	browseWriteCancel    context.CancelFunc
	browseWriteWorkers   sync.WaitGroup
	connection           connectionUI
	databaseSwitch       databaseSwitchState
	plugin               pluginUI
}

func newViewer(s Snapshot) *viewer {
	draft := []rune(s.Statement)
	v := &viewer{snapshot: s, browse: s.Browse, browseWriteFn: s.BrowseWrite, draft: draft, cursor: len(draft), chatDrafts: make(map[string]string), chatHistoryIndex: -1, vimMode: s.VimMode, diagramDepth: 1, planView: "graph", planSelected: -1}
	v.syncExplainPlan()
	v.initConnection(s.Connection)
	for id, text := range s.Chat.Drafts {
		v.chatDrafts[id] = text
	}
	v.chatDraft = []rune(v.chatDrafts[s.Chat.ActiveID])
	v.chatCursor = len(v.chatDraft)
	if s.Chat.Approval != nil {
		v.chatApproval, v.chatApprovalPresent, v.chatApprovalConversation = *s.Chat.Approval, true, s.Chat.ActiveID
	}
	return v
}

// updateSnapshot retains local interaction state while accepting an authoritative
// model update. Schema indices must be remapped because the list can reorder.
func (v *viewer) updateSnapshot(snapshot Snapshot) {
	if snapshot.Revision < v.snapshot.Revision {
		return
	}
	oldScopeRevision := v.snapshot.ScopeDiagramRevision
	oldForeignKeysRevision, oldIndexesRevision := v.snapshot.SchemaForeignKeysRevision, v.snapshot.SchemaIndexesRevision
	selected := v.selectedSchema()
	var selectedItem SchemaItem
	if selected >= 0 {
		selectedItem = v.snapshot.Schema[selected]
	}
	var inspected SchemaItem
	if v.inspectOpen {
		inspected = v.snapshot.Schema[v.inspectItem]
	}
	v.remapLogSelection(snapshot.QueryLog)
	v.remapNotificationSelection(snapshot.Notifications)
	v.remapChatSnapshot(snapshot)
	v.remapConnection(snapshot.Connection)
	v.remapPlugin(snapshot.Plugin)
	v.snapshot = snapshot
	v.reconcileDatabaseSwitch(snapshot)
	if v.vimMode != snapshot.VimMode {
		v.vimMode, v.vimInsert = snapshot.VimMode, false
	}
	if !snapshot.Chat.Enabled {
		v.chatResumeOpen = false
	}
	if !snapshot.Chat.Enabled && (v.chatView || v.chatHidden || v.focus == 10 || v.focus == 11) {
		v.chatView, v.chatHidden = false, false
		if v.focus == 10 || v.focus == 11 {
			v.focus = 0
		}
		if v.narrow && v.narrowPane == narrowPaneChat {
			v.narrowPane = narrowPaneWorkspace
		}
	}
	if v.targetOpen {
		if index := slices.Index(snapshot.Schema, v.targetItem); index < 0 {
			v.targetOpen, v.targetItem = false, SchemaItem{}
		} else {
			v.targetItem = snapshot.Schema[index]
		}
	}
	v.browse = snapshot.Browse
	if v.scopeOpen && (snapshot.ScopeDiagramRevision != oldScopeRevision || snapshot.SchemaForeignKeysRevision != oldForeignKeysRevision || snapshot.SchemaIndexesRevision != oldIndexesRevision || !slices.Contains(snapshot.Schema, v.scopeItem)) {
		v.closeScopeDiagram()
		if v.focus == 9 {
			v.focus = 1
		}
	}
	if selected >= 0 {
		v.schemaRow = slices.Index(snapshot.Schema, selectedItem)
	}
	if v.schemaRow < 0 || v.schemaRow >= len(snapshot.Schema) {
		v.schemaRow = 0
	}
	if v.inspectOpen {
		v.inspectItem = slices.Index(snapshot.Schema, inspected)
		if v.inspectItem < 0 {
			v.closeInspect()
		} else if inspectSectionChanged(v.inspectSection, oldForeignKeysRevision, snapshot.SchemaForeignKeysRevision, oldIndexesRevision, snapshot.SchemaIndexesRevision) {
			if v.inspectCancel != nil {
				v.inspectCancel()
			}
			v.inspectCancel, v.inspectDone = nil, nil
			v.inspection = SchemaInspection{}
			v.explorer.reset()
			if v.inspectReload != "" {
				v.inspectReloadPending, v.inspectReload, v.inspectErr = v.inspectReload, "", nil
			} else {
				v.inspectErr = errors.New("Schema changed; retry structure")
			}
		}
	}
	v.resultRow = min(v.resultRow, max(0, len(snapshot.Rows)-1))
	v.resultCol = min(v.resultCol, max(0, len(snapshot.Columns)-1))
	v.syncExplainPlan()
}

// inspectSectionChanged reports whether a revision bump invalidates the
// section on screen. Columns have no revision; index and foreign-key changes
// only invalidate their own tab.
func inspectSectionChanged(section SchemaSection, oldFK, newFK, oldIndexes, newIndexes uint64) bool {
	switch section {
	case SchemaColumns:
		return false
	case SchemaIndexes:
		return newIndexes != oldIndexes
	case SchemaForeignKeys:
		return newFK != oldFK
	}
	return newFK != oldFK || newIndexes != oldIndexes
}

func chatFocusReturned(oldFocus, newFocus int) bool {
	return (oldFocus == 10 || oldFocus == 11) && newFocus == 0
}

func (v *viewer) remapChatSnapshot(snapshot Snapshot) {
	oldID, newID := v.snapshot.Chat.ActiveID, snapshot.Chat.ActiveID
	draftBefore := string(v.chatDraft)
	if v.chatPendingID != 0 && snapshot.Chat.SendRequestID == v.chatPendingID {
		if snapshot.Chat.SendAccepted {
			text := v.chatDrafts[v.chatPendingConversation]
			if !v.chatPendingEdited {
				text = ""
			}
			if v.chatPendingConversation == "" && snapshot.Chat.SendConversationID != "" {
				if _, exists := v.chatDrafts[snapshot.Chat.SendConversationID]; !exists {
					v.chatDrafts[snapshot.Chat.SendConversationID] = text
				}
				delete(v.chatDrafts, "")
				if oldID == "" && newID == "" {
					v.chatDraft, v.chatCursor = nil, 0
				}
			} else {
				v.chatDrafts[v.chatPendingConversation] = text
				if oldID == v.chatPendingConversation {
					v.chatDraft, v.chatCursor = []rune(text), len([]rune(text))
				}
			}
		}
		v.chatPendingID = 0
	}
	if v.chatSwitchPending != 0 && snapshot.Chat.SwitchRequestID == v.chatSwitchPending {
		v.chatSwitchPending = 0
	}
	if newID != oldID {
		text, ok := v.chatDrafts[newID]
		if !ok {
			text = snapshot.Chat.Drafts[newID]
			v.chatDrafts[newID] = text
		}
		v.chatDraft, v.chatCursor = []rune(text), len([]rune(text))
		v.chatHistoryIndex = -1
	} else if _, exists := v.chatDrafts[newID]; !exists {
		if text, available := snapshot.Chat.Drafts[newID]; available {
			v.chatDrafts[newID] = text
			v.chatDraft, v.chatCursor = []rune(text), len([]rune(text))
		}
	}
	approval := ChatApproval{}
	present := snapshot.Chat.Approval != nil
	if present {
		approval = *snapshot.Chat.Approval
	}
	if approval != v.chatApproval || present != v.chatApprovalPresent || present && snapshot.Chat.ActiveID != v.chatApprovalConversation {
		v.chatApproval, v.chatApprovalPresent, v.chatApprovalConversation = approval, present, snapshot.Chat.ActiveID
		v.chatApprovalGeneration++
		v.chatApprovalHandled = false
	}
	if !slices.Equal(snapshot.Chat.Conversations, v.snapshot.Chat.Conversations) {
		v.chatGeneration++
	}
	if string(v.chatDraft) != draftBefore {
		v.chatSlashEdited()
	}
}

// Layout paths of the native workbench controls. Canonical view ids keep the
// event handlers independent of where the panes sit in the view tree.
// nativeGridCSS styles the cell-selectable result grid: compact native rows,
// hairline separators and an accent box around the selected cell.
const nativeGridCSS = `
[data-role="perk-results"] { min-width: 0; overflow-x: auto; overflow-y: hidden; }
.perk-grid { width: 100%; border-collapse: collapse; -stencil-table-shrink: widest; }
.perk-grid thead th { padding: 2px 10px; text-align: left; font-size: 11.5px; font-weight: 600; color: var(--ink3); border-bottom: 1px solid var(--l2); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.perk-grid th.perk-rownum, .perk-grid td.perk-rownum { width: 1%; text-align: right; padding-right: 8px; }
.perk-grid td { padding: 0 10px; font-family: var(--mono); font-size: 12px; line-height: 1.4; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; border-bottom: 1px solid var(--l1); }
.perk-grid td.perk-rownum { color: var(--ink3); font-size: 11.5px; }
.perk-grid tbody tr:hover td { background: var(--l1); }
.perk-grid td[aria-selected="true"] { background: color-mix(in srgb, var(--accent) 12%, transparent); box-shadow: inset 0 0 0 2px var(--accent); }
@media (max-width: 720px) {
.perk-grid thead th, .perk-grid td { padding-left: 6px; padding-right: 6px; }
}
/* :not() chains outrank Tern's own list-item padding, like the schema rows always did. */
[data-role^="schema-"]:not([data-role="schema-database"]):not([data-role="schema-nested"]) { padding-left: 18px; }
[data-role="schema-nested"]:not([data-role="schema-database"]):not([data-role="schema-schema"]) { padding-left: 36px; }
[data-role="write-form"] .sf-field-lbl { justify-content: flex-start !important; text-align: left !important; }
[data-role="write-form"] .sf-field-lbl .sf-field-t { margin-left: 0 !important; margin-right: auto !important; text-align: left !important; }
/* Reserve the value field's height so revealing it never shifts the form. */
[data-role="write-form"] .sf-field { min-height: 30px; }
[data-role="write-actions"] { margin-top: 12px; }
[data-role="ai.settings-table"] .sf-tbl-h { height: 28px; line-height: 28px; }
/* 32.5px × Tern's 1.077 stylesheet scale = 35px; whole-pixel rows avoid uneven glyph snapping. */
[data-role="ai.settings-table"] .sf-tbl-c { height: 32.5px; box-sizing: border-box; padding-top: 7px; padding-bottom: 7px; }
[data-role="ai.settings-table"] .sf-tbl-row { border-bottom: 0 !important; }
[data-role="ai.settings-table"] .sf-tbl-c.c-badge:not(.off) { display: flex; align-items: center; align-self: center; padding: 0; }
[data-role="ai.settings-table"] .sf-tbl-c.c-badge:not(.off) .sf-badge { position: relative; top: 0.5px; }
[data-role="ai.settings-table"] .sf-tbl-c.c-btn:not(.off) .sf-button { position: relative; top: 1px; }
[data-role="ai.settings-table"]:not(:has(.off))[data-id$=".providers"] .sf-tbl-row { grid-template-columns: minmax(0,1fr) minmax(0,1.25fr) minmax(0,2.8fr) 70px 82px !important; column-gap: 4px !important; }
[data-role="ai.settings-table"]:not(:has(.off))[data-id$=".models"] .sf-tbl-row { grid-template-columns: minmax(0,1fr) minmax(0,1.6fr) minmax(0,1.4fr) minmax(0,.8fr) 70px 82px !important; column-gap: 4px !important; }
[data-role="ai.settings-table"]:not(:has(.off))[data-id$=".roles"] .sf-tbl-row { grid-template-columns: minmax(0,.9fr) minmax(0,1fr) minmax(0,1fr) minmax(0,1.4fr) minmax(0,1.1fr) 70px 82px !important; column-gap: 4px !important; }
[data-role="ai.settings-table"] .sf-tbl-c.c-btn:not(.off) { display: flex; align-items: center; justify-content: flex-end; align-self: center; padding: 0; }
[data-role="ai.settings-table"] .sf-tbl-c.c-btn:not(.off):last-child { justify-content: flex-start; }
[data-role="ai.settings-table"] .sf-tbl-h:last-child { padding-right: 0; }
.sf-overlay[data-role="ai.settings-overlay"] .sf-ov-card,
.sf-overlay:has(.sf-table[data-role="ai.settings-table"]) .sf-ov-card { width: 920px !important; max-width: calc(100% - 32px) !important; }
/* The dock badge reports the mode; hide Tern's per-input chip. */
[data-role="chat"] { flex: 1 1 auto; min-height: 0; }
[data-role="chat-messages"] { flex: 1 1 auto; min-height: 0; }
[data-role="chat-head"], [data-role="chat-composer"], [data-role="chat-list"], [data-role="chat-empty"], [data-role="chat-slash-menu"] { width: 100%; max-width: 940px; margin-left: auto; margin-right: auto; box-sizing: border-box; }
[data-role="chat-messages"] > .sf-scroll-view:has([data-role="chat-empty"]) { display: flex; flex-direction: column; height: 100%; min-height: 0; box-sizing: border-box; }
[data-role="chat-empty"] { flex: 1 1 auto; justify-content: center; padding: 24px 0; }
[data-role="chat-empty"] .sf-suggestions { width: 100%; max-width: 720px; }
[data-role="chat-composer"] { padding: 12px !important; }
.sf-ed-mode { display: none !important; }
/* The query editor fills the pane in every mode. */
[data-role="perk-editor"] { width: 100%; }
/* Tern paints gutter split panes with --sf-card-bg (an opaque card color); keep them clear over a glass window. */
.sf-split[data-variant="gutter"] .sf-split-pane { background: transparent !important; box-shadow: none !important; }
/* Connection form selects match the full-width inputs beside them. */
[data-role^="connection-field"] .sf-select, [data-role^="connection-field"] .sf-select-btn { width: 100%; box-sizing: border-box; }
[data-role^="connection-field"] .sf-select-btn { justify-content: space-between; }
[data-role="connection-control-focused"] { outline: 2px solid var(--accent) !important; outline-offset: 2px; border-radius: 7px; }
[data-role^="connection-field-focused"] .sf-select, [data-role^="connection-field-focused"] .sf-select-btn { outline: 2px solid var(--accent) !important; outline-offset: 1px; border-radius: 7px; }
[data-role="connection-toast"].sf-row { position: absolute !important; top: 12px !important; right: 16px !important; left: auto !important; bottom: auto !important; z-index: 95 !important; width: auto !important; max-width: min(440px, calc(100vw - 32px)) !important; min-height: 40px; padding: 9px 16px 9px 12px; border-radius: 12px; background: var(--pop-fill); backdrop-filter: var(--pop-filter); box-shadow: var(--pop-shadow); color: var(--t1); font-size: var(--fs-chrome); line-height: 1.35; pointer-events: none; animation: connection-toast-in 0.18s ease-out; }
[data-role="connection-toast"] svg { color: var(--tc); flex: none; width: 16px; height: 16px; }
[data-role="connection-toast"] .sf-text { white-space: normal; overflow-wrap: anywhere; }
@keyframes connection-toast-in { from { transform: translateY(-6px); } }
`

const (
	// narrowLayoutCols switches Tern's native view to one full-width pane at a
	// time, matching the TUI's compact width and keeping touch sizes usable.
	narrowLayoutCols     = 90
	narrowPaneDatabases  = "databases"
	narrowPaneWorkspace  = "workspace"
	narrowPaneQueryLog   = "query-log"
	narrowPaneChat       = "chat"
	nativeWorkspaceID    = "main.body.right.workspace"
	nativeEditorID       = nativeWorkspaceID + ".editor"
	nativeEditorInsertID = nativeWorkspaceID + ".editor-insert"
	nativeSchemaListID   = "main.body.sidebar.schema"
	nativeSchemaFilterID = "main.body.sidebar.schema-filter"
	nativeQueryLogListID = "main.body.right.query-log.list"
)

// canonicalViewID maps a rendered element id back to the flat control id the
// event handlers and tests use.
func canonicalViewID(id string) string {
	switch {
	case strings.HasPrefix(id, "main.header."):
		return "dock." + flattenAnonymous(strings.TrimPrefix(id, "main.header."))
	case strings.HasPrefix(id, nativeWorkspaceID+"."):
		rest := strings.TrimPrefix(id, nativeWorkspaceID+".")
		switch {
		case rest == "editor" || strings.HasPrefix(rest, "editor."):
			return "dock." + rest
		case rest == "editor-insert" || strings.HasPrefix(rest, "editor-insert."):
			return "dock.editor" + strings.TrimPrefix(rest, "editor-insert")
		case strings.HasPrefix(rest, "actions."):
			return "dock." + rest
		}
		path := flattenAnonymous(rest)
		if strings.HasPrefix(path, "browse.results.pager.") {
			path = "browse.results." + strings.TrimPrefix(path, "browse.results.pager.")
		}
		return "main." + path
	case strings.HasPrefix(id, "main.body.right.query-log."):
		rest := strings.TrimPrefix(id, "main.body.right.query-log.")
		path := flattenAnonymous(rest)
		path = strings.TrimPrefix(path, "head.")
		path = strings.TrimPrefix(path, "status.")
		return "main.query-log." + path
	case strings.HasPrefix(id, "main.body.sidebar."):
		rest := strings.TrimPrefix(id, "main.body.sidebar.")
		return "main." + flattenAnonymous(strings.TrimPrefix(rest, "actions."))
	case strings.HasPrefix(id, "main.body.chat."):
		return canonicalChatID(strings.TrimPrefix(id, "main.body.chat."))
	case strings.HasPrefix(id, "main.chat."):
		return canonicalChatID(strings.TrimPrefix(id, "main.chat."))
	}
	return id
}

// canonicalChatID flattens the chat subtree path to the flat control id,
// keeping the slash-list subtree intact.
func canonicalChatID(rest string) string {
	if index := strings.Index(rest, "slash."); index >= 0 {
		rest = rest[index:]
	} else if index := strings.LastIndex(rest, "."); index >= 0 {
		rest = rest[index+1:]
	}
	return "main.chat." + rest
}

// flattenAnonymous drops the positional path segments of unkeyed layout
// wrappers so handlers keep matching by control key.
func flattenAnonymous(rest string) string {
	parts := strings.Split(rest, ".")
	kept := parts[:0]
	for _, part := range parts {
		if part == "" {
			continue
		}
		if _, err := strconv.Atoi(part); err == nil {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, ".")
}

// canonicalizeInput rewrites an event's target to its canonical control id.
func canonicalizeInput(input tern.Input) {
	switch event := input.(type) {
	case *tern.Action:
		event.ID = canonicalViewID(event.ID)
	case *tern.Edit:
		event.ID = canonicalViewID(event.ID)
	case *tern.Undo:
		event.ID = canonicalViewID(event.ID)
	case *tern.Select:
		event.ID = canonicalViewID(event.ID)
	case *tern.Toggle:
		event.ID = canonicalViewID(event.ID)
	case *tern.Activate:
		event.ID = canonicalViewID(event.ID)
	case *tern.Change:
		event.ID = canonicalViewID(event.ID)
	case *tern.Focus:
		event.ID = canonicalViewID(event.ID)
	case *tern.Send:
		event.ID = canonicalViewID(event.ID)
	}
}

// modalScreenOpen reports whether a full-screen native form, whose fields Tern
// focuses itself, replaces the workspace.
func (v *viewer) modalScreenOpen() bool {
	return v.snapshot.Connection != nil && v.snapshot.Connection.Open ||
		v.snapshot.Plugin != nil && v.snapshot.Plugin.Open
}

// setViewport applies the pane's column width reported by Tern. Narrow panes
// render one pane at a time; the bool reports whether a redraw is needed.
func (v *viewer) setViewport(cols int) bool {
	cols = max(cols, 0)
	narrow := cols > 0 && cols < narrowLayoutCols
	if narrow == v.narrow && cols == v.viewportCols {
		return false
	}
	wasNarrow := v.narrow
	v.viewportCols = cols
	v.narrow = narrow
	if narrow {
		if !wasNarrow || v.narrowPane == "" {
			v.narrowPane = v.paneForFocus()
			v.fullscreen = 0
		}
		v.chatView = false
	} else {
		v.narrowPane = ""
	}
	return true
}

func (v *viewer) paneForFocus() string {
	if v.chatVisible() && (v.chatFocused() || v.chatView) {
		return narrowPaneChat
	}
	switch v.focus {
	case 3:
		return narrowPaneQueryLog
	case 1, 4:
		return narrowPaneDatabases
	default:
		return narrowPaneWorkspace
	}
}

func (v *viewer) narrowActivePane() string {
	pane := v.narrowPane
	if pane == "" {
		pane = v.paneForFocus()
	}
	if pane == narrowPaneChat && !v.chatVisible() {
		pane = narrowPaneWorkspace
	}
	return pane
}

func (v *viewer) setNarrowPane(pane string) {
	if !v.narrow {
		return
	}
	if pane == narrowPaneChat && !v.chatVisible() {
		return
	}
	switch pane {
	case narrowPaneDatabases, narrowPaneWorkspace, narrowPaneQueryLog, narrowPaneChat:
	default:
		return
	}
	v.narrowPane = pane
	switch pane {
	case narrowPaneDatabases:
		if v.focus != 1 && v.focus != 4 {
			v.focusPane(1)
		}
	case narrowPaneWorkspace:
		v.chatView = false
		switch v.focus {
		case 0, 2, 5, 9:
		default:
			if v.browseView {
				v.focus = 2
			} else {
				v.focus = 0
				v.results = false
				v.logView = false
			}
		}
	case narrowPaneQueryLog:
		v.focusPane(3)
	case narrowPaneChat:
		v.openChat()
	}
}

// syncNarrowFocus follows direct focus moves (keyboard pane cycling, editor
// and chat focus) while keeping workspace-tab focus=1 from closing the workspace.
func (v *viewer) syncNarrowFocus(before int) {
	if !v.narrow || v.focus == before {
		return
	}
	switch {
	case v.chatVisible() && (v.chatFocused() || v.chatView):
		v.narrowPane = narrowPaneChat
	case v.focus == 3:
		v.narrowPane = narrowPaneQueryLog
	case v.focus == 0, v.focus == 2, v.focus == 5, v.focus == 9:
		v.narrowPane = narrowPaneWorkspace
	case v.focus == 4:
		v.narrowPane = narrowPaneDatabases
	}
}

func (v *viewer) narrowPaneSwitcher(active string) ui.Tabs {
	tabs := ui.Tabs{Common: ui.Common{Key: "panes"}, Active: active}
	tabs.Items = append(tabs.Items,
		ui.Tab{ID: narrowPaneDatabases, Label: ui.T("Databases")},
		ui.Tab{ID: narrowPaneWorkspace, Label: ui.T("Workspace")},
		ui.Tab{ID: narrowPaneQueryLog, Label: ui.T("Log")})
	if v.chatVisible() {
		tabs.Items = append(tabs.Items, ui.Tab{ID: narrowPaneChat, Label: ui.T("Chat")})
	}
	return tabs
}

func (v *viewer) narrowView(tabs ui.Tabs) tern.View {
	active := v.narrowActivePane()
	body := ui.Col{Common: ui.Common{Key: "body", Grow: 1}, Gap: ui.GapSM}
	switch active {
	case narrowPaneDatabases:
		body.Children = tern.Nodes{v.sidebarPane()}
	case narrowPaneQueryLog:
		logPane := v.queryLogPane().(ui.Col)
		logPane.Grow = 1
		body.Children = tern.Nodes{ui.Col{
			Common:   ui.Common{Key: "right", Grow: 1},
			Children: tern.Nodes{logPane},
		}}
	case narrowPaneChat:
		body.Children = tern.Nodes{v.chatContent()}
	default:
		body.Children = tern.Nodes{ui.Col{
			Common:   ui.Common{Key: "right", Grow: 1},
			Children: tern.Nodes{v.workspacePane(tabs)},
		}}
	}
	return tern.View{
		Main:  tern.Nodes{v.headerRow(), v.narrowPaneSwitcher(active), body},
		Dock:  v.statusDock(),
		Layer: v.workspaceLayer(),
	}
}

func (v *viewer) view() tern.View {
	if v.snapshot.Connection != nil && v.snapshot.Connection.Open {
		return v.connectionView()
	}
	if v.snapshot.Plugin != nil && v.snapshot.Plugin.Open {
		return v.pluginView()
	}
	tabs := v.viewTabs()
	if v.narrow {
		return v.narrowView(tabs)
	}
	if v.chatView {
		return tern.View{Main: tern.Nodes{v.headerRow(), v.chatContent()}, Dock: v.statusDock(), Layer: v.workspaceLayer()}
	}
	if v.fullscreen == 1 {
		return tern.View{Main: tern.Nodes{v.headerRow(), v.sidebarPane()}, Dock: v.statusDock(), Layer: v.workspaceLayer()}
	}
	if v.fullscreen == 2 {
		return tern.View{Main: tern.Nodes{v.headerRow(), v.workspacePane(tabs)}, Dock: v.statusDock(), Layer: v.workspaceLayer()}
	}
	if v.fullscreen == 3 {
		return tern.View{Main: tern.Nodes{v.headerRow(), v.queryLogPane()}, Dock: v.statusDock(), Layer: v.workspaceLayer()}
	}
	right := ui.Split{
		Common:  ui.Common{Key: "right", Grow: 1},
		Dir:     ui.SplitCol,
		Variant: ui.SplitGutter,
		H:       ui.Frac(1),
		Sizes:   []float64{0.72, 0.28},
		Min:     []ui.Extent{ui.Lines(8), ui.Lines(6)},
		Children: tern.Nodes{
			v.workspacePane(tabs),
			v.queryLogPane(),
		},
	}
	body := ui.Split{
		Common:   ui.Common{Key: "body", Grow: 1},
		Dir:      ui.SplitRow,
		Variant:  ui.SplitGutter,
		H:        ui.Frac(1),
		Sizes:    []float64{0.24, 0.76},
		Min:      []ui.Extent{ui.Ch(28), ui.Ch(40)},
		Children: tern.Nodes{v.sidebarPane(), right},
	}
	if v.chatDockVisible() {
		body.Sizes = []float64{0.23, 0.54, 0.23}
		body.Min = []ui.Extent{ui.Ch(28), ui.Ch(40), ui.Ch(32)}
		body.Children = append(body.Children, v.chatContent())
	}
	return tern.View{Main: tern.Nodes{v.headerRow(), body}, Dock: v.statusDock(), Layer: v.workspaceLayer()}
}

// viewTabs is the workspace tab strip, mirroring the TUI policy: the query
// tab alone without a selection, Columns/Indexes/Foreign Keys for a selected
// table and Diagram for a database or schema scope.
func (v *viewer) viewTabs() ui.Tabs {
	label := v.snapshot.EditorLabel
	if label == "" {
		label = "SQL"
	}
	tabs := ui.Tabs{Common: ui.Common{Key: "tabs"}, Items: []ui.Tab{{ID: "query", Label: ui.T(label)}}}
	// The tab strip follows the open target, not the sidebar cursor, as the
	// TUI does: moving over a row never changes the workspace tabs.
	if item, open := v.openSchemaItem(); open && inspectable(item) {
		if v.browse != nil {
			tabs.Items = append(tabs.Items, ui.Tab{ID: "browse", Label: ui.T("Browse")})
		}
		if v.inspect != nil {
			foreignKeys := "Foreign Keys"
			if v.narrow {
				foreignKeys = "FKs"
			}
			tabs.Items = append(tabs.Items,
				ui.Tab{ID: string(SchemaColumns), Label: ui.T("Columns")},
				ui.Tab{ID: string(SchemaIndexes), Label: ui.T("Indexes")},
				ui.Tab{ID: string(SchemaForeignKeys), Label: ui.T(foreignKeys)})
		}
	} else if open && v.snapshot.ScopeDiagram != nil {
		kind := strings.ToLower(item.Kind)
		if kind == "database" || kind == "schema" {
			tabs.Items = append(tabs.Items, ui.Tab{ID: "diagram", Label: ui.T("Diagram")})
		}
	}
	active := "query"
	switch {
	case v.browseView:
		active = "browse"
	case v.scopeOpen:
		active = "diagram"
	case v.inspectOpen:
		active = string(v.inspectSection)
	}
	tabs.Active = active
	return tabs
}

// selectWorkspaceTab switches to one workspace tab, as clicking it does.
func (v *viewer) selectWorkspaceTab(ctx context.Context, id string) bool {
	if v.narrow && (id == "query" || id == "browse" || id == "diagram" ||
		id == string(SchemaColumns) || id == string(SchemaIndexes) || id == string(SchemaForeignKeys)) {
		v.narrowPane = narrowPaneWorkspace
	}
	switch id {
	case "browse":
		item, open := v.openSchemaItem()
		if !open {
			selected := v.selectedSchema()
			if selected < 0 {
				return false
			}
			item = v.snapshot.Schema[selected]
		}
		if !inspectable(item) {
			return false
		}
		v.chatView, v.notificationsOpen, v.results, v.logView = false, false, false, false
		if v.inspectOpen {
			v.closeInspect()
		}
		if v.scopeOpen {
			v.closeScopeDiagram()
		}
		if !v.browseOpen && !v.startBrowseItem(ctx, item) {
			return false
		}
		v.browseView, v.focus = true, 2
		return true
	case string(SchemaColumns), string(SchemaIndexes), string(SchemaForeignKeys):
		section := SchemaSection(id)
		item, open := v.openSchemaItem()
		if !open {
			return false
		}
		v.chatView, v.notificationsOpen, v.browseView, v.results = false, false, false, false
		if v.scopeOpen {
			v.closeScopeDiagram()
		}
		if !v.inspectOpen || v.inspectItem != slices.Index(v.snapshot.Schema, item) {
			return v.startInspectItem(ctx, item, section)
		}
		if section != v.inspectSection {
			v.loadInspectSection(ctx, section)
		}
		v.focus = 1
		return true
	case "diagram":
		item, open := v.openSchemaItem()
		if !open {
			return false
		}
		v.chatView, v.notificationsOpen, v.browseView = false, false, false
		if v.inspectOpen {
			v.closeInspect()
		}
		if !v.scopeOpen {
			return v.startScopeDiagramItem(ctx, item)
		}
		v.focus = 9
		return true
	case "query":
		v.chatView, v.notificationsOpen, v.browseView, v.results, v.logView = false, false, false, false, false
		if v.inspectOpen {
			v.closeInspect()
		}
		if v.scopeOpen {
			v.closeScopeDiagram()
		}
		v.focus = 0
		return true
	}
	return false
}

// workspaceTabFocused reports whether the workspace owns the keyboard, so the
// tab cycle shortcuts never fight a text field (editor, filters, chat, forms).
func (v *viewer) workspaceTabFocused() bool {
	if v.browseWrite != nil {
		return false
	}
	switch {
	case v.focus == 0 && v.vimMode && !v.vimInsert:
		// Normal mode never types, so H and L keep their tab meaning.
		return true
	case v.focus == 2:
		return true
	case v.focus == 1 && v.inspectOpen:
		return true
	case v.focus == 9 && v.scopeOpen:
		return true
	}
	return false
}

// cycleWorkspaceTab switches to the next or previous workspace tab.
func (v *viewer) cycleWorkspaceTab(ctx context.Context, next bool) bool {
	tabs := v.viewTabs()
	if len(tabs.Items) < 2 {
		return false
	}
	index := slices.IndexFunc(tabs.Items, func(tab ui.Tab) bool { return tab.ID == tabs.Active })
	if index < 0 {
		index = 0
	}
	step := 1
	if !next {
		step = -1
	}
	index = (index + step + len(tabs.Items)) % len(tabs.Items)
	if tabs.Items[index].ID == tabs.Active {
		return false
	}
	return v.selectWorkspaceTab(ctx, tabs.Items[index].ID)
}

// openSchemaItem returns the object whose tabs and views are open, if any:
// the inspected table, the browsed table, or the diagrammed scope.
func (v *viewer) openSchemaItem() (SchemaItem, bool) {
	return v.targetItem, v.targetOpen
}

// paneTitle renders a pane title the way the TUI frames its panes: the name
// and the focus-order number. The focused pane's title takes the accent.
func paneTitle(label string, index int, focused bool) ui.Text {
	style := "strong"
	if focused {
		style = "strong accent"
	}
	return ui.Text{Spans: []ui.Span{
		{T: label, S: style},
		{T: " <" + strconv.Itoa(index) + ">", S: "muted"},
	}}
}

// paneCount renders the muted count at a pane title's end.
func paneCount(count int, singular, plural string) ui.Text {
	label := plural
	if count == 1 {
		label = singular
	}
	return ui.Text{Spans: []ui.Span{{T: fmt.Sprintf("%d %s", count, label), S: "muted"}}}
}

// inSidebar reports whether the keys are driving the schema pane.
func (v *viewer) inSidebar() bool { return v.focus == 1 || v.focus == 4 }

// inWorkspace reports whether the keys are driving the workspace pane.
func (v *viewer) inWorkspace() bool {
	return v.focus != 3 && !v.inSidebar() && !v.chatFocused()
}

// inQueryLog reports whether the keys are driving the pinned query log.
func (v *viewer) inQueryLog() bool { return v.focus == 3 }

// headerRow mirrors the TUI header: the product mark on the left and the
// global controls at the right. The connection status belongs in the dock,
// not the header.
func (v *viewer) headerRow() ui.Row {
	end := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Wrap: true}
	end.Children = append(end.Children, compactButton(ui.Button{Common: ui.Common{Key: "commands"}, Text: "Commands", Keys: []string{"ctrl", "k"}}))
	if v.snapshot.Connection != nil && v.snapshot.ConnectionRequest != nil {
		end.Children = append(end.Children, compactButton(ui.Button{Common: ui.Common{Key: "connections"}, Text: "Connections"}))
	}
	if v.snapshot.Plugin != nil && v.snapshot.PluginRequest != nil {
		end.Children = append(end.Children, compactButton(ui.Button{Common: ui.Common{Key: "plugins"}, Text: "Plugins", Keys: []string{"ctrl", "shift", "p"}}))
	}
	if count := len(v.snapshot.Notifications); count > 0 {
		bell := compactButton(ui.Button{Common: ui.Common{Key: "notifications", Title: "Notifications", Aria: "Notifications"}, Icon: ui.IconBell, Text: strconv.Itoa(count)})
		end.Children = append(end.Children, bell)
	}
	start := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Children: tern.Nodes{
		ui.Badge{Common: ui.Common{Tone: ui.ToneAccent}, Text: "PERK WORKBENCH"},
	}}
	return ui.Row{Common: ui.Common{Key: "header"}, Justify: ui.JustifyBetween, Align: ui.AlignCenter, Wrap: true, Children: tern.Nodes{start, end}}
}

// sidebarPane is the database explorer: schema filter, object list and the
// contextual actions for the selected object.
func (v *viewer) sidebarPane() tern.Element {
	pane := ui.Col{Common: ui.Common{Key: "sidebar", Grow: 1}, Gap: ui.GapSM}
	databases := map[string]struct{}{}
	for _, item := range v.snapshot.Schema {
		if strings.EqualFold(item.Kind, "database") {
			databases[item.Name] = struct{}{}
		} else if item.Database != "" {
			databases[item.Database] = struct{}{}
		}
	}
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: tern.Nodes{paneTitle("Databases", 1, v.inSidebar()), paneCount(len(databases), "database", "databases")},
	})
	cursor := len(utf16.Encode(v.filter[:v.filterCursor]))
	pane.Children = append(pane.Children, ui.Input{
		Common: ui.Common{Key: "schema-filter"},
		Field:  ui.Field{Text: string(v.filter), Cursor: &cursor, Placeholder: ui.T("filter"), Mode: v.vimLabel()},
		Icon:   "search",
		Keys:   []string{"/"},
		Clear:  true,
	})
	list := v.schemaList()
	list.Grow = 1
	pane.Children = append(pane.Children, list)
	if actions := v.schemaActions(); len(actions) > 0 {
		pane.Children = append(pane.Children, ui.Row{Common: ui.Common{Key: "actions"}, Gap: ui.GapSM, Wrap: true, Children: actions})
	}
	return pane
}

// schemaActions lists the pointer actions available for the current scope.
func (v *viewer) schemaActions() []tern.Element {
	if v.results || v.browseView || v.chatView {
		return nil
	}
	var actions []tern.Element
	i := v.selectedSchema()
	if i < 0 {
		return actions
	}
	item := v.snapshot.Schema[i]
	if kind := strings.ToLower(item.Kind); kind == "database" || kind == "schema" {
		if v.canSwitchDatabase(item) {
			actions = append(actions, compactButton(ui.Button{
				Common:   ui.Common{Key: "switch-database"},
				Text:     "Switch database",
				Disabled: disabledUnless(!v.databaseSwitchInFlight()),
			}))
		}
		if v.snapshot.ScopeDiagram != nil {
			actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "open-scope-diagram"}, Text: "Diagram", Keys: []string{"D"}}))
		}
		if v.schemaEditing() {
			if v.schemaCanCreateTable(item) {
				actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "new-table"}, Text: "New table", Keys: []string{"a"}}))
			}
			if v.supportsCreateDatabase() {
				actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "create-database"}, Text: "New database", Keys: []string{"A"}}))
			}
			if v.supportsSchemas() {
				actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "create-schema"}, Text: "New schema"}))
			}
			switch {
			case kind == "database" && v.snapshot.Product == "MySQL":
				actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "drop-database"}, Text: "Drop database"}))
			case kind == "database" && v.supportsSchemas() && item.Name != v.snapshot.Database:
				actions = append(actions,
					compactButton(ui.Button{Common: ui.Common{Key: "rename-database"}, Text: "Rename database"}),
					compactButton(ui.Button{Common: ui.Common{Key: "drop-database"}, Text: "Drop database"}))
			case kind == "schema":
				actions = append(actions,
					compactButton(ui.Button{Common: ui.Common{Key: "rename-schema"}, Text: "Rename schema"}),
					compactButton(ui.Button{Common: ui.Common{Key: "drop-schema"}, Text: "Drop schema"}))
			}
		}
		if len(v.filter) > 0 {
			actions = append(actions, ui.Text{Spans: []ui.Span{{T: "Clear the filter to expand or collapse groups", S: "muted"}}})
		} else {
			label := "Collapse " + kind
			if v.schemaCollapsed(item) {
				label = "Expand " + kind
			}
			actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "toggle-schema-group"}, Text: label, Keys: []string{"enter"}}))
		}
	} else if inspectable(item) {
		if v.inspect != nil {
			actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "inspect-schema"}, Text: "Inspect", Keys: []string{"enter"}}))
		}
		if v.browse != nil {
			actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "browse-schema"}, Text: "Browse", Keys: []string{"B"}}))
		}
		if v.schemaEditing() && strings.EqualFold(item.Kind, "table") {
			actions = append(actions,
				compactButton(ui.Button{Common: ui.Common{Key: "add-column"}, Text: "Add column", Keys: []string{"a"}}),
				compactButton(ui.Button{Common: ui.Common{Key: "create-index"}, Text: "Index", Keys: []string{"n"}}),
				compactButton(ui.Button{Common: ui.Common{Key: "create-fk"}, Text: "Foreign key", Keys: []string{"N"}}),
				compactButton(ui.Button{Common: ui.Common{Key: "rename-table"}, Text: "Rename", Keys: []string{"m"}}),
				compactButton(ui.Button{Common: ui.Common{Key: "drop-table"}, Text: "Drop", Keys: []string{"d"}}))
		}
	}
	return actions
}

// compactButton keeps sidebar actions at the content density.
func compactButton(button ui.Button) ui.Button {
	button.Size = ui.SizeSM
	button.Variant = ui.ButtonQuiet
	return button
}

func (v *viewer) editorKey() string {
	if v.vimMode && v.vimInsert {
		return "editor-insert"
	}
	return "editor"
}

func (v *viewer) editorNodeID() string {
	if v.vimMode && v.vimInsert {
		return nativeEditorInsertID
	}
	return nativeEditorID
}

// workspacePane is the editor and its results, or the active browse view.
func (v *viewer) workspacePane(tabs ui.Tabs) tern.Element {
	pane := ui.Col{Common: ui.Common{Key: "workspace", Grow: 1}, Gap: ui.GapSM}
	head := tern.Nodes{paneTitle("Workspace", 2, v.inWorkspace())}
	if !v.narrow {
		head = append(head, ui.Text{Spans: []ui.Span{{T: "Ctrl+Enter runs · Tab cycles log → schema → workspace", S: "muted"}}})
	}
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: head,
	})
	pane.Children = append(pane.Children, tabs)
	switch {
	case v.browseView:
		pane.Children = append(pane.Children, v.browseContent())
		return pane
	case v.inspectOpen:
		pane.Children = append(pane.Children, v.structureView())
		return pane
	case v.scopeOpen:
		pane.Children = append(pane.Children, v.scopeDiagramView())
		return pane
	}
	lang := "sql"
	if strings.EqualFold(v.snapshot.EditorLabel, "command") {
		lang = "javascript"
	}
	cursor := len(utf16.Encode(v.draft[:v.cursor]))
	editor := ui.Editor{
		Common: ui.Common{Key: v.editorKey(), Role: "perk-editor", Tone: v.editorTone(), Min: &ui.Bounds{H: ui.Lines(4)}},
		Field: ui.Field{
			Text:        string(v.draft),
			Cursor:      &cursor,
			Placeholder: ui.T("Enter a query…"),
			Lang:        lang,
			Variant:     ui.InputField,
		},
		MaxLines: 4,
	}
	if v.vimMode {
		// A mode label turns native editing off: every key reaches the
		// program and the caret stays Tern's, so normal mode never types.
		// Insert mode switches to a fresh node without a mode label so Tern
		// keeps native editing, including selection replacement and IME
		// commit.
		if !v.vimInsert {
			editor.Mode = "normal"
		}
		// A click is how a pointer user starts typing.
		editor.Actions = &ui.Actions{Click: "vim-insert"}
	}
	if v.selecting && v.anchor != v.cursor {
		anchor := len(utf16.Encode(v.draft[:v.anchor]))
		editor.Anchor = &anchor
	}
	if _, suffix := v.completion(); suffix != "" {
		editor.Ghost = suffix
	}
	button := compactButton(ui.Button{Common: ui.Common{Key: "run"}, Text: "Run", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "enter"}})
	if v.cancel != nil {
		button.Text = "Cancel"
		button.Variant = ui.ButtonDanger
		button.Keys = []string{"ctrl", "c"}
	}
	actions := ui.Nodes(button,
		compactButton(ui.Button{Common: ui.Common{Key: "explain"}, Text: "Explain", Keys: []string{"alt", "e"}}),
		compactButton(ui.Button{Common: ui.Common{Key: "edit"}, Text: "Edit", Keys: []string{"ctrl", "e"}}),
		compactButton(ui.Button{Common: ui.Common{Key: "undo"}, Text: "Undo", Keys: []string{"ctrl", "z"}}),
		compactButton(ui.Button{Common: ui.Common{Key: "redo"}, Text: "Redo", Keys: []string{"ctrl", "y"}}),
		compactButton(ui.Button{Common: ui.Common{Key: "previous-query"}, Text: "Previous query", Keys: []string{"ctrl", "p"}}),
		compactButton(ui.Button{Common: ui.Common{Key: "next-query"}, Text: "Next query", Keys: []string{"ctrl", "n"}}))
	if v.results && !v.logView || v.browseView {
		actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "view-cell"}, Text: "View cell"}))
	}
	if v.snapshot.ExplainPlan != nil && !v.planActive() {
		actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "show-plan", Actions: &ui.Actions{Click: "exp-toggle"}}, Text: "Show plan"}))
	}
	pane.Children = append(pane.Children, editor)
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "actions"},
		Gap:      ui.GapSM,
		Wrap:     true,
		Children: actions,
	})
	if v.planActive() {
		pane.Children = append(pane.Children, v.explainPlanContent())
	} else if len(v.snapshot.Columns) > 0 || v.results {
		position := 0
		if len(v.snapshot.Rows) > 0 {
			position = min(v.resultRow+1, len(v.snapshot.Rows))
		}
		pane.Children = append(pane.Children, resultGrid(v.snapshot, v.resultRow, v.resultCol, 0, gridOptions{
			Scroll:   true,
			TopRow:   v.resultRow,
			TopCol:   v.resultCol,
			PageCols: v.gridColumns(),
			Hint:     "Enter: detail · arrows: move · PgUp/PgDn",
			Status:   fmt.Sprintf("%d/%d rows · %d/%d cols", position, len(v.snapshot.Rows), min(v.resultCol+1, len(v.snapshot.Columns)), len(v.snapshot.Columns)),
		}))
	} else {
		pane.Children = append(pane.Children, ui.Table{
			Common: ui.Common{Key: "results", Grow: 1},
			Cols:   []ui.Column{{ID: "results", Head: ui.T("Results"), Grow: 1}},
			Empty:  ui.T("Run a query to see rows"),
		})
	}
	pane.Children = append(pane.Children, v.workspaceStatus())
	return pane
}

// editorTone mirrors the TUI editor's validity border: success for a valid
// statement, error for an invalid one, neutral while empty.
func (v *viewer) editorTone() ui.Tone {
	statement := strings.TrimSpace(string(v.draft))
	if statement == "" {
		return ""
	}
	if sharedsql.ValidateStatement(statement) != nil {
		return ui.ToneError
	}
	return ui.ToneSuccess
}

// completionSpan returns the word before the caret that an inline completion
// may replace. An empty or non-word prefix yields no span.
func (v *viewer) completionSpan() (int, string) {
	if v.focus != 0 || v.selecting || v.cursor <= 0 || v.cursor > len(v.draft) || v.vimMode && !v.vimInsert {
		return v.cursor, ""
	}
	start := v.cursor
	for start > 0 && completionRune(v.draft[start-1]) {
		start--
	}
	return start, string(v.draft[start:v.cursor])
}

func completionRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

var completionKeywords = []string{
	"SELECT", "FROM", "WHERE", "GROUP BY", "ORDER BY", "HAVING", "LIMIT", "OFFSET",
	"JOIN", "LEFT JOIN", "RIGHT JOIN", "INNER JOIN", "OUTER JOIN", "ON", "AS",
	"INSERT", "INTO", "VALUES", "UPDATE", "SET", "DELETE", "CREATE", "ALTER",
	"DROP", "TABLE", "VIEW", "INDEX", "PRIMARY KEY", "FOREIGN KEY", "REFERENCES",
	"DISTINCT", "COUNT", "SUM", "AVG", "MIN", "MAX", "CASE", "WHEN", "THEN",
	"ELSE", "END", "AND", "OR", "NOT", "NULL", "IS NULL", "LIKE", "IN", "EXISTS",
	"UNION", "UNION ALL", "WITH", "EXPLAIN", "PRAGMA", "BEGIN", "COMMIT", "ROLLBACK",
}

// completionCandidates lists inline completion candidates, strongest first:
// inspected columns, schema objects, result columns, language words, history
// words, then SQL keywords.
func (v *viewer) completionCandidates() []string {
	var candidates []string
	seen := make(map[string]struct{})
	add := func(word string) {
		word = strings.TrimSpace(word)
		if word == "" {
			return
		}
		key := strings.ToLower(word)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, word)
	}
	for _, column := range v.inspection.Columns {
		add(column.Name)
	}
	for _, item := range v.snapshot.Schema {
		add(item.Name)
	}
	for _, column := range v.snapshot.Columns {
		add(column)
	}
	for _, word := range v.snapshot.CompletionWords {
		add(word)
	}
	for _, statement := range v.snapshot.History {
		for _, word := range strings.FieldsFunc(statement, func(r rune) bool { return !completionRune(r) }) {
			add(word)
		}
	}
	for _, keyword := range completionKeywords {
		add(keyword)
	}
	return candidates
}

// completion returns the full candidate the inline ghost offers and the text
// appended by accepting it.
func (v *viewer) completion() (candidate, suffix string) {
	_, prefix := v.completionSpan()
	if prefix == "" {
		return "", ""
	}
	lower := strings.ToLower(prefix)
	typed := len([]rune(prefix))
	for _, candidate := range v.completionCandidates() {
		runes := []rune(candidate)
		if len(runes) > typed && strings.HasPrefix(strings.ToLower(candidate), lower) {
			return candidate, string(runes[typed:])
		}
	}
	return "", ""
}

// acceptCompletion replaces the typed prefix with the candidate.
func (v *viewer) acceptCompletion() bool {
	candidate, _ := v.completion()
	if candidate == "" {
		return false
	}
	start, prefix := v.completionSpan()
	typed := len([]rune(prefix))
	candidateRunes := []rune(candidate)
	if typed > len(candidateRunes) || !strings.EqualFold(string(candidateRunes[:typed]), prefix) {
		return false
	}
	inserted := []rune(candidate)
	next := append(append(append([]rune(nil), v.draft[:start]...), inserted...), v.draft[v.cursor:]...)
	v.recordUndo(start, v.cursor, len(inserted))
	v.draft, v.cursor = next, start+len(inserted)
	v.selecting = false
	return true
}

// detailCellValue resolves the untruncated value behind a grid cell, the
// way the TUI cell viewer does: a known NULL keeps the word NULL.
func detailCellValue(snapshot Snapshot, row, col int) string {
	if row >= 0 && row < len(snapshot.RawRows) && col >= 0 && col < len(snapshot.RawRows[row]) {
		if cell := snapshot.RawRows[row][col]; cell != nil {
			return *cell
		}
		return "NULL"
	}
	return resultCell(snapshot, row, col)
}

// openCellDetail opens the full-value overlay for the selected grid cell.
// openTextDetail shows a read-only text overlay with a Copy button.
func (v *viewer) openTextDetail(heading, title, value string) {
	v.cellDetail = &cellDetail{heading: heading, title: title, value: value}
	v.focus = 6
}

// openDefinitionDetail shows the stored SQL source of a schema object.
func (v *viewer) openDefinitionDetail(item SchemaItem) bool {
	if strings.TrimSpace(item.Definition) == "" {
		return false
	}
	v.openTextDetail("Definition", item.Kind+" "+item.Name, item.Definition)
	return true
}

// resultSetTSV encodes the visible result grid (or browse page) as TSV for
// copying through the shared read-only detail overlay.
func (v *viewer) resultSetTSV() (title, value string, ok bool) {
	columns, rows := v.snapshot.Columns, v.snapshot.RawRows
	if v.browseView {
		columns = v.browseColumns
		rows = v.browseSnapshot.RawRows
	}
	if len(columns) == 0 || len(rows) == 0 {
		return "", "", false
	}
	var builder strings.Builder
	builder.WriteString(strings.Join(columns, "\t"))
	builder.WriteByte('\n')
	for _, row := range rows {
		for i, cell := range row {
			if i > 0 {
				builder.WriteByte('\t')
			}
			if cell == nil {
				continue
			}
			value := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(*cell)
			builder.WriteString(value)
		}
		builder.WriteByte('\n')
	}
	return strings.Join(columns, ", "), builder.String(), true
}

func (v *viewer) openCellDetail() bool {
	if v.browseView {
		if v.browseRow < 0 || v.browseRow >= len(v.browseSnapshot.Rows) || v.browseCol < 0 || v.browseCol >= len(v.browseColumns) {
			return false
		}
		v.cellDetail = &cellDetail{
			title: fmt.Sprintf("%s · row %d · %s", v.browseItem.Name, v.browseOffset+v.browseRow+1, v.browseColumns[v.browseCol]),
			value: detailCellValue(v.browseSnapshot, v.browseRow, v.browseCol),
		}
		v.focus = 6
		return true
	}
	if v.results && !v.logView {
		if v.resultRow < 0 || v.resultRow >= len(v.snapshot.Rows) || v.resultCol < 0 || v.resultCol >= len(v.snapshot.Columns) {
			return false
		}
		v.cellDetail = &cellDetail{
			title: fmt.Sprintf("row %d · %s", v.resultRow+1, v.snapshot.Columns[v.resultCol]),
			value: detailCellValue(v.snapshot, v.resultRow, v.resultCol),
		}
		v.focus = 6
		return true
	}
	return false
}

// openLogDetail opens the query-log detail sheet for the selected entry.
func (v *viewer) openLogDetail() bool {
	if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) {
		entry := v.snapshot.QueryLog[v.logRow]
		v.logDetail = &entry
		v.focus = 12
		return true
	}
	return false
}

func (v *viewer) closeDetails() bool {
	if v.cellDetail == nil && v.logDetail == nil {
		return false
	}
	v.cellDetail, v.logDetail = nil, nil
	v.focus = 2
	return true
}

// startExternalEditor hands the draft to $EDITOR through Tern's own external
// command block. Tern waits for the block to close, then the event loop reads
// the file back. The app stays live while the editor is open.
func (v *viewer) startExternalEditor() bool {
	if v.externalEditor != nil {
		v.message = "External editor is already open"
		return true
	}
	file, err := os.CreateTemp("", "perk-workbench-tern-*.sql")
	if err != nil {
		v.message = "Opening editor: " + err.Error()
		return true
	}
	path := file.Name()
	if _, err := file.WriteString(string(v.draft)); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		v.message = "Opening editor: " + err.Error()
		return true
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		v.message = "Opening editor: " + err.Error()
		return true
	}
	name, args := "tern", []string{"open", "--wait", path}
	if _, lookErr := exec.LookPath(name); lookErr != nil {
		editor := strings.Fields(strings.TrimSpace(os.Getenv("EDITOR")))
		if len(editor) == 0 {
			_ = os.Remove(path)
			v.message = "External editor unavailable: tern is not on PATH"
			return true
		}
		name, args = editor[0], append(editor[1:], path)
	}
	done := make(chan externalEditResult, 1)
	v.externalEditor = done
	v.message = "Editing in external editor…"
	go func() {
		defer os.Remove(path)
		command := exec.Command(name, args...)
		if runErr := command.Run(); runErr != nil {
			done <- externalEditResult{err: runErr}
			return
		}
		data, readErr := os.ReadFile(path)
		done <- externalEditResult{value: string(data), err: readErr}
	}()
	return true
}

// workspaceStatus is the query pane's status line: the completion hint on
// the left, the last result summary on the right, as the TUI shows it.
func (v *viewer) workspaceStatus() ui.Row {
	left := []ui.Span{}
	if statement := strings.TrimSpace(string(v.draft)); statement != "" {
		if err := sharedsql.ValidateStatement(statement); err != nil {
			left = append(left, ui.Span{T: "Invalid statement: " + err.Error(), S: "error"})
		}
	}
	if len(left) == 0 && len(v.editorLanguageCommands()) > 0 {
		left = append(left, ui.Span{T: "Tab complete", S: "muted"})
	}
	status := v.snapshot.ResultsStatus
	if pending := v.databaseSwitchStatus(); pending != "" {
		status = pending
	} else if v.message != "" {
		status = v.message
	}
	return ui.Row{
		Common:   ui.Common{Key: "status"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: tern.Nodes{ui.Text{Spans: left}, ui.Text{Spans: []ui.Span{{T: status, S: "muted"}}}},
	}
}

// editorLanguageCommands reports whether the active language advertises a
// command catalog (the TUI's completion hint condition).
func (v *viewer) editorLanguageCommands() []string {
	if strings.EqualFold(v.snapshot.EditorLabel, "command") {
		return []string{"command"}
	}
	return nil
}

// queryLogPane pins the query log under the workspace, as the TUI does.
func (v *viewer) queryLogPane() tern.Element {
	pane := ui.Col{Common: ui.Common{Key: "query-log"}, Gap: ui.GapSM}
	entries := v.snapshot.QueryLog
	size := v.logPageSize()
	pages := 1
	if len(entries) > 0 {
		pages = (len(entries) + size - 1) / size
	}
	actions := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Wrap: true}
	if v.logRow >= 0 && v.logRow < len(entries) {
		entry := entries[v.logRow]
		actions.Children = append(actions.Children,
			compactButton(ui.Button{Common: ui.Common{Key: logActionKey("detail", v.logGeneration, v.logRow)}, Text: "Detail", Keys: []string{"enter"}}))
		if entry.Replayable {
			actions.Children = append(actions.Children,
				compactButton(ui.Button{Common: ui.Common{Key: logActionKey("load", v.logGeneration, v.logRow)}, Text: "Load", Keys: []string{"l"}}),
				compactButton(ui.Button{Common: ui.Common{Key: logActionKey("explain", v.logGeneration, v.logRow)}, Text: "Explain", Keys: []string{"e"}}))
			if entry.DirectReplay {
				actions.Children = append(actions.Children, compactButton(ui.Button{Common: ui.Common{Key: logActionKey("replay", v.logGeneration, v.logRow)}, Text: "Run"}))
			}
		}
	}
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: tern.Nodes{paneTitle("Query Log", 3, v.inQueryLog()), actions},
	})
	table := queryLogTable(entries, v.logRow, size, v.logGeneration)
	table.Grow = 1
	pane.Children = append(pane.Children, table)
	pageActions := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Children: tern.Nodes{ui.Text{Spans: []ui.Span{{T: "n/p page", S: "muted"}}}}}
	if pages > 1 {
		pageActions.Children = append(pageActions.Children,
			compactButton(ui.Button{Common: ui.Common{Key: "prevpage"}, Text: "Prev"}),
			compactButton(ui.Button{Common: ui.Common{Key: "nextpage"}, Text: "Next"}))
	}
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "status"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Children: tern.Nodes{pageActions, ui.Text{Spans: []ui.Span{{T: v.logSummary(pages), S: "muted"}}}},
	})
	return pane
}

// logSummary renders the query log's right-hand status: page and duration
// range, matching the TUI's summary line.
func (v *viewer) logSummary(pages int) string {
	size := v.logPageSize()
	entries := v.snapshot.QueryLog
	page := 1
	if len(entries) > 0 {
		page = min(max(v.logRow, 0)/size+1, pages)
	}
	summary := fmt.Sprintf("page %d/%d", page, pages)
	if len(entries) == 0 {
		return summary
	}
	fastest, slowest := time.Duration(0), time.Duration(0)
	for i, entry := range entries {
		duration, err := time.ParseDuration(entry.Duration)
		if err != nil {
			continue
		}
		if i == 0 || duration < fastest {
			fastest = duration
		}
		if duration > slowest {
			slowest = duration
		}
	}
	return fmt.Sprintf("%s · fastest %s · slowest %s", summary, fastest.Round(time.Microsecond), slowest.Round(time.Microsecond))
}

// queryLogTable renders the current log page as the TUI's table: time,
// status, statement, duration and message. Selecting a row drives the
// pane's load, explain and replay actions.
func queryLogTable(entries []QueryLogEntry, selected, size int, generation uint64) ui.Table {
	table := ui.Table{
		Common:     ui.Common{Key: "list"},
		Selectable: true,
		Empty:      ui.T("No query log entries"),
		Cols: []ui.Column{
			{ID: "time", Head: ui.T("Time"), Mono: true, Priority: 1},
			{ID: "status", Head: ui.T("Status"), Priority: 4},
			{ID: "statement", Head: ui.T("Statement"), Mono: true, Grow: 1, Priority: 5},
			{ID: "duration", Head: ui.T("Duration"), Mono: true, Priority: 3},
			{ID: "message", Head: ui.T("Message"), Grow: 1, Priority: 2},
		},
	}
	if len(entries) == 0 {
		return table
	}
	start := max(selected, 0) / size * size
	for i := start; i < min(start+size, len(entries)); i++ {
		entry := entries[i]
		id := nativeQueryLogListID + "." + logActionKey("item", generation, i)
		status := normalizedQueryLogStatus(entry.Status)
		tone := ui.ToneSuccess
		switch status {
		case "failed":
			tone = ui.ToneError
		case "canceled":
			tone = ui.ToneWarning
		}
		timeTitle := entry.DateTime
		if timeTitle == "" {
			timeTitle = entry.Time
		}
		messageTitle := entry.Message
		if entry.Hint != "" {
			messageTitle += "\nHint: " + entry.Hint
		}
		if entry.SuggestedStatement != "" {
			messageTitle += "\nTry: " + entry.SuggestedStatement
		}
		table.Rows = append(table.Rows, ui.TableRow{
			ID: id,
			Cells: map[string]ui.Cell{
				"time":      ui.TextCell{Text: ui.T(entry.Time), Title: timeTitle},
				"status":    ui.TextCell{Text: ui.T(status), Dot: tone},
				"statement": ui.TextCell{Text: ui.T(entry.Statement), Title: entry.Statement},
				"duration":  ui.TextCell{Text: ui.T(entry.Duration)},
				"message":   ui.TextCell{Text: ui.T(entry.Message), Title: messageTitle},
			},
		})
	}
	if selected >= start && selected < min(start+size, len(entries)) {
		table.Selected = nativeQueryLogListID + "." + logActionKey("item", generation, selected)
	}
	return table
}

// normalizedQueryLogStatus fills the default success status for legacy
// entries stored before successful actions recorded one.
func normalizedQueryLogStatus(status string) string {
	if status == "" {
		return "success"
	}
	return status
}

// workspaceLayer holds the active modal: a destructive-query confirmation,
// an open browse write, an assistant write approval, or the explain picker.
func (v *viewer) workspaceLayer() tern.Element {
	var overlay tern.Element
	switch {
	case v.quitDialog:
		overlay = v.quitDialogOverlay()
	case v.databaseSwitch.confirming:
		overlay = v.databaseSwitchConfirmOverlay()
	case v.notificationsOpen:
		overlay = v.notificationsOverlay()
	case v.settingsOpen:
		overlay = v.settingsOverlay()
	case v.helpOpen:
		overlay = v.helpOverlay()
	case v.paletteOpen:
		overlay = v.paletteOverlay()
	case v.document != nil && v.document.confirming:
		overlay = v.documentConfirmOverlay()
	case v.document != nil:
		overlay = v.documentOverlay()
	case v.aiSettings != nil:
		overlay = v.aiSettingsOverlay()
	case v.completionOpen:
		overlay = v.completionOverlay()
	case v.dataForm != nil:
		overlay = v.dataFormOverlay()
	case v.schemaChoice != nil:
		overlay = v.schemaChoiceOverlay()
	case v.schemaForm != nil && v.schemaForm.confirming:
		overlay = v.schemaConfirmOverlay()
	case v.schemaForm != nil:
		overlay = v.schemaFormOverlay()
	case v.cellDetail != nil:
		overlay = v.cellDetailOverlay()
	case v.logDetail != nil:
		overlay = v.logDetailOverlay()
	case v.confirm != "":
		overlay = v.queryConfirmOverlay()
	case v.browseWrite != nil && v.browseWrite.Confirming:
		overlay = v.browseConfirmOverlay()
	case v.cellEditOpen():
		overlay = v.browseCellEditOverlay()
	case v.snapshot.Chat.Approval != nil && !v.chatApprovalHandled:
		overlay = v.chatConfirmOverlay()
	case v.chatResumeOpen:
		overlay = v.chatResumeOverlay()
	case len(v.explainChoices) > 0:
		overlay = v.explainOverlay()
	}
	if overlay == nil {
		return nil
	}
	return ui.Col{Children: tern.Nodes{overlay}}
}

// paletteCommand is one native command palette entry.
type paletteCommand struct {
	label, detail, action string
}

// paletteCommands lists the actions the native shell can run without the
// TUI's command registry. Unsupported settings are not advertised.
func (v *viewer) paletteCommands() []paletteCommand {
	commands := []paletteCommand{
		{"Run query", "Ctrl+Enter", "run"},
		{"Explain query", "pick a flavor", "explain"},
		{"Edit in external editor", "Ctrl+E", "edit"},
		{"Schema filter", "/", "schema-filter"},
		{"Query log", "3", "query-log"},
		{"Notifications", "", "notifications"},
		{"Session & settings", "", "settings"},
		{"AI setup", "provider", "ai-setup"},
		{"Focus schema", "1", "focus-schema"},
		{"Focus workspace", "2", "focus-workspace"},
		{"Focus query log", "3", "focus-log"},
		{"Toggle fullscreen", "f", "fullscreen"},
		{"View cell", "Enter on results", "view-cell"},
		{"Query log detail", "Enter on log", "log-detail"},
		{"Commands & help", "F1", "help"},
	}
	if v.inspect != nil {
		commands = append(commands, paletteCommand{"Inspect structure", "selected object", "inspect"})
	}
	if item, ok := v.selectedSchemaItem(); ok && strings.TrimSpace(item.Definition) != "" {
		commands = append(commands, paletteCommand{"Show definition", item.Kind, "schema-definition"})
	}
	if v.snapshot.Lineage != nil {
		if item, ok := v.selectedSchemaItem(); ok && strings.EqualFold(item.Kind, "table") {
			commands = append(commands, paletteCommand{"Column lineage", item.Name, "schema-lineage"})
		}
	}
	if len(v.snapshot.Columns) > 0 && len(v.snapshot.Rows) > 0 {
		commands = append(commands, paletteCommand{"Copy result set", "TSV", "copy-resultset"})
	}
	if v.snapshot.DataAction != nil {
		if !v.browseView && len(v.snapshot.Columns) > 0 && len(v.snapshot.Rows) > 0 {
			commands = append(commands, paletteCommand{"Export query result to file", "csv/tsv/json", "data-export"})
		}
		if item, ok := v.selectedSchemaItem(); ok && (strings.EqualFold(item.Kind, "table") || strings.EqualFold(item.Kind, "collection")) && !v.snapshot.ReadOnly {
			commands = append(commands, paletteCommand{"Import data from file", item.Name, "data-import"})
		}
		commands = append(commands,
			paletteCommand{"Run SQL file", ".sql", "data-run-sql"},
			paletteCommand{"Schema diff", "profile name", "data-schema-diff"})
	}
	if item, ok := v.selectedSchemaItem(); ok && v.schemaEditing() {
		kind := strings.ToLower(item.Kind)
		switch {
		case kind == "database" || kind == "schema":
			if v.schemaCanCreateTable(item) {
				commands = append(commands, paletteCommand{"New table", "CREATE TABLE", "new-table"})
			}
			if v.supportsCreateDatabase() {
				commands = append(commands, paletteCommand{"New database", "CREATE DATABASE", "create-database"})
			}
			if v.supportsSchemas() {
				commands = append(commands, paletteCommand{"New schema", "CREATE SCHEMA", "create-schema"})
			}
			if kind == "database" && v.supportsSchemas() && item.Name != v.snapshot.Database {
				commands = append(commands,
					paletteCommand{"Rename database", "ALTER DATABASE", "rename-database"},
					paletteCommand{"Drop database", "DROP DATABASE", "drop-database"})
			} else if kind == "database" && v.snapshot.Product == "MySQL" {
				commands = append(commands, paletteCommand{"Drop database", "DROP DATABASE", "drop-database"})
			}
			if kind == "schema" && v.supportsSchemas() {
				commands = append(commands,
					paletteCommand{"Rename schema", "ALTER SCHEMA", "rename-schema"},
					paletteCommand{"Drop schema", "DROP SCHEMA", "drop-schema"})
			}
		case kind == "table":
			commands = append(commands,
				paletteCommand{"Add column", "ALTER TABLE", "add-column"},
				paletteCommand{"Edit column", "select a column", "edit-column"},
				paletteCommand{"Drop column", "select a column", "drop-column"},
				paletteCommand{"Create index", "selected table", "create-index"},
				paletteCommand{"Edit index", "select an index", "edit-index"},
				paletteCommand{"Drop index", "select an index", "drop-index"},
				paletteCommand{"Create foreign key", "selected table", "create-fk"},
				paletteCommand{"Edit foreign key", "select a key", "edit-fk"},
				paletteCommand{"Drop foreign key", "select a key", "drop-fk"},
				paletteCommand{"Rename table", "selected table", "rename-table"},
				paletteCommand{"Drop table", "selected table", "drop-table"})
		}
	}
	if v.browse != nil {
		commands = append(commands, paletteCommand{"Browse table", "selected object", "browse"})
	}
	if v.snapshot.ScopeDiagram != nil {
		commands = append(commands, paletteCommand{"Open diagram", "selected scope", "diagram"})
	}
	if v.snapshot.TableDiagram != nil && v.inspectOpen {
		switch v.inspectSection {
		case SchemaIndexes:
			commands = append(commands, paletteCommand{"Toggle index diagram", "selected table", "toggle-index-diagram"})
		case SchemaForeignKeys:
			commands = append(commands, paletteCommand{"Toggle relationship diagram", "selected table", "toggle-relationship-diagram"})
		}
		if v.tableDiagramActive() {
			commands = append(commands,
				paletteCommand{"Diagram depth +", "selected table", "diagram-depth-up"},
				paletteCommand{"Diagram depth -", "selected table", "diagram-depth-down"})
		}
	}
	if v.snapshot.Connection != nil && v.snapshot.ConnectionRequest != nil {
		commands = append(commands, paletteCommand{"Connections", "Ctrl+O", "connections"})
	}
	if v.snapshot.Plugin != nil && v.snapshot.PluginRequest != nil {
		commands = append(commands, paletteCommand{"Plugins", "Ctrl+Shift+P", "plugins"})
	}
	if v.browseView && v.documentCapability() != nil && v.documentCapability().Text && !v.snapshot.ReadOnly {
		commands = append(commands, paletteCommand{"New document", "whole document", "document-insert"})
		if v.browseRow >= 0 && v.browseRow < len(v.browseSnapshot.DocumentIDs) && len(v.browseSnapshot.DocumentIDs[v.browseRow].Data) > 0 {
			commands = append(commands, paletteCommand{"Edit document", "whole document", "document-edit"})
			if v.browseSnapshot.DocumentWrite != nil {
				commands = append(commands, paletteCommand{"Delete document", "whole document", "document-delete"})
			}
		}
	}
	if v.snapshot.Chat.Enabled {
		commands = append(commands,
			paletteCommand{"Assistant", "4", "assistant"},
			paletteCommand{"Fullscreen assistant", "f when focused", "chat-fullscreen"})
	}
	if v.snapshot.Quit != nil {
		commands = append(commands, paletteCommand{"Quit Perk Workbench", "app.quit", "quit"})
	}
	commands = append(commands,
		paletteCommand{"Cancel query", "Ctrl+C", "cancel"},
		paletteCommand{"Complete at caret", "Ctrl+Space", "complete"},
		paletteCommand{"Previous query", "Ctrl+P", "history-prev"},
		paletteCommand{"Next query", "Ctrl+N", "history-next"},
		paletteCommand{"Next tab", "Shift+L", "tab-next"},
		paletteCommand{"Previous tab", "Shift+H", "tab-prev"})
	if len(v.snapshot.Rows) > 0 {
		commands = append(commands, paletteCommand{"View cell", "Enter on results", "view-cell"})
	}
	if v.browseView {
		commands = append(commands, paletteCommand{"Browse filter", "/", "browse-filter"})
		commands = append(commands, paletteCommand{"Sort column", "s", "browse-sort"})
		commands = append(commands, paletteCommand{"Next page", "Ctrl+PageDown", "browse-next"})
		commands = append(commands, paletteCommand{"Previous page", "Ctrl+PageUp", "browse-prev"})
		if v.snapshot.BrowseWrite != nil && !v.snapshot.ReadOnly && v.browseWrite == nil {
			commands = append(commands,
				paletteCommand{"Insert row", "a", "browse-insert"},
				paletteCommand{"Edit cell", "i", "browse-edit-cell"},
				paletteCommand{"Edit row", "e", "browse-edit-row"},
				paletteCommand{"Delete row", "d", "browse-delete"})
		}
		if v.documentCapability() != nil && v.documentCapability().Text && !v.snapshot.ReadOnly {
			commands = append(commands,
				paletteCommand{"Insert document", "whole document", "browse-document-insert"},
				paletteCommand{"Edit document", "whole document", "browse-document-edit"})
			if v.browseSnapshot.DocumentWrite != nil && v.browseRow >= 0 && v.browseRow < len(v.browseSnapshot.DocumentIDs) && len(v.browseSnapshot.DocumentIDs[v.browseRow].Data) > 0 {
				commands = append(commands, paletteCommand{"Delete document", "whole document", "browse-document-delete"})
			}
		}
	}
	if len(v.snapshot.QueryLog) > 0 {
		commands = append(commands,
			paletteCommand{"Query log detail", "Enter", "log-detail"},
			paletteCommand{"Load statement", "l", "log-load"},
			paletteCommand{"Explain statement", "e", "log-explain"})
	}
	if v.snapshot.Chat.Enabled {
		commands = append(commands,
			paletteCommand{"New conversation", "", "chat-new"},
			paletteCommand{"Apply AI SQL", "Ctrl+A", "chat-apply"},
			paletteCommand{"Cancel assistant", "Ctrl+C", "chat-cancel"},
			paletteCommand{"Clear chats", "Ctrl+L", "chat-clear"},
			paletteCommand{"Delete chat", "Ctrl+D", "chat-delete"})
	}
	return commands
}

func (v *viewer) filteredPaletteCommands() []paletteCommand {
	query := strings.ToLower(strings.TrimSpace(string(v.paletteQuery)))
	all := v.paletteCommands()
	if query == "" {
		return all
	}
	matches := make([]paletteCommand, 0, len(all))
	for _, command := range all {
		if strings.Contains(strings.ToLower(command.label), query) {
			matches = append(matches, command)
		}
	}
	return matches
}

// navigationFocus reports whether the focused pane is a navigation surface
// (not a text field), where single-letter shortcuts are safe. The editor in
// Vim normal mode is a navigation surface too: plain keys are commands, not
// text, so pane switches such as 1/2/3/4 must still reach the shortcut router.
func (v *viewer) navigationFocus() bool {
	if v.focus == 0 && v.vimMode && !v.vimInsert {
		return true
	}
	switch v.focus {
	case 1, 2, 3, 9:
		return true
	}
	return false
}

// focusPane moves keyboard focus to a numbered pane and clears the view
// flags owned by the pane being left, so keys keep routing to the focused
// pane rather than the previously focused results grid or query log.
func (v *viewer) focusPane(pane int) {
	v.focus = pane
	if pane != 2 {
		v.browseView = false
	}
	v.results = pane == 2 && !v.browseView
	v.logView = pane == 3
	v.vimInsert = false
}

func (v *viewer) paneFocus(pane int) {
	switch pane {
	case 1, 2, 3:
		v.focusPane(pane)
		if v.narrow {
			switch pane {
			case 1:
				v.narrowPane = narrowPaneDatabases
			case 2:
				v.narrowPane = narrowPaneWorkspace
			case 3:
				v.narrowPane = narrowPaneQueryLog
			}
		}
	case 4:
		if v.chatDockVisible() {
			v.openChat()
		}
	}
}

func (v *viewer) toggleFullscreen() {
	if v.chatFocused() {
		v.toggleChatFullscreen()
		return
	}
	if v.narrow {
		return
	}
	current := 2
	switch v.focus {
	case 1:
		current = 1
	case 3:
		current = 3
	}
	if v.fullscreen == current {
		v.fullscreen = 0
	} else {
		v.fullscreen = current
	}
}

// cycleTab moves to the next or previous workspace tab.
func (v *viewer) cycleTab(ctx context.Context, delta int) bool {
	tabs := v.viewTabs()
	if len(tabs.Items) == 0 {
		return false
	}
	index := slices.IndexFunc(tabs.Items, func(tab ui.Tab) bool { return tab.ID == tabs.Active })
	if index < 0 {
		index = 0
	}
	next := (index + delta + len(tabs.Items)) % len(tabs.Items)
	return v.selectWorkspaceTab(ctx, tabs.Items[next].ID)
}

func (v *viewer) openPalette() bool {
	v.paletteOpen, v.paletteQuery, v.paletteCursor, v.paletteIndex = true, nil, 0, 0
	v.helpOpen, v.cellDetail, v.logDetail = false, nil, nil
	return true
}

// paletteOverlay renders the native command palette: a filter field and the
// matching commands, with Enter running the selected one.
func (v *viewer) paletteOverlay() tern.Element {
	commands := v.filteredPaletteCommands()
	v.paletteIndex = min(max(v.paletteIndex, 0), max(0, len(commands)-1))
	cursor := len(utf16.Encode(v.paletteQuery))
	body := tern.Nodes{ui.Input{
		Common: ui.Common{Key: "query", Aria: "Command palette filter"},
		Field:  ui.Field{Text: string(v.paletteQuery), Cursor: &cursor, Placeholder: ui.T("Type a command…"), Variant: ui.InputWell},
		Icon:   ui.IconSearch,
		Clear:  true,
	}}
	if len(commands) == 0 {
		body = append(body, ui.Text{Spans: []ui.Span{{T: "No matching commands", S: "muted"}}})
	}
	// The overlay clips its content, so render only the window around the
	// selection; otherwise j/k moves focus to an off-screen row.
	start, end := scrollWindow(v.paletteIndex, len(commands), paletteVisibleRows)
	for i := start; i < end; i++ {
		command := commands[i]
		variant := ui.ButtonQuiet
		if i == v.paletteIndex {
			variant = ui.ButtonPrimary
		}
		body = append(body, ui.Button{
			Common:  ui.Common{Key: "item-" + strconv.Itoa(i), Grow: 1},
			Text:    command.label,
			Variant: variant,
			Keys:    []string{command.detail},
		})
	}
	return ui.Overlay{
		Common:   ui.Common{Key: "command-palette"},
		Modal:    true,
		Size:     ui.SizeSM,
		Icon:     ui.IconKeyboard,
		Head:     ui.T("Commands"),
		Foot:     ui.Row{Common: ui.Common{Key: "foot"}, Justify: ui.JustifyEnd, Children: tern.Nodes{ui.Button{Common: ui.Common{Key: "close"}, Text: "Close", Variant: ui.ButtonQuiet, Keys: []string{"escape"}}}},
		Children: body,
	}
}

// selectedSchemaItem returns the sidebar's effective selection.
func (v *viewer) selectedSchemaItem() (SchemaItem, bool) {
	i := v.selectedSchema()
	if i < 0 || i >= len(v.snapshot.Schema) {
		return SchemaItem{}, false
	}
	return v.snapshot.Schema[i], true
}

// openSchemaForm starts one native schema mutation form for the selected
// object.
func (v *viewer) openSchemaForm(kind string) bool {
	item, ok := v.selectedSchemaItem()
	if !ok {
		v.message = "Select a schema object first"
		return false
	}
	form := &schemaForm{kind: kind, table: item, previous: item.Name}
	switch kind {
	case "create-table":
		if !v.schemaCanCreateTable(item) {
			return false
		}
		form.title, form.fields = "New table", []schemaField{{"name", "Table name", "name"}}
	case "rename-table":
		form.title, form.fields = "Rename table", []schemaField{{"name", "New name", "new_name"}}
	case "drop-table":
		form.title = "Drop table"
	case "create-database":
		form.title, form.fields, form.previous = "New database", []schemaField{{"name", "Database name", "database"}}, ""
	case "rename-database":
		if !v.supportsSchemas() || strings.EqualFold(item.Kind, "database") && item.Name == v.snapshot.Database {
			return false
		}
		form.title, form.fields = "Rename database", []schemaField{{"name", "New name", "new_name"}}
	case "drop-database":
		if strings.EqualFold(item.Kind, "database") && item.Name == v.snapshot.Database {
			return false
		}
		form.title = "Drop database"
	case "create-schema":
		if !v.supportsSchemas() {
			return false
		}
		form.title, form.fields = "New schema", []schemaField{{"name", "Schema name", "schema"}}
	case "rename-schema":
		if !v.supportsSchemas() {
			return false
		}
		form.title, form.fields = "Rename schema", []schemaField{{"name", "New name", "new_name"}}
	case "drop-schema":
		if !v.supportsSchemas() {
			return false
		}
		form.title = "Drop schema"
	case "add-column":
		form.title, form.fields = "Add column", []schemaField{{"name", "Column", "name"}, {"type", "Type", "TEXT"}, {"default", "Default", "NULL"}, {"attributes", "Attributes", ""}}
		form.values = []string{"", "TEXT", "", ""}
		form.nullable = true
	case "create-index":
		form.title, form.fields = "Create index", []schemaField{{"name", "Index name", "idx_name"}, {"columns", "Columns (comma separated)", "column"}}
		form.indexKind = "normal"
	case "create-fk":
		form.title, form.fields = "Create foreign key", []schemaField{
			{"columns", "Columns (comma separated)", "column"},
			{"reference", "Referenced table", "table"},
			{"reference_columns", "Referenced columns (comma separated)", "column"},
			{"on_delete", "On delete", "NO ACTION"},
			{"on_update", "On update", "NO ACTION"},
		}
		form.values = []string{"", "", "", "NO ACTION", "NO ACTION"}
	default:
		return false
	}
	if len(form.values) != len(form.fields) {
		form.values = make([]string, len(form.fields))
	}
	v.schemaForm, v.paletteOpen = form, false
	return true
}

// quoteQualified quotes each dotted part of name with the product's quote.
func quoteQualified(quote func(string) string, name string) string {
	parts := strings.Split(name, ".")
	for i, part := range parts {
		parts[i] = quote(strings.TrimSpace(part))
	}
	return strings.Join(parts, ".")
}

// documentCapability returns the browse object's whole-document surface.
func (v *viewer) documentCapability() *sharedsql.DocumentWriteCapability {
	return v.browseSnapshot.Document
}

// openDocumentInsert starts a new document editor.
func (v *viewer) openDocumentInsert() bool {
	capability := v.documentCapability()
	if capability == nil || !capability.Text || v.snapshot.ReadOnly {
		return false
	}
	initial := ""
	if capability.Format == sharedsql.DocumentFormatMongoExtendedJSON {
		initial = "{}"
	}
	v.document = &documentEditorState{mode: "insert", item: v.browseItem, text: []rune(initial), cursor: len([]rune(initial))}
	v.focus = 14
	return true
}

// openDocumentEdit loads the selected row's complete document asynchronously.
func (v *viewer) openDocumentDelete() bool {
	capability := v.documentCapability()
	if capability == nil || v.snapshot.ReadOnly || v.browseSnapshot.DocumentWrite == nil {
		return false
	}
	row := v.browseRow
	if row < 0 || row >= len(v.browseSnapshot.DocumentIDs) {
		return false
	}
	identity := v.browseSnapshot.DocumentIDs[row]
	if identity.Format == "" && len(identity.Data) == 0 {
		return false
	}
	v.document = &documentEditorState{mode: "delete", item: v.browseItem, identity: identity, confirming: true}
	v.focus = 2
	return true
}

func (v *viewer) openDocumentEdit(ctx context.Context) bool {
	capability := v.documentCapability()
	if capability == nil || !capability.Text || v.snapshot.ReadOnly || v.browseSnapshot.DocumentRead == nil {
		return false
	}
	row := v.browseRow
	if row < 0 || row >= len(v.browseSnapshot.DocumentIDs) {
		v.message = "Document identity unavailable"
		return false
	}
	identity := v.browseSnapshot.DocumentIDs[row]
	if identity.Format == "" || len(identity.Data) == 0 {
		v.message = "Document identity unavailable"
		return false
	}
	v.document = &documentEditorState{mode: "edit", item: v.browseItem, identity: identity, loading: true}
	v.focus = 14
	done := make(chan documentReadResult, 1)
	v.documentReadDone = done
	read := v.browseSnapshot.DocumentRead
	item := v.browseItem
	go func() {
		payload, err := read(ctx, item, identity)
		done <- documentReadResult{payload: payload, err: err}
	}()
	return true
}

// documentWriteRequest builds the insert or replace request for the open
// editor.
func (v *viewer) documentWriteRequest() (sharedsql.DocumentWriteRequest, error) {
	state := v.document
	capability := v.documentCapability()
	if state == nil || capability == nil || !capability.Text {
		return sharedsql.DocumentWriteRequest{}, errors.New("document editing is unavailable")
	}
	if v.browseSnapshot.DocumentWrite == nil {
		return sharedsql.DocumentWriteRequest{}, errors.New("document writing is unavailable")
	}
	if state.mode == "delete" {
		identity := state.identity
		return sharedsql.DocumentWriteRequest{Operation: sharedsql.DocumentWriteDelete, Collection: state.item.Name, ID: &identity}, nil
	}
	payload := sharedsql.DocumentPayload{Format: capability.Format, Data: []byte(string(state.text))}
	if capability.Format == sharedsql.DocumentFormatMongoExtendedJSON {
		if !json.Valid(payload.Data) {
			return sharedsql.DocumentWriteRequest{}, errors.New("document is not valid JSON")
		}
	}
	operation := sharedsql.DocumentWriteInsert
	if state.mode == "edit" {
		operation = sharedsql.DocumentWriteReplace
	} else if state.mode == "delete" {
		operation = sharedsql.DocumentWriteDelete
	}
	return sharedsql.DocumentWriteRequest{Operation: operation, Collection: state.item.Name, ID: &state.identity, Document: &payload}, nil
}

func (v *viewer) requestDocumentSave() {
	state := v.document
	if state == nil || state.loading || state.saving {
		return
	}
	if _, err := v.documentWriteRequest(); err != nil {
		state.err = err.Error()
		return
	}
	state.confirming = true
}

func (v *viewer) runDocumentSave(ctx context.Context) {
	state := v.document
	if state == nil || state.saving {
		return
	}
	request, err := v.documentWriteRequest()
	if err != nil {
		state.err, state.confirming = err.Error(), false
		return
	}
	write := v.browseSnapshot.DocumentWrite
	done := make(chan documentWriteResult, 1)
	v.documentWriteDone = done
	state.confirming, state.saving, state.err = false, true, ""
	go func() {
		result, writeErr := write(ctx, request)
		done <- documentWriteResult{result: result, err: writeErr}
	}()
}

func (v *viewer) finishDocumentRead(result documentReadResult) {
	state := v.document
	if state == nil {
		return
	}
	v.documentReadDone = nil
	state.loading = false
	if result.err != nil {
		state.err = result.err.Error()
		return
	}
	state.text, state.cursor = []rune(string(result.payload.Data)), len([]rune(string(result.payload.Data)))
}

func (v *viewer) finishDocumentWrite(ctx context.Context, result documentWriteResult) {
	state := v.document
	if state == nil {
		return
	}
	v.documentWriteDone = nil
	state.saving = false
	if result.err != nil {
		state.err = result.err.Error()
		return
	}
	mode := state.mode
	v.document = nil
	v.focus = 2
	if mode == "delete" {
		v.message = "Document deleted"
	} else {
		v.message = "Document saved"
	}
	if v.browseView && v.browse != nil {
		v.loadBrowse(ctx, v.browseOffset)
	}
}

// documentOverlay renders the whole-document editor.
func (v *viewer) documentOverlay() tern.Element {
	state := v.document
	body := tern.Nodes{}
	if state.loading {
		body = append(body, ui.Text{Text: "Loading document…"})
	} else {
		cursor := len(utf16.Encode(state.text[:min(state.cursor, len(state.text))]))
		body = append(body, ui.Editor{
			Common:   ui.Common{Key: "text", Tone: boolTone(state.err != "", ui.ToneError), Min: &ui.Bounds{H: ui.Lines(12)}},
			Field:    ui.Field{Text: string(state.text), Cursor: &cursor, Lang: "json", Variant: ui.InputWell},
			MaxLines: 18,
		})
	}
	if state.err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: state.err, S: "error"}}})
	}
	save := ui.Button{Common: ui.Common{Key: "save"}, Text: "Save document", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "enter"}, Disabled: disabledUnless(!state.loading && !state.saving)}
	cancel := ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}}
	return ui.Overlay{
		Common:   ui.Common{Key: "document-editor"},
		Modal:    true,
		Size:     ui.SizeLG,
		Icon:     ui.IconFile,
		Head:     ui.T("Document"),
		Meta:     ui.T(state.item.Name + " · " + state.mode),
		Foot:     ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{cancel, save}},
		Children: body,
	}
}

func (v *viewer) documentConfirmOverlay() tern.Element {
	request, err := v.documentWriteRequest()
	if err != nil {
		return nil
	}
	if request.Operation == sharedsql.DocumentWriteDelete {
		preview := ""
		if request.ID != nil {
			preview = string(request.ID.Data)
		}
		return confirmSpec{
			Key:         "document-confirm",
			Title:       "Delete document?",
			Meta:        v.document.item.Name,
			Icon:        ui.IconWarn,
			Body:        []tern.Element{confirmJSON(preview)},
			AcceptLabel: "Delete",
			Danger:      true,
			AcceptKey:   "enter",
			Size:        ui.SizeMD,
		}.overlay()
	}
	preview := string(request.Document.Data)
	if len([]rune(preview)) > 2000 {
		preview = string([]rune(preview)[:2000]) + "…"
	}
	return confirmSpec{
		Key:         "document-confirm",
		Title:       "Save document?",
		Meta:        v.document.item.Name,
		Icon:        ui.IconPen,
		Body:        []tern.Element{confirmJSON(preview)},
		AcceptLabel: "Save",
		AcceptKey:   "ctrl+enter",
		Size:        ui.SizeMD,
	}.overlay()
}

// documentKey applies caret and text input to the open document editor.
func (v *viewer) documentKey(ctx context.Context, e tern.Key) bool {
	state := v.document
	if state == nil {
		return false
	}
	if state.confirming {
		switch {
		case e.Is("escape"), e.Is("n"):
			if state.mode == "delete" {
				v.document = nil
				v.focus = 2
			} else {
				state.confirming = false
			}
		case e.Is("enter"), e.Is("ctrl+enter"), e.Is("y"):
			v.runDocumentSave(ctx)
		}
		return true
	}
	if state.loading || state.saving {
		if e.Is("escape") && !state.saving {
			v.document, v.documentReadDone = nil, nil
			v.focus = 2
		}
		return true
	}
	if e.Is("escape") {
		v.document = nil
		v.focus = 2
		return true
	}
	if e.Is("ctrl+enter") {
		v.requestDocumentSave()
		return true
	}
	text := state.text
	cursor := min(max(state.cursor, 0), len(text))
	switch {
	case e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
		insert := []rune(e.Text)
		text = append(append(append([]rune(nil), text[:cursor]...), insert...), text[cursor:]...)
		cursor += len(insert)
	case e.Is("enter"):
		text = append(append(append([]rune(nil), text[:cursor]...), '\n'), text[cursor:]...)
		cursor++
	case e.Is("backspace") && cursor > 0:
		text = append(text[:cursor-1], text[cursor:]...)
		cursor--
	case e.Is("delete") && cursor < len(text):
		text = append(text[:cursor], text[cursor+1:]...)
	case e.Is("left"):
		cursor--
	case e.Is("right"):
		cursor++
	case e.Is("up"), e.Is("down"):
		return false
	case e.Is("home"):
		cursor = 0
	case e.Is("end"):
		cursor = len(text)
	default:
		return false
	}
	state.text, state.cursor, state.err = text, max(0, min(len(text), cursor)), ""
	return true
}

func (v *viewer) documentEdit(e *tern.Edit) bool {
	state := v.document
	if state == nil || state.loading || state.saving || state.confirming || e.ID != "layer.document-editor.text" {
		return false
	}
	text := state.text
	if e.Len != len(utf16.Encode(text)) {
		return false
	}
	from, ok := runeOffset(text, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(text, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), text[:from]...), []rune(e.Text)...), text[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	state.text, state.cursor, state.err = next, cursor, ""
	return true
}

// boolTone returns tone when on, else the neutral tone.
func boolTone(on bool, tone ui.Tone) ui.Tone {
	if on {
		return tone
	}
	return ""
}

// schemaFormOverlay renders the schema mutation form.
func (v *viewer) schemaFormOverlay() tern.Element {
	form := v.schemaForm
	body := tern.Nodes{}
	if kind := strings.ToLower(form.table.Kind); form.kind != "create-table" && form.kind != "create-database" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: kind + " ", S: "muted"}, {T: form.table.Name, S: "strong"}}})
	}
	destructive := schemaFormDestructive(form.kind)
	if destructive {
		body = append(body, ui.Text{Spans: []ui.Span{{T: "This action cannot be undone.", S: "warning"}}})
	}
	for i, field := range form.fields {
		cursor := len([]rune(form.values[i]))
		body = append(body, ui.Text{Spans: []ui.Span{{T: field.label, S: "muted"}}}, ui.Input{
			Common: ui.Common{Key: "field-" + strconv.Itoa(i), Aria: field.label},
			Field:  ui.Field{Text: form.values[i], Cursor: &cursor, Placeholder: ui.T(field.placeholder), Variant: ui.InputField},
		})
	}
	if form.kind == "add-column" || form.kind == "alter-column" {
		body = append(body, ui.Switch{Common: ui.Common{Key: "nullable"}, On: form.nullable, Label: "Nullable", Variant: ui.SwitchCompact})
	}
	if form.kind == "create-index" || form.kind == "replace-index" {
		body = append(body, ui.Tabs{Common: ui.Common{Key: "index-kind"}, Variant: ui.TabsSegmented, Active: form.indexKind, Items: []ui.Tab{{ID: "normal", Label: ui.T("Normal")}, {ID: "unique", Label: ui.T("Unique")}, {ID: "primary", Label: ui.T("Primary")}}})
	}
	if form.err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: form.err, S: "error"}}})
	}
	label, variant := "Run", ui.ButtonPrimary
	if destructive {
		label, variant = "Drop…", ui.ButtonDanger
	}
	foot := ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{
		ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		ui.Button{Common: ui.Common{Key: "run"}, Text: label, Variant: variant, Keys: []string{"enter"}},
	}}
	return ui.Overlay{
		Common:   ui.Common{Key: "schema-form"},
		Modal:    true,
		Size:     ui.SizeSM,
		Icon:     ui.IconPen,
		Head:     ui.T(form.title),
		Meta:     ui.T(form.table.Name),
		Foot:     foot,
		Children: body,
	}
}

// schemaConfirmOverlay asks before a destructive schema change.
func (v *viewer) schemaConfirmOverlay() tern.Element {
	plan, err := v.schemaFormPlan()
	if err != nil {
		return nil
	}
	return confirmSpec{
		Key:         "schema-confirm",
		Title:       "Run destructive schema change?",
		Meta:        v.schemaForm.table.Name,
		Icon:        ui.IconWarn,
		Body:        []tern.Element{confirmSQL(plan.display)},
		AcceptLabel: "Run",
		Danger:      true,
		AcceptKey:   "enter",
		Size:        ui.SizeMD,
	}.overlay()
}

// schemaFormKey applies one key to the open schema form.
func (v *viewer) schemaFormKey(ctx context.Context, query queryFunc, e tern.Key) bool {
	form := v.schemaForm
	if form == nil {
		return false
	}
	if form.confirming {
		switch {
		case e.Is("escape"), e.Is("n"):
			form.confirming = false
		case e.Is("enter"), e.Is("y"):
			v.runSchemaStatement(ctx, query)
		}
		return true
	}
	controls := len(form.fields) + 2
	if e.Is("tab") || e.Is("shift+tab") {
		if e.Is("shift+tab") {
			form.focus = (form.focus + controls - 1) % controls
		} else {
			form.focus = (form.focus + 1) % controls
		}
		if form.focus < len(form.fields) {
			form.cursor = len([]rune(form.values[form.focus]))
		}
		return true
	}
	if e.Is("escape") {
		v.schemaForm = nil
		v.focus, v.results = 1, false
		return true
	}
	if e.Is("enter") {
		v.requestSchemaRun(ctx, query)
		return true
	}
	if form.focus >= len(form.fields) {
		return false
	}
	value := []rune(form.values[form.focus])
	cursor := min(max(form.cursor, 0), len(value))
	switch {
	case e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
		insert := []rune(e.Text)
		value = append(append(append([]rune(nil), value[:cursor]...), insert...), value[cursor:]...)
		cursor += len(insert)
	case e.Is("backspace") && cursor > 0:
		value = append(value[:cursor-1], value[cursor:]...)
		cursor--
	case e.Is("delete") && cursor < len(value):
		value = append(value[:cursor], value[cursor+1:]...)
	case e.Is("left"):
		cursor--
	case e.Is("right"):
		cursor++
	case e.Is("home"):
		cursor = 0
	case e.Is("end"):
		cursor = len(value)
	default:
		return false
	}
	form.values[form.focus], form.cursor = string(value), max(0, min(len(value), cursor))
	form.err = ""
	return true
}

// schemaFormEdit applies one native edit to a form field.
func (v *viewer) schemaFormEdit(e *tern.Edit) bool {
	form := v.schemaForm
	if form == nil || form.confirming {
		return false
	}
	index, ok := strings.CutPrefix(e.ID, "layer.schema-form.field-")
	if !ok {
		return false
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 || i >= len(form.fields) {
		return false
	}
	text := []rune(form.values[i])
	if e.Len != len(utf16.Encode(text)) {
		return false
	}
	from, ok := runeOffset(text, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(text, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), text[:from]...), []rune(e.Text)...), text[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	form.values[i], form.focus, form.cursor, form.err = string(next), i, cursor, ""
	return true
}

// quitDialogDisconnectAvailable reports whether the session has a live
// database connection to close. The connection screen can be open before
// connecting, where Disconnect would have nothing to do.
func (v *viewer) quitDialogDisconnectAvailable() bool {
	s := v.snapshot.Connection
	return s == nil || !s.Open || s.Connected
}

// quitDialogOverlay asks whether to disconnect, quit, or stay. The dialog
// takes focus while it is open, so its single-key answers never reach a text
// field behind it.
func (v *viewer) quitDialogOverlay() tern.Element {
	disconnect := v.quitDialogDisconnectAvailable()
	buttons := tern.Nodes{ui.Button{Common: ui.Common{Key: "quit"}, Text: "Quit", Variant: ui.ButtonDanger, Keys: []string{"q"}}}
	detail := "Quit ends the session."
	if disconnect {
		buttons = append(buttons, ui.Button{Common: ui.Common{Key: "disconnect"}, Text: "Disconnect", Variant: ui.ButtonQuiet, Keys: []string{"d"}})
		detail = "Quit ends the session; Disconnect closes the connection and keeps the session open."
	}
	buttons = append(buttons, ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"c"}})
	foot := ui.Row{
		Common:   ui.Common{Key: "foot"},
		Gap:      ui.GapSM,
		Justify:  ui.JustifyEnd,
		Children: buttons,
	}
	return ui.Overlay{
		Common:   ui.Common{Key: "quit-dialog"},
		Modal:    true,
		Size:     ui.SizeSM,
		Icon:     ui.IconWarn,
		Head:     ui.T("Quit Perk Workbench?"),
		Foot:     foot,
		Children: tern.Nodes{ui.Text{Spans: []ui.Span{{T: detail, S: "muted"}}}},
	}
}

// settingsOverlay shows session facts; native appearance and keybindings
// belong to Tern, not the workbench config.
func (v *viewer) settingsOverlay() tern.Element {
	rows := tern.Nodes{}
	add := func(label, value string) {
		rows = append(rows, ui.Row{Common: ui.Common{Grow: 1}, Justify: ui.JustifyBetween, Align: ui.AlignCenter, Children: tern.Nodes{
			ui.Text{Spans: []ui.Span{{T: label, S: "muted"}}},
			ui.Text{Spans: []ui.Span{{T: value, S: "strong"}}},
		}})
	}
	product := strings.TrimSpace(v.snapshot.Product + " " + v.snapshot.Version)
	if product == "" {
		product = "not connected"
	}
	add("Database", product)
	if v.snapshot.ReadOnly {
		add("Session", "read-only")
	} else {
		add("Session", "read-write")
	}
	add("Editor", v.snapshot.EditorLabel)
	add("Schema objects", strconv.Itoa(len(v.snapshot.Schema)))
	add("Query log", strconv.Itoa(len(v.snapshot.QueryLog)))
	add("Notifications", strconv.Itoa(len(v.snapshot.Notifications)))
	add("Appearance", "Tern native theme")
	add("Keybindings", "Tern native + workbench keys")
	return ui.Overlay{
		Common:   ui.Common{Key: "settings"},
		Modal:    true,
		Size:     ui.SizeMD,
		Icon:     ui.IconGear,
		Head:     ui.T("Session & settings"),
		Foot:     ui.Row{Common: ui.Common{Key: "foot"}, Justify: ui.JustifyEnd, Children: tern.Nodes{ui.Button{Common: ui.Common{Key: "close"}, Text: "Close", Variant: ui.ButtonQuiet, Keys: []string{"escape"}}}},
		Children: rows,
	}
}

// helpOverlay is the native keyboard reference and session facts.
func (v *viewer) helpOverlay() tern.Element {
	var lines []string
	if v.snapshot.Connection != nil && v.snapshot.Connection.Open {
		lines = []string{
			"↑/↓ or j/k   move profile",
			"Enter        connect profile",
			"e            edit profile",
			"n            new profile",
			"/ filter",
			"Ctrl+Enter connect",
			"Ctrl+S       save profile",
			"Ctrl+T       test connection",
			"Tab          switch pane or control",
			"Esc          clear, cancel or go back",
			"F1           close help",
		}
	} else {
		lines = []string{
			"Tab / Shift+Tab   move focus; from editor: log → schema → workspace",
			"Alt+1/2/3/4       focus schema / workspace / log / assistant",
			"Alt+H / Alt+L     previous / next workspace tab",
			"Ctrl+O            Connections",
			"Ctrl+Enter / F5   run query",
			"Ctrl+C            cancel query",
			"Ctrl+E            external editor",
			"Alt+E             explain query",
			"Ctrl+P / Ctrl+N   previous / next query",
			"/                 filter schema",
			"Enter             inspect object, open cell or log detail",
			"Ctrl+K            command palette",
			"Ctrl+Space        complete at caret",
			"f                 fullscreen pane",
			"Ctrl+Q            quit or disconnect",
			"F1                this help",
		}
		if v.vimMode {
			lines = append(lines,
				"i / Esc           insert / normal mode",
				"h j k l 0 $ w b   move the caret",
				"x                 delete the character at the caret",
			)
		}
	}
	body := tern.Nodes{}
	for _, line := range lines {
		body = append(body, ui.Text{Text: line})
	}
	if v.snapshot.Product != "" {
		version := strings.TrimSpace(v.snapshot.Product + " " + v.snapshot.Version)
		body = append(body, ui.Text{Spans: []ui.Span{{T: version, S: "muted"}}})
	}
	return ui.Overlay{
		Common:   ui.Common{Key: "help"},
		Modal:    true,
		Size:     ui.SizeMD,
		Icon:     ui.IconInfo,
		Head:     ui.T("Keyboard & help"),
		Foot:     ui.Row{Common: ui.Common{Key: "foot"}, Justify: ui.JustifyEnd, Children: tern.Nodes{ui.Button{Common: ui.Common{Key: "close"}, Text: "Close", Variant: ui.ButtonQuiet, Keys: []string{"escape"}}}},
		Children: body,
	}
}

// runPaletteAction executes one native palette command.
func (v *viewer) runPaletteAction(ctx context.Context, query queryFunc, action string) (bool, bool) {
	before := v.selectedSchema()
	switch action {
	case "run":
		v.start(ctx, query, false)
	case "explain":
		v.openExplain(v.explainEditorStatement())
	case "edit":
		v.startExternalEditor()
	case "schema-filter":
		v.focus, v.results, v.logView = 4, false, false
		if v.vimMode {
			v.vimInsert = true
		}
	case "query-log":
		v.focus, v.logView = 3, true
	case "notifications":
		v.openNotifications(false)
	case "assistant":
		v.openChat()
	case "chat-fullscreen":
		v.toggleChatFullscreen()
	case "help":
		v.helpOpen = true
	case "settings":
		v.settingsOpen = true
	case "ai-setup":
		v.openAISettings()
	case "focus-schema":
		v.paneFocus(1)
	case "focus-workspace":
		v.paneFocus(2)
	case "focus-log":
		v.paneFocus(3)
	case "fullscreen":
		v.toggleFullscreen()
	case "view-cell":
		v.openCellDetail()
	case "schema-definition":
		if item, ok := v.selectedSchemaItem(); ok {
			v.openDefinitionDetail(item)
		}
	case "schema-lineage":
		if item, ok := v.selectedSchemaItem(); ok && v.snapshot.Lineage != nil {
			text, err := v.snapshot.Lineage(item)
			if err != nil {
				v.message = err.Error()
			} else {
				v.openTextDetail("Lineage", item.Name, text)
			}
		}
	case "copy-resultset":
		if title, value, ok := v.resultSetTSV(); ok {
			v.openTextDetail("Result set (TSV)", title, value)
		}
	case "data-export":
		v.openDataForm("export")
	case "data-import":
		v.openDataForm("import")
	case "data-run-sql":
		v.openDataForm("run-sql")
	case "data-schema-diff":
		v.openDataForm("schema-diff")
	case "log-detail":
		v.openLogDetail()
	case "log-load":
		v.loadLogQuery()
	case "log-explain":
		if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) && v.snapshot.QueryLog[v.logRow].Replayable {
			v.openExplain(v.snapshot.QueryLog[v.logRow].Statement)
		}
	case "cancel":
		if v.cancel != nil {
			v.cancel()
			v.cancelling = true
			v.message = "Cancelling query…"
		}
	case "complete":
		v.openCompletion()
	case "history-prev":
		v.historyMove(true)
	case "history-next":
		v.historyMove(false)
	case "tab-next":
		v.cycleTab(ctx, 1)
	case "tab-prev":
		v.cycleTab(ctx, -1)
	case "browse-filter":
		if v.browseView && len(v.browseColumns) > 0 {
			v.browseFilterOpen, v.focus = true, 5
		}
	case "browse-sort":
		v.sortBrowse(ctx)
	case "browse-next":
		v.moveBrowsePage(ctx, true)
	case "browse-prev":
		v.moveBrowsePage(ctx, false)
	case "browse-insert":
		v.openBrowseInsert()
	case "browse-edit-cell":
		v.openBrowseEdit()
	case "browse-edit-row":
		v.openBrowseRowEdit()
	case "browse-delete":
		v.openBrowseDelete()
	case "browse-document-insert":
		v.openDocumentInsert()
	case "browse-document-edit":
		v.openDocumentEdit(ctx)
	case "browse-document-delete":
		v.openDocumentDelete()
	case "chat-new":
		v.chatAction(ctx, "main.chat.new")
	case "chat-apply":
		v.chatAction(ctx, "main.chat.apply-sql")
	case "chat-cancel":
		v.chatAction(ctx, "main.chat.cancel")
	case "chat-clear":
		v.chatAction(ctx, "main.chat.clear")
	case "chat-delete":
		v.chatAction(ctx, "main.chat.delete")
	case "inspect":
		if before >= 0 {
			v.startInspect(ctx)
		}
	case "browse":
		if before >= 0 {
			v.startBrowse(ctx)
		}
	case "diagram":
		v.startScopeDiagram(ctx)
	case "toggle-index-diagram":
		if v.inspectSection == SchemaIndexes {
			v.indexDiagram = !v.indexDiagram
			if v.indexDiagram {
				v.relationshipDiagram = false
			}
		}
	case "toggle-relationship-diagram":
		if v.inspectSection == SchemaForeignKeys {
			v.relationshipDiagram = !v.relationshipDiagram
			if v.relationshipDiagram {
				v.indexDiagram = false
			}
		}
	case "diagram-depth-up":
		v.diagramDepth = min(max(v.diagramDepth, 1)+1, schema.MaxDiagramDepth)
	case "diagram-depth-down":
		v.diagramDepth = max(max(v.diagramDepth, 1)-1, 1)
	case "connections":
		v.connectionSend(ctx, "open", "", false)
	case "plugins":
		v.pluginSend(ctx, "open", "", "", false)
	case "new-table":
		v.openSchemaForm("create-table")
	case "rename-table":
		v.openSchemaForm("rename-table")
	case "drop-table":
		v.openSchemaForm("drop-table")
	case "add-column":
		v.openSchemaForm("add-column")
	case "edit-column":
		v.openSchemaChoice(ctx, choiceEditColumn)
	case "drop-column":
		v.openSchemaChoice(ctx, choiceDropColumn)
	case "create-index":
		v.openSchemaForm("create-index")
	case "edit-index":
		v.openSchemaChoice(ctx, choiceEditIndex)
	case "drop-index":
		v.openSchemaChoice(ctx, choiceDropIndex)
	case "create-fk":
		v.openSchemaForm("create-fk")
	case "edit-fk":
		v.openSchemaChoice(ctx, choiceEditFK)
	case "drop-fk":
		v.openSchemaChoice(ctx, choiceDropFK)
	case "create-database":
		v.openSchemaForm("create-database")
	case "rename-database":
		v.openSchemaForm("rename-database")
	case "drop-database":
		v.openSchemaForm("drop-database")
	case "create-schema":
		v.openSchemaForm("create-schema")
	case "rename-schema":
		v.openSchemaForm("rename-schema")
	case "drop-schema":
		v.openSchemaForm("drop-schema")
	case "document-insert":
		v.openDocumentInsert()
	case "document-edit":
		v.openDocumentEdit(ctx)
	case "document-delete":
		v.openDocumentDelete()
	case "quit":
		if v.snapshot.Quit != nil {
			v.quitDialog = true
		}
	default:
		return false, false
	}
	v.paletteOpen = false
	return true, false
}

// cellDetailOverlay shows a result cell's full value with a copy control.
func (v *viewer) cellDetailOverlay() tern.Element {
	d := v.cellDetail
	heading := d.heading
	if heading == "" {
		heading = "Cell value"
	}
	value := ui.Editor{
		Common:   ui.Common{Key: "value"},
		Field:    ui.Field{Text: d.value, Readonly: true, Variant: ui.InputWell, Buttons: []ui.FieldButton{{Act: "copy", Text: "Copy", Icon: ui.IconCopy, Title: "Copy value"}}},
		MaxLines: 12,
	}
	foot := ui.Row{
		Common:  ui.Common{Key: "foot"},
		Justify: ui.JustifyEnd,
		Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "close"}, Text: "Close", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		},
	}
	return ui.Overlay{
		Common:   ui.Common{Key: "cell-detail"},
		Modal:    true,
		Size:     ui.SizeMD,
		Icon:     ui.IconFile,
		Head:     ui.T(heading),
		Meta:     ui.T(d.title),
		Foot:     foot,
		Children: tern.Nodes{value},
	}
}

// logDetailOverlay renders the query-log detail sheet the TUI's Enter opens.
func (v *viewer) logDetailOverlay() tern.Element {
	entry := *v.logDetail
	status := normalizedQueryLogStatus(entry.Status)
	statement := ui.Editor{
		Common:   ui.Common{Key: "statement"},
		Field:    ui.Field{Text: entry.Statement, Readonly: true, Variant: ui.InputWell, Buttons: []ui.FieldButton{{Act: "copy", Text: "Copy", Icon: ui.IconCopy, Title: "Copy statement"}}},
		MaxLines: 8,
	}
	body := tern.Nodes{
		ui.Row{Justify: ui.JustifyBetween, Children: tern.Nodes{
			ui.Text{Spans: []ui.Span{{T: entry.DateTime, S: "muted"}}},
			ui.Text{Spans: []ui.Span{{T: status + " · " + entry.Duration, S: "muted"}}},
		}},
		statement,
	}
	if entry.Message != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: entry.Message, S: "muted"}}})
	}
	if entry.Hint != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: "Hint: ", S: "strong"}, {T: entry.Hint, S: "muted"}}})
	}
	if entry.SuggestedStatement != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: "Try:", S: "strong"}}})
		body = append(body, v.confirmStatement(entry.SuggestedStatement))
	}
	actions := tern.Nodes{}
	if entry.Replayable {
		actions = append(actions, ui.Button{Common: ui.Common{Key: "load"}, Text: "Load"})
		actions = append(actions, ui.Button{Common: ui.Common{Key: "explain"}, Text: "Explain"})
	}
	if entry.DirectReplay {
		actions = append(actions, ui.Button{Common: ui.Common{Key: "run"}, Text: "Run", Variant: ui.ButtonPrimary})
	}
	actions = append(actions, ui.Button{Common: ui.Common{Key: "close"}, Text: "Close", Variant: ui.ButtonQuiet, Keys: []string{"escape"}})
	return ui.Overlay{
		Common:   ui.Common{Key: "log-detail"},
		Modal:    true,
		Size:     ui.SizeLG,
		Icon:     ui.IconList,
		Head:     ui.T("Query Log Detail"),
		Foot:     ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: actions},
		Children: body,
	}
}
func (v *viewer) queryConfirmOverlay() tern.Element {
	return confirmSpec{
		Key:         "query-confirm",
		Title:       "Run statement?",
		Icon:        ui.IconWarn,
		Body:        []tern.Element{ui.Text{Spans: []ui.Span{{T: "This statement may modify data.", S: "muted"}}}, v.confirmStatement(v.confirm)},
		AcceptLabel: "Run",
		Danger:      true,
		AcceptKey:   "ctrl+enter",
		Size:        ui.SizeMD,
	}.overlay()
}

// browseConfirmOverlay asks before writing the open browse row.
func (v *viewer) browseConfirmOverlay() tern.Element {
	state := v.browseWrite
	title, icon, accept := "Write row?", ui.IconPen, "Confirm write"
	switch state.Mode {
	case "insert":
		title, icon, accept = "Insert row?", ui.IconPlus, "Insert row"
	case "delete":
		title, icon, accept = "Delete row?", ui.IconTrash, "Delete row"
	}
	body := []tern.Element{confirmSQL(v.browseWritePreview())}
	if state.Err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: state.Err, S: "error"}}})
	}
	return confirmSpec{
		Key:         "browse-confirm",
		Title:       title,
		Meta:        v.browseItem.Name,
		Icon:        icon,
		Body:        body,
		AcceptLabel: accept,
		Danger:      state.Mode == "delete",
		AcceptKey:   "enter",
		Size:        ui.SizeMD,
	}.overlay()
}

// chatConfirmOverlay asks before the assistant executes a database write.
func (v *viewer) chatConfirmOverlay() tern.Element {
	approval := v.snapshot.Chat.Approval
	key := fmt.Sprintf("chat-confirm-%d", v.chatApprovalGeneration)
	return confirmSpec{
		Key:         key,
		Title:       "Approve database write?",
		Meta:        approval.Target,
		Icon:        ui.IconWarn,
		Body:        []tern.Element{v.confirmStatement(approval.Statement)},
		AcceptLabel: "Approve write",
		Danger:      true,
		Size:        ui.SizeMD,
	}.overlay()
}

// confirmStatement renders one query statement with the connection's grammar.
func (v *viewer) confirmStatement(text string) tern.Element {
	lang := "sql"
	if strings.EqualFold(v.snapshot.Product, "MongoDB") || strings.EqualFold(v.snapshot.EditorLabel, "Command") {
		lang = "js"
	}
	return confirmCodeLang(text, lang)
}

// explainOverlay is the native explain-flavor picker.
func (v *viewer) explainOverlay() tern.Element {
	options := tern.Nodes{v.confirmStatement(v.explainStatement)}
	for i, choice := range v.explainChoices {
		variant := ui.ButtonQuiet
		if i == v.explainChoice {
			variant = ui.ButtonPrimary
		}
		options = append(options, ui.Button{Common: ui.Common{Key: "option-" + strconv.Itoa(i), Title: choice.Description}, Text: choice.Label, Variant: variant})
	}
	foot := ui.Row{
		Common:  ui.Common{Key: "foot"},
		Justify: ui.JustifyEnd,
		Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		},
	}
	return ui.Overlay{
		Common:   ui.Common{Key: "explain-picker"},
		Modal:    true,
		Size:     ui.SizeMD,
		Icon:     ui.IconLightbulb,
		Head:     ui.T("Explain query with"),
		Foot:     foot,
		Children: options,
	}
}

// statusDock is the footer: one status line, the way the TUI keeps a
// single-line footer with the session facts and the global keys.
func (v *viewer) statusDock() tern.Nodes {
	dock := tern.Nodes{}
	switch {
	case v.confirm != "":
		dock = append(dock, ui.Text{Spans: []ui.Span{{T: "Ctrl+Enter run · Esc cancel", S: "muted"}}})
	case v.browseWrite != nil && v.browseWrite.Confirming:
		dock = append(dock, ui.Text{Spans: []ui.Span{{T: "Enter confirm · Esc cancel", S: "muted"}}})
	case len(v.explainChoices) > 0:
		dock = append(dock, ui.Text{Spans: []ui.Span{{T: "↑/↓ choose · Enter explain · Esc cancel", S: "muted"}}})
	}
	if popup := v.snapshot.NotificationPopup; popup != nil {
		_, tone, _ := notificationLevel(popup.Level)
		text, sub := popup.Title, popup.Description
		if text == "" || text == "Notification" {
			// Status entries carry a fixed generic title; their message is
			// the whole notification.
			text, sub = sub, ""
		}
		ttl := 5000.0
		dock = append(dock, ui.Toast{
			Common: ui.Common{Key: "notification-popup", Tone: tone, Actions: &ui.Actions{Click: "open-notification"}},
			Text:   text,
			Sub:    sub,
			TTL:    &ttl,
		})
	}
	left := []ui.Span{}
	if v.snapshot.ReadOnly {
		left = append(left, ui.Span{T: "READONLY", S: "warning strong"})
	}
	if v.snapshot.Product != "" {
		if len(left) > 0 {
			left = append(left, ui.Span{T: "  ·  ", S: "muted"})
		}
		left = append(left, ui.Span{T: strings.TrimSpace(v.snapshot.Product + " " + v.snapshot.Version), S: "muted"})
	}
	if len(left) == 0 {
		left = append(left, ui.Span{T: "Ready", S: "muted"})
	}
	right := []ui.Span{}
	if !v.narrow {
		right = append(right,
			ui.Span{T: "Ctrl+Enter", S: "key"}, ui.Span{T: " run  ", S: "muted"},
			ui.Span{T: "Ctrl+C", S: "key"}, ui.Span{T: " cancel  ", S: "muted"},
			ui.Span{T: "Tab", S: "key"}, ui.Span{T: " focus", S: "muted"})
		if v.planActive() && (v.focus == 2 || v.focus == 0 && v.vimMode && !v.vimInsert) {
			right = append(right,
				ui.Span{T: "  p", S: "key"}, ui.Span{T: " view  ", S: "muted"},
				ui.Span{T: "e", S: "key"}, ui.Span{T: " explain", S: "muted"})
		}
		if v.snapshot.Chat.Enabled {
			right = append(right, ui.Span{T: "  Ctrl+G", S: "key"}, ui.Span{T: " assistant", S: "muted"})
		}
	}
	leftNodes := tern.Nodes{}
	if v.vimMode {
		label, tone := "NORMAL", ui.ToneNeutral
		if v.vimInsert {
			label, tone = "INSERT", ui.ToneAccent
		}
		leftNodes = append(leftNodes, ui.Badge{
			Common: ui.Common{
				Key:     "vim-mode",
				Tone:    tone,
				Title:   "Vim mode: " + label + " (click to switch)",
				Actions: &ui.Actions{Click: "toggle-vim"},
			},
			Text: label,
		})
	}
	leftNodes = append(leftNodes, ui.Text{Spans: left})
	statusRow := tern.Nodes{ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Wrap: true, Children: leftNodes}}
	if len(right) > 0 {
		statusRow = append(statusRow, ui.Text{Spans: right})
	}
	dock = append(dock, ui.Row{
		Common:   ui.Common{Key: "status"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: statusRow,
	})
	return dock
}

func (v *viewer) schemaList() ui.List {
	namespaces := schemaNamespaces(v.snapshot.Schema)
	matches := v.schemaMatchesIn(namespaces)
	counts := v.schemaObjectCounts(namespaces)
	list := ui.List{CommonWithoutMax: ui.CommonWithoutMax{Key: "schema"}, Empty: ui.T("No schema items"), Max: ui.MaxFrac(0.8)}
	if len(v.filter) > 0 && len(v.snapshot.Schema) > 0 {
		list.Empty = ui.T("No matching schema items")
	}
	for _, i := range matches {
		list.Children = append(list.Children, v.schemaListItem(i, v.snapshot.Schema[i], namespaces, counts))
	}
	if len(matches) > 0 {
		list.Selected = nativeSchemaListID + ".item" + strconv.Itoa(v.selectedSchema())
	}
	return list
}

// schemaNamespaces indexes every schema by database so qualified table
// names (schema.table) can be split back into their schema and object
// names. Products with two levels (SQLite, MySQL, MongoDB) have no schema
// rows and leave every table name untouched.
func schemaNamespaces(items []SchemaItem) map[string]struct{} {
	namespaces := make(map[string]struct{})
	for _, item := range items {
		if strings.EqualFold(item.Kind, "schema") {
			namespaces[item.Database+"\x00"+item.Name] = struct{}{}
		}
	}
	return namespaces
}

// schemaObjectNamespace resolves the schema of a table, view or
// collection. It returns "" when the name is not schema-qualified or the
// prefix names no loaded schema.
func schemaObjectNamespace(item SchemaItem, namespaces map[string]struct{}) (namespace, name string) {
	name = item.Name
	if prefix, suffix, ok := strings.Cut(item.Name, "."); ok {
		if _, exists := namespaces[item.Database+"\x00"+prefix]; exists {
			return prefix, suffix
		}
	}
	return "", name
}

// schemaCountKey identifies one database or one schema inside a database.
type schemaCountKey struct{ database, schema string }

// schemaObjectCounts tallies the table, view and collection rows under
// each database and schema in one pass.
func (v *viewer) schemaObjectCounts(namespaces map[string]struct{}) map[schemaCountKey]int {
	counts := make(map[schemaCountKey]int)
	for _, item := range v.snapshot.Schema {
		switch strings.ToLower(item.Kind) {
		case "database", "schema":
			continue
		}
		database := schemaDatabase(item)
		counts[schemaCountKey{database: database}]++
		if namespace, _ := schemaObjectNamespace(item, namespaces); namespace != "" {
			counts[schemaCountKey{database: database, schema: namespace}]++
		}
	}
	return counts
}

// schemaGroupHasChildren reports whether a database or schema row has
// children to disclose: schema rows for PostgreSQL databases, or loaded
// objects below the group. Empty databases and schemas stay leaves.
func (v *viewer) schemaGroupHasChildren(group SchemaItem, counts map[schemaCountKey]int) bool {
	database := schemaDatabase(group)
	switch strings.ToLower(group.Kind) {
	case "database":
		for _, item := range v.snapshot.Schema {
			if strings.EqualFold(item.Kind, "schema") && item.Database == database {
				return true
			}
		}
		return counts[schemaCountKey{database: database}] > 0
	case "schema":
		return counts[schemaCountKey{database: database, schema: group.Name}] > 0
	}
	return false
}

// schemaGroupLabel draws a group row with a disclosure chevron while the
// list is unfiltered; filtering hides rows differently, so the chevron
// would promise a toggle the filter disables.
func (v *viewer) schemaGroupLabel(group SchemaItem, counts map[schemaCountKey]int) ui.Rich {
	spans := []ui.Span{}
	if len(v.filter) == 0 && v.schemaGroupHasChildren(group, counts) {
		glyph := "▾"
		if v.schemaCollapsed(group) {
			glyph = "▸"
		}
		spans = append(spans, ui.Span{T: glyph + " ", S: "muted"})
	}
	spans = append(spans, ui.Span{T: group.Name, S: "strong"})
	return ui.Spans(spans...)
}

// schemaListItem draws one schema object the way the TUI tree does: a
// bold database with its object count on the right, schemas nested under
// it with a folder icon, and objects under their database or schema as
// plain names with a kind icon. While filtering, the row keeps the
// database, schema and kind so duplicate names stay distinguishable.
func (v *viewer) schemaListItem(i int, item SchemaItem, namespaces map[string]struct{}, counts map[schemaCountKey]int) ui.Item {
	kind := strings.ToLower(item.Kind)
	row := ui.Item{Common: ui.Common{Key: "item" + strconv.Itoa(i), Role: "schema-" + kind}}
	namespace := ""
	switch kind {
	case "database":
		row.Icon = ui.IconDatabase
		row.Label = v.schemaGroupLabel(item, counts)
		if v.isNoncurrentPostgresDatabase(item) {
			row.Value = ui.T("unloaded")
		} else {
			row.Value = ui.T("(" + strconv.Itoa(counts[schemaCountKey{database: schemaDatabase(item)}]) + ")")
		}
	case "schema":
		row.Icon = ui.IconFolder
		row.Label = v.schemaGroupLabel(item, counts)
		row.Value = ui.T("(" + strconv.Itoa(counts[schemaCountKey{database: schemaDatabase(item), schema: item.Name}]) + ")")
	default:
		var name string
		namespace, name = schemaObjectNamespace(item, namespaces)
		if namespace != "" {
			row.Role = "schema-nested"
		}
		row.Label = ui.T(name)
		switch kind {
		case "table", "collection":
			row.Icon = ui.IconGrid
		case "view":
			row.Icon = ui.IconEye
		case "index":
			row.Icon = ui.IconKey
		default:
			row.Icon = ui.IconFile
		}
	}
	if len(v.filter) > 0 {
		detail := item.Kind
		if item.Database != "" {
			detail = item.Database + " · " + detail
		}
		if namespace != "" {
			detail = item.Database + " · " + namespace + " · " + item.Kind
		}
		row.Detail = ui.T(detail)
	}
	return row
}

// schemaObjectItem is the plain list row used outside the sidebar tree.
func schemaObjectItem(i int, item SchemaItem) ui.Item {
	detail := item.Kind
	if item.Database != "" {
		detail = item.Database
		if item.Kind != "" {
			detail += " · " + item.Kind
		}
	}
	return ui.Item{Common: ui.Common{Key: "item" + strconv.Itoa(i)}, Label: ui.T(item.Name), Detail: ui.T(detail)}
}

// schemaMatches returns source indexes so duplicate names remain distinct.
func (v *viewer) schemaMatches() []int {
	return v.schemaMatchesIn(schemaNamespaces(v.snapshot.Schema))
}

func (v *viewer) schemaMatchesIn(namespaces map[string]struct{}) []int {
	if len(v.filter) > 0 {
		targets := make([]string, len(v.snapshot.Schema))
		for i, item := range v.snapshot.Schema {
			name, namespace := item.Name, ""
			if strings.EqualFold(item.Kind, "schema") {
				namespace = item.Name
			} else if prefix, suffix := schemaObjectNamespace(item, namespaces); prefix != "" {
				namespace, name = prefix, suffix
			}
			targets[i] = (schema.Item{Name: name, Database: item.Database, Schema: namespace, Kind: item.Kind}).FilterValue()
		}
		ranks := schema.ListFilter(string(v.filter), targets)
		matches := make([]int, 0, len(ranks))
		for _, rank := range ranks {
			matches = append(matches, rank.Index)
		}
		return matches
	}
	var matches []int
	for i, item := range v.snapshot.Schema {
		kind := strings.ToLower(item.Kind)
		if kind != "database" {
			if v.collapsedDatabases[item.Database] {
				continue
			}
			if kind != "schema" {
				if namespace, _ := schemaObjectNamespace(item, namespaces); namespace != "" && v.collapsedSchemas[item.Database+"\x00"+namespace] {
					continue
				}
			}
		}
		matches = append(matches, i)
	}
	return matches
}

func schemaDatabase(item SchemaItem) string {
	if item.Database != "" {
		return item.Database
	}
	return item.Name
}

func (v *viewer) schemaCollapsed(item SchemaItem) bool {
	if strings.EqualFold(item.Kind, "database") {
		return v.collapsedDatabases[schemaDatabase(item)]
	}
	return v.collapsedSchemas[item.Database+"\x00"+item.Name]
}

func (v *viewer) toggleSchemaGroup() bool {
	if len(v.filter) > 0 {
		return false
	}
	i := v.selectedSchema()
	if i < 0 {
		return false
	}
	item := v.snapshot.Schema[i]
	switch strings.ToLower(item.Kind) {
	case "database":
		if v.collapsedDatabases == nil {
			v.collapsedDatabases = make(map[string]bool)
		}
		key := schemaDatabase(item)
		v.collapsedDatabases[key] = !v.collapsedDatabases[key]
	case "schema":
		if v.collapsedSchemas == nil {
			v.collapsedSchemas = make(map[string]bool)
		}
		key := item.Database + "\x00" + item.Name
		v.collapsedSchemas[key] = !v.collapsedSchemas[key]
	default:
		return false
	}
	v.schemaRow = i
	return true
}

func (v *viewer) hasSchemaGroups() bool {
	for _, item := range v.snapshot.Schema {
		if strings.EqualFold(item.Kind, "database") || strings.EqualFold(item.Kind, "schema") {
			return true
		}
	}
	return false
}

// setSchemaGroups changes all groups together, including schemas inside collapsed databases.
func (v *viewer) setSchemaGroups(collapsed bool) bool {
	if len(v.filter) > 0 || !v.hasSchemaGroups() {
		return false
	}
	selected := v.selectedSchema()
	v.collapsedDatabases = make(map[string]bool)
	v.collapsedSchemas = make(map[string]bool)
	if collapsed {
		for _, item := range v.snapshot.Schema {
			switch strings.ToLower(item.Kind) {
			case "database":
				v.collapsedDatabases[schemaDatabase(item)] = true
			case "schema":
				v.collapsedSchemas[item.Database+"\x00"+item.Name] = true
			}
		}
	}
	v.schemaRow = selected
	v.schemaRow = v.selectedSchema()
	return true
}

func inspectable(item SchemaItem) bool {
	switch strings.ToLower(item.Kind) {
	case "table", "view", "collection":
		return true
	}
	return false
}

// schemaListRow resolves a list item id to its source index, provided that
// row is visible in the current filter.
func (v *viewer) schemaListRow(item string) int {
	if index := strings.LastIndex(item, ".item"); index >= 0 {
		item = item[index+len(".item"):]
	}
	i, err := strconv.Atoi(item)
	if err != nil {
		return -1
	}
	for _, match := range v.schemaMatches() {
		if i == match {
			return i
		}
	}
	return -1
}

// selectedSchema uses the same fallback as the rendered filtered list.
func (v *viewer) selectedSchema() int {
	matches := v.schemaMatches()
	for _, i := range matches {
		if i == v.schemaRow {
			return i
		}
	}
	if len(matches) > 0 {
		return matches[0]
	}
	return -1
}

const browsePageSize = 100

// browseLimitValue is the page size the browse loader and pager use.
func (v *viewer) browseLimitValue() int {
	if v.browseLimit <= 0 {
		return browsePageSize
	}
	return min(v.browseLimit, sharedsql.MaxRows)
}

var browseFilterOperators = []sharedsql.BrowseFilterOperator{
	sharedsql.BrowseFilterLike, sharedsql.BrowseFilterNotLike,
	sharedsql.BrowseFilterPattern, sharedsql.BrowseFilterNotPattern,
	sharedsql.BrowseFilterEqual, sharedsql.BrowseFilterNotEqual,
	sharedsql.BrowseFilterLess, sharedsql.BrowseFilterLessEqual,
	sharedsql.BrowseFilterGreater, sharedsql.BrowseFilterGreaterEqual,
	sharedsql.BrowseFilterIsNull, sharedsql.BrowseFilterIsNotNull,
}

func (v *viewer) closeBrowse() {
	if v.browseCancel != nil {
		v.browseCancel()
	}
	v.browseCancel, v.browseDone = nil, nil
	v.browseOpen, v.browseView = false, false
	v.browseFilterOpen = false
}

func (v *viewer) startBrowse(ctx context.Context) bool {
	i := v.selectedSchema()
	if i < 0 {
		return false
	}
	return v.startBrowseItem(ctx, v.snapshot.Schema[i])
}

// startBrowseItem opens Browse for the given object, keeping the tab strip
// on the open target rather than the sidebar cursor.
func (v *viewer) startBrowseItem(ctx context.Context, item SchemaItem) bool {
	if v.browse == nil || !inspectable(item) {
		return false
	}
	v.closeBrowse()
	v.browseItem = item
	v.targetItem, v.targetOpen = item, true
	v.browseColumns, v.browseSort = nil, nil
	v.browseFilters, v.browseFilterValue = nil, nil
	v.browseFilterOperator, v.browseFilterCursor = sharedsql.BrowseFilterLike, 0
	v.browseCol = 0
	if v.browseLimit <= 0 {
		v.browseLimit = browsePageSize
	}
	v.browseFilterOpen = false
	v.browseOpen, v.browseView = true, true
	v.results, v.logView, v.focus = false, false, 2
	v.loadBrowse(ctx, 0)
	return true
}

func (v *viewer) loadBrowse(ctx context.Context, offset int) {
	if v.focus == 6 {
		v.focus = 2
	}
	if v.browseWriteDone == nil {
		v.browseWrite = nil
	}
	if v.browseCancel != nil {
		v.browseCancel()
	}
	requestCtx, cancel := context.WithCancel(ctx)
	v.browseCancel = cancel
	v.browseDone = make(chan browseResult, 1)
	v.browseOffset, v.browseErr = offset, nil
	v.browseSnapshot, v.browseMore = Snapshot{}, false
	v.browseRow = 0
	options := sharedsql.BrowseOptions{Offset: offset, Limit: v.browseLimitValue(), Columns: slices.Clone(v.browseColumns)}
	if v.browseSort != nil {
		options.Sorts = []sharedsql.BrowseSort{*v.browseSort}
	}
	options.Filters = slices.Clone(v.browseFilters)
	done, browse, item := v.browseDone, v.browse, v.browseItem
	v.browseWorkers.Add(1)
	go func() {
		defer v.browseWorkers.Done()
		snapshot, more, err := browse(requestCtx, item, options)
		done <- browseResult{snapshot, more, err}
	}()
}

func (v *viewer) finishBrowse(result browseResult) {
	v.browseCancel()
	v.browseCancel, v.browseDone = nil, nil
	v.browseSnapshot, v.browseMore, v.browseErr = result.snapshot, result.hasMore, result.err
	if result.err == nil && len(result.snapshot.Columns) > 0 {
		v.browseColumns = slices.Clone(result.snapshot.Columns)
		v.browseCol = min(v.browseCol, len(v.browseColumns)-1)
	}
}

// browseWriteState is the open native row write: insert fields, one edited
// cell, or a delete confirmation.
type browseWriteState struct {
	Mode         string // insert, row, edit, delete
	Row          int
	Column       int
	Columns      []BrowseColumn
	Values       []string
	Cursors      []int
	Nulls        []bool
	Defaults     []bool
	Original     []string
	OriginalNull []bool
	Confirming   bool
	Saving       bool
	Focus        int
	Err          string
}

// dirty reports whether one column differs from the row the form opened on.
func (s *browseWriteState) dirty(i int) bool {
	if s.Nulls[i] {
		return !s.OriginalNull[i]
	}
	return s.OriginalNull[i] || s.Values[i] != s.Original[i]
}

// writeEnabled reports whether this page can start a write at all.
func (v *viewer) writeEnabled() bool {
	info := v.browseSnapshot.BrowseWriteInfo
	return v.browseView && info != nil && info.Enabled && !info.ReadOnly && v.browseWrite == nil && v.browseWriteDone == nil
}

func (v *viewer) browseRowKey(row int) BrowseRowKey {
	if row < 0 || row >= len(v.browseSnapshot.BrowseKeys) {
		return nil
	}
	return v.browseSnapshot.BrowseKeys[row]
}

// openBrowseInsert starts an insert form with every column on DEFAULT.
func (v *viewer) openBrowseInsert() bool {
	info := v.browseSnapshot.BrowseWriteInfo
	if !v.writeEnabled() || info == nil || len(info.Columns) == 0 {
		return false
	}
	state := &browseWriteState{
		Mode:     "insert",
		Focus:    0,
		Columns:  slices.Clone(info.Columns),
		Values:   make([]string, len(info.Columns)),
		Cursors:  make([]int, len(info.Columns)),
		Nulls:    make([]bool, len(info.Columns)),
		Defaults: make([]bool, len(info.Columns)),
	}
	for i := range state.Defaults {
		state.Defaults[i] = true
	}
	v.browseWrite, v.writeFocused = state, true
	v.focus = 2
	return true
}

// openBrowseRowEdit starts an edit form for every column of the selected row.
func (v *viewer) openBrowseRowEdit() bool {
	info := v.browseSnapshot.BrowseWriteInfo
	if !v.writeEnabled() || info == nil || len(info.Columns) == 0 {
		return false
	}
	row := v.browseRow
	if row < 0 || row >= len(v.browseSnapshot.RawRows) || v.browseRowKey(row) == nil {
		return false
	}
	raw := v.browseSnapshot.RawRows[row]
	if len(raw) != len(info.Columns) {
		return false
	}
	state := &browseWriteState{
		Mode:         "row",
		Row:          row,
		Focus:        -1,
		Columns:      slices.Clone(info.Columns),
		Values:       make([]string, len(raw)),
		Cursors:      make([]int, len(raw)),
		Nulls:        make([]bool, len(raw)),
		Original:     make([]string, len(raw)),
		OriginalNull: make([]bool, len(raw)),
	}
	for i, value := range raw {
		if value == nil {
			state.Nulls[i], state.OriginalNull[i] = true, true
			continue
		}
		state.Values[i], state.Original[i] = *value, *value
		state.Cursors[i] = len([]rune(*value))
	}
	v.browseWrite, v.writeFocused = state, true
	v.focus = 2
	if i := slices.Index(state.Nulls, false); i >= 0 {
		state.Focus = i
		id := "main.browse.write-field-" + strconv.Itoa(i)
		v.focusRequest = &id
	}
	return true
}

// openBrowseEdit starts a single-cell edit for the selected grid cell.
func (v *viewer) openBrowseEdit() bool {
	info := v.browseSnapshot.BrowseWriteInfo
	if !v.writeEnabled() || info == nil {
		return false
	}
	row, col := v.browseRow, v.browseCol
	if row < 0 || row >= len(v.browseSnapshot.RawRows) || col < 0 || col >= len(info.Columns) || v.browseRowKey(row) == nil {
		return false
	}
	raw := v.browseSnapshot.RawRows[row]
	if col >= len(raw) {
		return false
	}
	value := ""
	null := raw[col] == nil
	if !null {
		value = *raw[col]
	}
	v.writeFocused = true
	v.cellEditSaveFocus = false
	v.browseWrite = &browseWriteState{
		Mode:    "edit",
		Row:     row,
		Column:  col,
		Focus:   0,
		Columns: []BrowseColumn{info.Columns[col]},
		Values:  []string{value},
		Cursors: []int{len([]rune(value))},
		Nulls:   []bool{null},
	}
	v.focus = 2
	if v.vimMode {
		v.vimInsert = true
	}
	id := "layer.cell-edit.value"
	v.focusRequest = &id
	return true
}

// cellEditOpen reports whether the single-cell editor modal is open.
func (v *viewer) cellEditOpen() bool {
	return v.browseWrite != nil && v.browseWrite.Mode == "edit" && !v.browseWrite.Saving && !v.browseWrite.Confirming
}

// browseCellEditOverlay edits one browse cell as a modal: the value field
// with its Copy control, a Value/Null strip for nullable columns, and
// Save/Cancel. The i key and a grid double-click both open it.
func (v *viewer) browseCellEditOverlay() tern.Element {
	state := v.browseWrite
	if state == nil || len(state.Columns) == 0 || len(state.Values) == 0 {
		return nil
	}
	column := state.Columns[0]
	body := tern.Nodes{}
	if column.Nullable {
		mode := "value"
		if state.Nulls[0] {
			mode = "null"
		}
		body = append(body, ui.Tabs{
			Common:  ui.Common{Key: "mode", Aria: column.Name + " value mode"},
			Variant: ui.TabsSegmented,
			Active:  mode,
			Items:   []ui.Tab{{ID: "value", Label: ui.T("Value")}, {ID: "null", Label: ui.T("Null")}},
		})
	}
	text := state.Values[0]
	cursor := min(max(state.Cursors[0], 0), len([]rune(text)))
	offset := len(utf16.Encode([]rune(text)[:cursor]))
	body = append(body, ui.Editor{
		Common:   ui.Common{Key: "value", Aria: column.Name},
		Field:    ui.Field{Text: text, Cursor: &offset, Variant: ui.InputWell, Mode: v.cellEditFieldMode(), Buttons: []ui.FieldButton{{Act: "copy", Text: "Copy", Icon: ui.IconCopy, Title: "Copy cell value"}}},
		MaxLines: 12,
	})
	if state.Err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: state.Err, S: "error"}}})
	}
	foot := ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{
		ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		ui.Button{Common: ui.Common{Key: "save"}, Text: "Save", Variant: ui.ButtonPrimary, Keys: []string{"ctrl+enter"}},
	}}
	return ui.Overlay{
		Common:   ui.Common{Key: "cell-edit"},
		Modal:    true,
		Size:     ui.SizeMD,
		Icon:     ui.IconPen,
		Head:     ui.T("Edit " + column.Name),
		Meta:     ui.T(fmt.Sprintf("%s · row %d", v.browseItem.Name, v.browseOffset+state.Row+1)),
		Foot:     foot,
		Children: body,
	}
}

// cellEditInput owns every event while the single-cell editor modal is
// open. Tern's native editing is off for its field, so typing, Tab and the
// Save chord all arrive here; Tab moves between the value and Save.
func (v *viewer) cellEditInput(input tern.Input) bool {
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"):
			if v.vimMode && v.writeFocused && v.vimInsert {
				v.vimInsert = false
				return true
			}
			return v.cancelBrowseWrite()
		case e.Is("ctrl+enter"), e.Is("ctrl+s"):
			return v.reviewBrowseWrite()
		case e.Is("tab"):
			id := "layer.cell-edit.foot.save"
			v.focusRequest = &id
			v.writeFocused, v.cellEditSaveFocus = false, true
			return true
		case e.Is("shift+tab"):
			id := "layer.cell-edit.value"
			v.focusRequest = &id
			v.writeFocused, v.cellEditSaveFocus = true, false
			if v.vimMode {
				v.vimInsert = true
			}
			return true
		}
		if v.cellEditSaveFocus && (e.Is("enter") || e.Is("space")) {
			return v.reviewBrowseWrite()
		}
		if e.Is("enter") && (!v.vimMode || v.vimInsert) {
			v.insertCellText("\n")
			return true
		}
		if v.vimMode {
			v.vimFieldKey(e)
			return true
		}
		return v.writeFieldKey(e)
	case *tern.Edit:
		return v.editCellValue(e)
	case *tern.Focus:
		v.writeFocused = e.ID == "layer.cell-edit.value"
		v.cellEditSaveFocus = e.ID == "layer.cell-edit.foot.save"
		if v.writeFocused {
			v.browseWrite.Focus = 0
			if v.vimMode {
				v.vimInsert = true
			}
		}
		return true
	case *tern.Select:
		if e.ID != "layer.cell-edit.mode" {
			return true
		}
		switch e.Item {
		case "null":
			v.browseWrite.Nulls[0] = true
		case "value":
			v.browseWrite.Nulls[0] = false
		}
		return true
	case *tern.Action:
		switch e.ID {
		case "layer.cell-edit.foot.save":
			return v.reviewBrowseWrite()
		case "layer.cell-edit.foot.cancel":
			return v.cancelBrowseWrite()
		}
		return true
	}
	return false
}

// insertCellText splices typed text at the cell modal's caret.
func (v *viewer) insertCellText(text string) {
	state := v.browseWrite
	if state == nil || len(state.Values) == 0 {
		return
	}
	runes := []rune(state.Values[0])
	cursor := min(max(state.Cursors[0], 0), len(runes))
	inserted := []rune(text)
	next := append(append(append([]rune(nil), runes[:cursor]...), inserted...), runes[cursor:]...)
	state.Values[0], state.Cursors[0] = string(next), cursor+len(inserted)
	state.Nulls[0] = false
}

// cellEditFieldMode keeps the modal's field program-owned in both modes so
// its keys (including Tab and the Save chord) never reach Tern's editor.
func (v *viewer) cellEditFieldMode() string {
	if v.vimMode {
		return v.vimLabel()
	}
	return "insert"
}

// reviewBrowseWrite validates the open write and opens its confirmation.
func (v *viewer) reviewBrowseWrite() bool {
	if v.browseWrite == nil || v.browseWrite.Saving || v.browseWrite.Confirming || v.browseWriteDone != nil {
		return false
	}
	if _, err := v.browseWriteRequest(); err != nil {
		v.browseWrite.Err = err.Error()
		return true
	}
	v.browseWrite.Confirming = true
	return true
}

// openBrowseDelete starts the delete confirmation for the selected row.
func (v *viewer) openBrowseDelete() bool {
	if !v.writeEnabled() || v.browseRowKey(v.browseRow) == nil {
		return false
	}
	v.browseWrite = &browseWriteState{Mode: "delete", Row: v.browseRow, Confirming: true}
	v.focus = 2
	return true
}

func (v *viewer) closeBrowseWrite() {
	if v.browseWriteCancel != nil {
		v.browseWriteCancel()
	}
	v.browseWriteCancel, v.browseWriteDone, v.browseWrite = nil, nil, nil
	v.writeFocused, v.vimInsert, v.cellEditSaveFocus = false, false, false
}

// cancelBrowseWrite leaves the confirmation for edit/insert (back to the
// form) and closes it for a delete, as the TUI does.
func (v *viewer) cancelBrowseWrite() bool {
	if v.browseWrite == nil || v.browseWrite.Saving {
		return false
	}
	if v.browseWrite.Confirming && v.browseWrite.Mode != "delete" {
		v.browseWrite.Confirming = false
		v.browseWrite.Err = ""
		v.cellEditSaveFocus = false
		id := "layer.cell-edit.value"
		v.focusRequest = &id
		return true
	}
	v.closeBrowseWrite()
	return true
}

// browseWriteRequest converts the open form to a typed write request.
func (v *viewer) browseWriteRequest() (BrowseWriteRequest, error) {
	state := v.browseWrite
	if state == nil {
		return BrowseWriteRequest{}, errors.New("no write is open")
	}
	request := BrowseWriteRequest{Item: v.browseItem}
	switch state.Mode {
	case "insert":
		for i, column := range state.Columns {
			if state.Defaults[i] {
				continue
			}
			value := sharedsql.Value{Kind: sharedsql.ValueString, String: state.Values[i]}
			if state.Nulls[i] {
				value = sharedsql.Value{Kind: sharedsql.ValueNull}
			}
			request.Values = append(request.Values, sharedsql.RowValue{Name: column.Name, Value: value})
		}
		request.Action = "insert"
	case "edit":
		key := v.browseRowKey(state.Row)
		if key == nil {
			return BrowseWriteRequest{}, errors.New("selected row has no typed identity")
		}
		value := sharedsql.Value{Kind: sharedsql.ValueString, String: state.Values[0]}
		if state.Nulls[0] {
			value = sharedsql.Value{Kind: sharedsql.ValueNull}
		}
		request.Action = "update"
		request.Key = key
		request.Values = []sharedsql.RowValue{{Name: state.Columns[0].Name, Value: value}}
	case "row":
		key := v.browseRowKey(state.Row)
		if key == nil {
			return BrowseWriteRequest{}, errors.New("selected row has no typed identity")
		}
		request.Action = "update"
		request.Key = key
		for i, column := range state.Columns {
			if !state.dirty(i) {
				continue
			}
			value := sharedsql.Value{Kind: sharedsql.ValueString, String: state.Values[i]}
			if state.Nulls[i] {
				value = sharedsql.Value{Kind: sharedsql.ValueNull}
			}
			request.Values = append(request.Values, sharedsql.RowValue{Name: column.Name, Value: value})
		}
		if len(request.Values) == 0 {
			return BrowseWriteRequest{}, errors.New("no changes to save")
		}
	case "delete":
		key := v.browseRowKey(state.Row)
		if key == nil {
			return BrowseWriteRequest{}, errors.New("selected row has no typed identity")
		}
		request.Action = "delete"
		request.Key = key
	default:
		return BrowseWriteRequest{}, errors.New("unknown write action")
	}
	if request.Action != "insert" && len(request.Key) == 0 {
		return BrowseWriteRequest{}, errors.New("selected row has no primary key")
	}
	return request, nil
}

// startBrowseWrite executes the confirmed write in the background.
func (v *viewer) startBrowseWrite(ctx context.Context) bool {
	if v.browseWrite == nil || v.browseWrite.Saving {
		return false
	}
	request, err := v.browseWriteRequest()
	if err != nil {
		v.browseWrite.Err = err.Error()
		return true
	}
	write := v.browseWrite
	write.Saving, write.Err = true, ""
	writeCtx, cancel := context.WithCancel(ctx)
	v.browseWriteCancel = cancel
	v.browseWriteDone = make(chan browseWriteResult, 1)
	done, execute := v.browseWriteDone, v.browseWriteFn
	v.browseWriteWorkers.Add(1)
	go func() {
		defer v.browseWriteWorkers.Done()
		if execute == nil {
			done <- browseWriteResult{result: BrowseWriteResult{Err: errors.New("writing is unavailable")}}
			return
		}
		done <- browseWriteResult{result: execute(writeCtx, request)}
	}()
	return true
}

func (v *viewer) finishBrowseWrite(ctx context.Context, result browseWriteResult) {
	if v.browseWriteCancel != nil {
		v.browseWriteCancel()
	}
	v.browseWriteCancel = nil
	v.browseWriteDone = nil
	if v.browseWrite == nil {
		return
	}
	v.browseWrite.Saving = false
	if result.result.Err != nil {
		v.browseWrite.Err = result.result.Err.Error()
		return
	}
	v.browseWrite, v.writeFocused, v.vimInsert = nil, false, false
	v.loadBrowse(ctx, v.browseOffset)
}

// moveBrowsePage changes the database page, independently of the grid's
// smaller visible row window.
func (v *viewer) moveBrowsePage(ctx context.Context, next bool) bool {
	if !v.browseView || v.browseDone != nil || v.browseErr != nil {
		return false
	}
	if next {
		if !v.browseMore {
			return false
		}
		v.loadBrowse(ctx, v.browseOffset+v.browseLimitValue())
	} else {
		if v.browseOffset == 0 {
			return false
		}
		v.loadBrowse(ctx, max(0, v.browseOffset-v.browseLimitValue()))
	}
	v.focus = 2
	return true
}

func (v *viewer) sortBrowse(ctx context.Context) bool {
	if !v.browseView || v.browseDone != nil || v.browseCol < 0 || v.browseCol >= len(v.browseColumns) {
		return false
	}
	column := v.browseColumns[v.browseCol]
	switch {
	case v.browseSort == nil || v.browseSort.Column != column:
		v.browseSort = &sharedsql.BrowseSort{Column: column}
	case !v.browseSort.Descending:
		v.browseSort.Descending = true
	default:
		v.browseSort = nil
	}
	v.loadBrowse(ctx, 0)
	return true
}

// sortBrowseFromHeader cycles the sort of the clicked table column.
func (v *viewer) sortBrowseFromHeader(ctx context.Context, value any) bool {
	if !v.browseView || v.browseDone != nil || v.browseErr != nil {
		return false
	}
	fields, _ := value.(map[string]any)
	id, _ := fields["col"].(string)
	index, err := strconv.Atoi(strings.TrimPrefix(id, "c"))
	if err != nil || index < 0 || index >= len(v.browseColumns) {
		return false
	}
	v.browseCol = index
	column := v.browseColumns[index]
	switch {
	case v.browseSort == nil || v.browseSort.Column != column:
		v.browseSort = &sharedsql.BrowseSort{Column: column}
	case !v.browseSort.Descending:
		v.browseSort.Descending = true
	default:
		v.browseSort = nil
	}
	v.loadBrowse(ctx, 0)
	return true
}

func (v *viewer) applyBrowseFilter(ctx context.Context) bool {
	if !v.browseView || v.browseCol < 0 || v.browseCol >= len(v.browseColumns) {
		return false
	}
	value := string(v.browseFilterValue)
	if v.browseFilterOperator == sharedsql.BrowseFilterIsNull || v.browseFilterOperator == sharedsql.BrowseFilterIsNotNull {
		value = ""
	}
	filter := sharedsql.BrowseFilter{Column: v.browseColumns[v.browseCol], Operator: v.browseFilterOperator, Value: value}
	index := slices.IndexFunc(v.browseFilters, func(existing sharedsql.BrowseFilter) bool { return existing.Column == filter.Column })
	if index < 0 {
		v.browseFilters = append(v.browseFilters, filter)
	} else {
		v.browseFilters[index] = filter
	}
	v.browseFilterOpen = false
	v.loadBrowse(ctx, 0)
	return true
}

func (v *viewer) browseContent() el.Div {
	content := el.Div{Common: ui.Common{Key: "browse"}}
	actions := tern.Nodes{
		compactButton(ui.Button{Common: ui.Common{Key: "sort"}, Text: "Sort column", Keys: []string{"s"}}),
		compactButton(ui.Button{Common: ui.Common{Key: "filter-toggle"}, Text: "Filter", Keys: []string{"/"}}),
	}
	if requireFilterPanel(v) {
		actions[1] = compactButton(ui.Button{Common: ui.Common{Key: "filter-toggle"}, Text: "Hide filter", Keys: []string{"/"}})
	}
	if len(v.browseFilters) > 0 {
		actions = append(actions,
			compactButton(ui.Button{Common: ui.Common{Key: "filter-clear-column"}, Text: "Clear column filter"}),
			compactButton(ui.Button{Common: ui.Common{Key: "filter-clear"}, Text: "Clear filters"}))
	}
	if info := v.browseSnapshot.BrowseWriteInfo; info != nil && info.Enabled && !info.ReadOnly && v.browseWrite == nil {
		actions = append(actions,
			compactButton(ui.Button{Common: ui.Common{Key: "write-insert"}, Text: "Insert row", Keys: []string{"a"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "write-row"}, Text: "Edit row", Keys: []string{"e"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "write-edit"}, Text: "Edit cell", Keys: []string{"i"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "write-delete"}, Text: "Delete row", Keys: []string{"d"}}))
	}
	if capability := v.documentCapability(); capability != nil && capability.Text && !v.snapshot.ReadOnly {
		actions = append(actions,
			compactButton(ui.Button{Common: ui.Common{Key: "document-insert"}, Text: "New document"}),
			compactButton(ui.Button{Common: ui.Common{Key: "document-edit"}, Text: "Edit document"}))
		if v.browseSnapshot.DocumentWrite != nil {
			actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "document-delete"}, Text: "Delete document"}))
		}
	}
	content.Children = append(content.Children, ui.Row{Gap: ui.GapSM, Wrap: true, Children: actions})
	if info := v.browseSnapshot.BrowseWriteInfo; info != nil && !info.Enabled && !info.ReadOnly {
		content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: "Writes unavailable: " + info.Reason, S: "muted"}}})
	}
	if v.browseWrite != nil && !v.browseWrite.Confirming && v.browseWrite.Mode != "edit" {
		content.Children = append(content.Children, v.browseWritePanel()...)
		return content
	}
	if requireFilterPanel(v) {
		content.Children = append(content.Children, v.browseFilterPanel()...)
	}
	switch {
	case v.browseDone != nil:
		content.Children = append(content.Children, ui.Text{Text: "Loading rows…"}, ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel loading"})
	case v.browseErr != nil:
		content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: "Browse error: " + v.browseErr.Error(), S: "error"}}},
			compactButton(ui.Button{Common: ui.Common{Key: "retry"}, Text: "Retry"}))
	default:
		gridSnapshot := v.browseSnapshot
		if len(gridSnapshot.Columns) == 0 {
			gridSnapshot.Columns = v.browseColumns
		}
		if len(gridSnapshot.Columns) > 0 {
			rows := len(gridSnapshot.Rows)
			first, last := v.browseOffset+1, v.browseOffset+rows
			position := min(v.browseRow+1, rows)
			if rows == 0 {
				first, last, position = 0, 0, 0
			}
			content.Children = append(content.Children, resultGrid(gridSnapshot, v.browseRow, v.browseCol, v.browseOffset,
				gridOptions{
					Scroll:   true,
					TopRow:   v.browseRow,
					TopCol:   v.browseCol,
					PageCols: v.gridColumns(),
					Sortable: true,
					Sort:     v.browseSort,
					PagePrev: v.browseOffset > 0,
					PageNext: v.browseMore,
					Pager:    true,
					Hint:     gridHint(v.narrow, "/ filter · r reset · s sort column"),
					Status:   fmt.Sprintf("%s · %d-%d · %d/%d · page %d", v.browseItem.Name, first, last, position, rows, v.browseOffset/v.browseLimitValue()+1),
				}))
		} else {
			content.Children = append(content.Children, ui.Text{Text: "No rows"})
		}
	}
	return content
}

// requireFilterPanel reports whether the filter editor is open for a table
// with a known set of columns.
func requireFilterPanel(v *viewer) bool {
	return v.browseFilterOpen && len(v.browseColumns) > 0
}

// browseFilterPanel is the open filter editor for the selected column.
func (v *viewer) browseFilterPanel() tern.Nodes {
	column := v.browseColumns[min(max(v.browseCol, 0), len(v.browseColumns)-1)]
	operators := ui.Tabs{Common: ui.Common{Key: "filter-operator"}, Active: string(v.browseFilterOperator), Variant: ui.TabsSegmented}
	for _, operator := range browseFilterOperators {
		operators.Items = append(operators.Items, ui.Tab{ID: string(operator), Label: ui.T(string(operator))})
	}
	nodes := tern.Nodes{
		ui.Row{Gap: ui.GapSM, Wrap: true, Children: tern.Nodes{
			ui.Text{Spans: []ui.Span{{T: "Filter " + column, S: "muted"}}},
			operators,
		}},
	}
	if v.browseFilterOperator != sharedsql.BrowseFilterIsNull && v.browseFilterOperator != sharedsql.BrowseFilterIsNotNull {
		cursor := len(utf16.Encode(v.browseFilterValue[:v.browseFilterCursor]))
		nodes = append(nodes, ui.Row{Gap: ui.GapSM, Children: tern.Nodes{
			ui.Input{Common: ui.Common{Key: "filter-value", Grow: 1}, Field: ui.Field{Text: string(v.browseFilterValue), Cursor: &cursor, Placeholder: ui.T("Filter value (empty is valid)"), Mode: v.vimLabel()}},
			compactButton(ui.Button{Common: ui.Common{Key: "filter-apply"}, Text: "Apply filter"}),
		}})
	} else {
		nodes = append(nodes, compactButton(ui.Button{Common: ui.Common{Key: "filter-apply"}, Text: "Apply filter"}))
	}
	limit := ui.Tabs{Common: ui.Common{Key: "filter-limit"}, Variant: ui.TabsSegmented, Active: strconv.Itoa(v.browseLimitValue())}
	for _, size := range []int{25, 50, 100, 250} {
		limit.Items = append(limit.Items, ui.Tab{ID: strconv.Itoa(size), Label: ui.T(strconv.Itoa(size))})
	}
	nodes = append(nodes, ui.Row{Gap: ui.GapSM, Wrap: true, Align: ui.AlignCenter, Children: tern.Nodes{
		ui.Text{Spans: []ui.Span{{T: "Rows per page", S: "muted"}}},
		limit,
	}})
	return nodes
}

// browseWritePanel renders the open insert/edit/delete form as a field grid:
// one line per column, with its value mode beside the label.
func (v *viewer) browseWritePanel() tern.Nodes {
	state := v.browseWrite
	var nodes tern.Nodes
	title := "Insert row"
	var meta string
	switch state.Mode {
	case "insert":
		meta = fmt.Sprintf("%s · %d columns", v.browseItem.Name, len(state.Columns))
	case "row":
		title = "Edit row"
		meta = fmt.Sprintf("%s · row %d", v.browseItem.Name, v.browseOffset+state.Row+1)
	case "delete":
		title = fmt.Sprintf("Delete row %d?", v.browseOffset+state.Row+1)
		meta = v.browseItem.Name
	}
	head := ui.Row{Justify: ui.JustifyBetween, Align: ui.AlignCenter, Wrap: true}
	headText := ui.Text{Spans: []ui.Span{{T: title, S: "strong"}}}
	if meta != "" {
		headText.Spans = append(headText.Spans, ui.Span{T: "  " + meta, S: "muted"})
	}
	head.Children = tern.Nodes{headText}
	if state.Mode != "delete" {
		head.Children = append(head.Children, ui.Text{Spans: []ui.Span{{T: "Esc cancels", S: "muted"}}})
	}
	nodes = append(nodes, head)
	if state.Mode == "insert" {
		nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: "Leave a column on Default to let the database fill it in.", S: "muted"}}})
	}
	if state.Mode != "delete" {
		form := ui.Col{Common: ui.Common{Role: "write-form"}, Gap: ui.GapSM}
		for i, column := range state.Columns {
			form.Children = append(form.Children, v.browseWriteField(i, column, state))
		}
		nodes = append(nodes, form)
	}
	if state.Err != "" {
		nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: state.Err, S: "error"}}})
	}
	switch {
	case state.Saving:
		nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: "Writing…", S: "muted"}}})
	default:
		actions := ui.Row{Common: ui.Common{Role: "write-actions"}, Gap: ui.GapMD, Align: ui.AlignCenter, Wrap: true}
		actions.Children = tern.Nodes{
			ui.Button{Common: ui.Common{Key: "write-review"}, Text: "Save", Variant: ui.ButtonPrimary},
			ui.Button{Common: ui.Common{Key: "write-cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet},
		}
		nodes = append(nodes, actions)
	}
	return nodes
}

// writeFieldNode is a write form's field: the column label before the
// control and its value mode.
type writeFieldNode struct {
	Label      ui.Rich   `json:"label,omitzero"`
	Variant    string    `json:"variant,omitzero"`
	LabelWidth ui.Extent `json:"labelWidth,omitzero"`
}

// browseWriteField renders one column's label, value field and mode segments.
func (v *viewer) browseWriteField(i int, column BrowseColumn, state *browseWriteState) tern.Element {
	mode := state.writeMode(i)
	label := []ui.Span{{T: column.Name, S: "strong"}}
	if column.Type != "" {
		label = append(label, ui.Span{T: "  " + column.Type, S: "muted"})
	}
	controls := tern.Nodes{}
	modes := []string{}
	if state.Mode == "insert" {
		modes = append(modes, "default")
	}
	if column.Nullable {
		modes = append(modes, "null")
	}
	modes = append(modes, "value")
	if len(modes) > 1 {
		// The segments lead, so their place never depends on whether the
		// value field is showing.
		tabs := ui.Tabs{Common: ui.Common{Key: "write-mode-" + strconv.Itoa(i), Aria: column.Name + " value mode"}, Variant: ui.TabsSegmented, Active: mode}
		for _, item := range modes {
			tabs.Items = append(tabs.Items, ui.Tab{ID: item, Label: ui.T(writeModeLabel(item))})
		}
		controls = append(controls, tabs)
	}
	if mode == "value" {
		text := state.Values[i]
		cursor := min(max(state.Cursors[i], 0), len([]rune(text)))
		offset := len(utf16.Encode([]rune(text)[:cursor]))
		controls = append(controls, ui.Input{
			Common: ui.Common{Key: "write-field-" + strconv.Itoa(i), Grow: 1, Aria: column.Name},
			Field:  ui.Field{Text: text, Cursor: &offset, Placeholder: ui.T("Empty string"), Variant: ui.InputField, Mode: v.vimLabel()},
		})
	}
	row := ui.Row{Common: ui.Common{Grow: 1}, Gap: ui.GapSM, Align: ui.AlignCenter, Children: controls}
	return ui.Build(tern.KindField, writeFieldNode{Label: ui.Spans(label...), Variant: "grid", LabelWidth: ui.Ch(24)}, []tern.Element{row})
}

// writeMode reports the value mode of one open write field.
func (s *browseWriteState) writeMode(i int) string {
	switch {
	case s.Nulls[i]:
		return "null"
	case s.Defaults != nil && s.Defaults[i]:
		return "default"
	default:
		return "value"
	}
}

// writeModeLabel names one value mode.
func writeModeLabel(mode string) string {
	switch mode {
	case "null":
		return "Null"
	case "default":
		return "Default"
	default:
		return "Value"
	}
}

// browseWritePreview renders the open row write as the display-only SQL
// shown before confirmation; the driver owns the executed statement.
func (v *viewer) browseWritePreview() string {
	state := v.browseWrite
	if state == nil {
		return ""
	}
	table := v.writePreviewTable()
	where := ""
	if state.Mode != "insert" {
		if key := v.browseRowKey(state.Row); len(key) > 0 {
			conditions := make([]string, 0, len(key))
			for _, column := range key {
				conditions = append(conditions, v.writePreviewIdentifier(column.Name)+" = "+writePreviewValue(column.Value))
			}
			where = "\nWHERE " + strings.Join(conditions, " AND ")
		}
	}
	switch state.Mode {
	case "insert":
		var columns, values []string
		for i, column := range state.Columns {
			if state.Defaults[i] {
				continue
			}
			columns = append(columns, v.writePreviewIdentifier(column.Name))
			value := sharedsql.Value{Kind: sharedsql.ValueString, String: state.Values[i]}
			if state.Nulls[i] {
				value = sharedsql.Value{Kind: sharedsql.ValueNull}
			}
			values = append(values, writePreviewValue(value))
		}
		if len(columns) == 0 {
			return "INSERT INTO " + table + "\nDEFAULT VALUES"
		}
		return "INSERT INTO " + table + " (" + strings.Join(columns, ", ") + ")\nVALUES (" + strings.Join(values, ", ") + ")"
	case "edit", "row":
		var assignments []string
		for i, column := range state.Columns {
			if state.Mode == "row" && !state.dirty(i) {
				continue
			}
			value := sharedsql.Value{Kind: sharedsql.ValueString, String: state.Values[i]}
			if state.Nulls[i] {
				value = sharedsql.Value{Kind: sharedsql.ValueNull}
			}
			assignments = append(assignments, v.writePreviewIdentifier(column.Name)+" = "+writePreviewValue(value))
			if state.Mode == "edit" {
				break
			}
		}
		if len(assignments) == 0 {
			return ""
		}
		return "UPDATE " + table + "\nSET " + strings.Join(assignments, ", ") + where
	case "delete":
		return "DELETE FROM " + table + where
	default:
		return ""
	}
}

// writePreviewTable names the target in a write preview, quoted when the
// connected product provides quoting.
func (v *viewer) writePreviewTable() string {
	if v.snapshot.QuoteTable != nil {
		if table := strings.TrimSpace(v.snapshot.QuoteTable(v.browseItem)); table != "" {
			return table
		}
	}
	if v.browseItem.Database != "" && strings.EqualFold(v.snapshot.Product, "MySQL") {
		return v.browseItem.Database + "." + v.browseItem.Name
	}
	return v.browseItem.Name
}

// writePreviewIdentifier quotes one column name when the connection
// provides identifier quoting.
func (v *viewer) writePreviewIdentifier(name string) string {
	if v.snapshot.QuoteIdentifier != nil {
		return v.snapshot.QuoteIdentifier(name)
	}
	return name
}

// writePreviewValue renders one tagged value as SQL for the confirmation
// preview.
func writePreviewValue(value sharedsql.Value) string {
	switch value.Kind {
	case sharedsql.ValueNull:
		return "NULL"
	case sharedsql.ValueDefault:
		return "DEFAULT"
	case sharedsql.ValueBool:
		if value.Bool {
			return "TRUE"
		}
		return "FALSE"
	case sharedsql.ValueInteger:
		return strconv.FormatInt(value.Integer, 10)
	case sharedsql.ValueFloat:
		return strconv.FormatFloat(value.Float, 'g', -1, 64)
	case sharedsql.ValueBytes:
		return fmt.Sprintf("X'%X'", value.Bytes)
	case sharedsql.ValueSQLiteText:
		return quotePreviewString(string(value.Bytes))
	case sharedsql.ValueSQLiteReal, sharedsql.ValueIntegerText:
		return value.String
	default:
		return quotePreviewString(value.String)
	}
}

func quotePreviewString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func (v *viewer) closeInspect() {
	if v.inspectCancel != nil {
		v.inspectCancel()
	}
	v.inspectCancel, v.inspectDone = nil, nil
	v.inspectOpen = false
	v.inspection, v.inspectErr = SchemaInspection{}, nil
	v.explorer.reset()
}

func (v *viewer) startInspect(ctx context.Context) bool {
	return v.startInspectSection(ctx, SchemaColumns)
}

// startInspectSection opens the structure view on one section.
func (v *viewer) startInspectSection(ctx context.Context, section SchemaSection) bool {
	i := v.selectedSchema()
	if i < 0 {
		return false
	}
	return v.startInspectItem(ctx, v.snapshot.Schema[i], section)
}

// startInspectItem opens the structure view for an explicit object, so a
// tab click keeps the open target even when the sidebar cursor moved.
func (v *viewer) startInspectItem(ctx context.Context, item SchemaItem, section SchemaSection) bool {
	i := slices.Index(v.snapshot.Schema, item)
	if i < 0 || v.inspect == nil || !inspectable(item) {
		return false
	}
	if !v.inspectOpen || v.inspectItem != i {
		v.relationshipDiagram, v.indexDiagram, v.diagramDepth = false, false, 1
	}
	v.closeInspect()
	v.closeBrowse()
	v.closeScopeDiagram()
	v.schemaRow, v.inspectItem, v.inspectOpen = i, i, true
	v.targetItem, v.targetOpen = item, true
	v.loadInspectSection(ctx, section)
	return true
}

func (v *viewer) loadInspectSection(ctx context.Context, section SchemaSection) {
	if v.inspect == nil || v.inspectItem < 0 || v.inspectItem >= len(v.snapshot.Schema) {
		return
	}
	if v.inspectCancel != nil {
		v.inspectCancel()
	}
	v.inspectSection = section
	v.inspection, v.inspectErr = SchemaInspection{}, nil
	inspectCtx, cancel := context.WithCancel(ctx)
	v.inspectCancel = cancel
	v.inspectDone = make(chan inspectResult, 1)
	done, inspect, item := v.inspectDone, v.inspect, v.snapshot.Schema[v.inspectItem]
	v.inspectWorkers.Add(1)
	go func() {
		defer v.inspectWorkers.Done()
		inspection, err := inspect(inspectCtx, item, section)
		done <- inspectResult{inspection, err}
	}()
}

func (v *viewer) finishInspect(result inspectResult) {
	v.inspectCancel()
	v.inspectCancel, v.inspectDone = nil, nil
	v.inspection, v.inspectErr = result.inspection, result.err
	if v.inspectErr == nil {
		v.finishPendingSchemaChoice()
	}
}

func (v *viewer) structureView() el.Div {
	item := v.snapshot.Schema[v.inspectItem]
	content := el.Div{Common: ui.Common{Key: "structure"}}
	content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: item.Name, S: "muted"}}})
	if v.explorer.back != nil {
		content.Children = append(content.Children, compactButton(ui.Button{
			Common: ui.Common{Key: "erd-back", Actions: &ui.Actions{Click: "erd-back"}},
			Text:   "← Back to diagram", Keys: []string{"esc"},
		}))
	}
	if v.snapshot.TableDiagram != nil && (v.inspectSection == SchemaIndexes || v.inspectSection == SchemaForeignKeys) {
		content.Children = append(content.Children, v.diagramSwitch())
	}
	if active, indexMode := v.activeTableDiagram(); active {
		content.Children = append(content.Children, v.tableDiagramContent(indexMode)...)
		return content
	}
	switch {
	case v.inspectDone != nil:
		content.Children = append(content.Children, ui.Text{Text: "Loading structure…"})
	case v.inspectErr != nil:
		content.Children = append(content.Children,
			ui.Text{Text: "Structure error: " + v.inspectErr.Error()},
			ui.Button{Common: ui.Common{Key: "retry"}, Text: "Retry structure"})
	case v.inspectSection == SchemaColumns:
		if len(v.inspection.Columns) == 0 {
			content.Children = append(content.Children, ui.Text{Text: "No columns or fields"})
		} else {
			content.Children = append(content.Children, structureColumnsTable(v.inspection.Columns))
		}
	case v.inspectSection == SchemaIndexes:
		if len(v.inspection.Indexes) == 0 {
			content.Children = append(content.Children, ui.Text{Text: "No indexes"})
		} else {
			content.Children = append(content.Children, structureIndexesTable(v.inspection.Indexes))
		}
	case v.inspectSection == SchemaForeignKeys:
		if len(v.inspection.ForeignKeys) == 0 {
			content.Children = append(content.Children, ui.Text{Text: "No foreign keys"})
		} else {
			content.Children = append(content.Children, structureForeignKeysTable(v.inspection.ForeignKeys))
		}
	}
	return content
}

func structureCell(text string) ui.TextCell {
	return ui.TextCell{Text: ui.T(text)}
}

func structureColumnsTable(columns []SchemaColumn) ui.Table {
	table := ui.Table{
		Common: ui.Common{Key: "structure-columns"},
		Cols: []ui.Column{
			{ID: "name", Head: ui.T("Column"), Mono: true, Priority: 6},
			{ID: "type", Head: ui.T("Type"), Mono: true, Priority: 5},
			{ID: "nullable", Head: ui.T("Nullable"), Priority: 3},
			{ID: "default", Head: ui.T("Default"), Mono: true, Priority: 2},
			{ID: "key", Head: ui.T("Key"), Priority: 4},
			{ID: "attributes", Head: ui.T("Attributes"), Priority: 1},
		},
	}
	for i, column := range columns {
		nullable := "NOT NULL"
		if column.Nullable {
			nullable = "NULL"
		}
		def := "—"
		if column.Default != nil {
			def = strconv.Quote(*column.Default)
		}
		key := ""
		if column.PrimaryKey > 0 {
			key = fmt.Sprintf("PK %d", column.PrimaryKey)
		}
		table.Rows = append(table.Rows, ui.TableRow{
			ID: fmt.Sprintf("column-%d-%s", i, column.Name),
			Cells: map[string]ui.Cell{
				"name":       structureCell(column.Name),
				"type":       structureCell(column.Type),
				"nullable":   structureCell(nullable),
				"default":    structureCell(def),
				"key":        structureCell(key),
				"attributes": structureCell(column.Attributes),
			},
		})
	}
	return table
}

func structureIndexesTable(indexes []SchemaIndex) ui.Table {
	table := ui.Table{
		Common: ui.Common{Key: "structure-indexes"},
		Cols: []ui.Column{
			{ID: "name", Head: ui.T("Index"), Mono: true, Priority: 5},
			{ID: "columns", Head: ui.T("Columns"), Mono: true, Priority: 4},
			{ID: "unique", Head: ui.T("Unique"), Priority: 2},
			{ID: "primary", Head: ui.T("Primary"), Priority: 1},
		},
	}
	for i, index := range indexes {
		unique, primary := "no", "no"
		if index.Unique {
			unique = "yes"
		}
		if index.PrimaryKey {
			primary = "yes"
		}
		table.Rows = append(table.Rows, ui.TableRow{
			ID: fmt.Sprintf("index-%d-%s", i, index.Name),
			Cells: map[string]ui.Cell{
				"name":    structureCell(index.Name),
				"columns": structureCell(strings.Join(index.Columns, ", ")),
				"unique":  structureCell(unique),
				"primary": structureCell(primary),
			},
		})
	}
	return table
}

func structureForeignKeysTable(keys []SchemaForeignKey) ui.Table {
	table := ui.Table{
		Common: ui.Common{Key: "structure-foreign-keys"},
		Cols: []ui.Column{
			{ID: "name", Head: ui.T("Foreign key"), Mono: true, Priority: 5},
			{ID: "columns", Head: ui.T("Columns"), Mono: true, Priority: 4},
			{ID: "references", Head: ui.T("References"), Mono: true, Priority: 3},
			{ID: "on-delete", Head: ui.T("On delete"), Priority: 1},
			{ID: "on-update", Head: ui.T("On update"), Priority: 1},
		},
	}
	for i, fk := range keys {
		reference := diagramName(fk.ReferenceTable)
		if reference == "" {
			reference = "(unknown referenced table)"
		}
		if fk.ReferenceSchema != "" {
			reference = diagramName(fk.ReferenceSchema) + " / " + reference
		}
		table.Rows = append(table.Rows, ui.TableRow{
			ID: fmt.Sprintf("foreign-key-%d-%s", i, fk.ID),
			Cells: map[string]ui.Cell{
				"name":       structureCell(fk.ID),
				"columns":    structureCell(strings.Join(fk.Columns, ", ")),
				"references": structureCell(reference + " (" + strings.Join(fk.ReferenceColumns, ", ") + ")"),
				"on-delete":  structureCell(fk.OnDelete),
				"on-update":  structureCell(fk.OnUpdate),
			},
		})
	}
	return table
}

func (v *viewer) logPageSize() int {
	if v.snapshot.QueryLogPageSize > 0 {
		return v.snapshot.QueryLogPageSize
	}
	return 10
}

func (v *viewer) moveLogPage(delta int) {
	if len(v.snapshot.QueryLog) == 0 {
		return
	}
	size := v.logPageSize()
	page := min(max(v.logRow/size+delta, 0), (len(v.snapshot.QueryLog)-1)/size)
	v.logRow = page * size
}

// remapLogSelection prevents a refresh from silently selecting a different
// statement. Exact duplicate entries have identical replay behavior.
func (v *viewer) remapLogSelection(entries []QueryLogEntry) {
	v.logGeneration++
	if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) {
		v.logRow = slices.Index(entries, v.snapshot.QueryLog[v.logRow])
	} else if len(entries) > 0 {
		// A refreshed log with the previous selection out of range starts
		// at its first entry instead of leaving nothing selected.
		v.logRow = 0
	} else if len(v.snapshot.QueryLog) == 0 && !v.logView {
		v.logRow = 0
	} else {
		v.logRow = -1
	}

}

func logActionKey(action string, generation uint64, row int) string {
	return fmt.Sprintf("%s-%d-%d", action, generation, row)
}

const (
	resultPageRows = 18
	resultPageCols = 6
	// paletteVisibleRows bounds the command list the overlay can show at once.
	paletteVisibleRows = 10
)

// gridColumns is how many data columns the result grid windows at once. Narrow
// panes show fewer so the visible columns fit a phone's width.
func gridHint(narrow bool, hint string) string {
	if narrow {
		return ""
	}
	return hint
}

func (v *viewer) gridColumns() int {
	if !v.narrow {
		return resultPageCols
	}
	switch {
	case v.viewportCols <= 0 || v.viewportCols < 54:
		return 2
	case v.viewportCols < 72:
		return 3
	case v.viewportCols < 86:
		return 4
	default:
		return 5
	}
}

// scrollWindow centers a bounded visible window on index: the selection
// stays visible while single steps move one cell, so rows and columns never
// jump by a whole page.
func scrollWindow(index, total, visible int) (int, int) {
	if total <= visible {
		return 0, max(0, total)
	}
	index = min(max(index, 0), total-1)
	start := min(max(index-visible/2, 0), total-visible)
	return start, start + visible
}

// resultGrid keeps both dimensions bounded while navigation exposes every cell.
// gridOptions carries the browse-only behavior of a result grid: sortable
// headers and the arrow on the sorted column. Query results pass none.
type gridOptions struct {
	Sortable bool
	Sort     *sharedsql.BrowseSort
	// Scroll renders a continuously moving window centered on the selected
	// cell instead of a page-aligned slice. TopRow and TopCol are the
	// requested window origins; the grid clamps them.
	Scroll         bool
	TopRow, TopCol int
	// PageCols caps the visible data columns; zero keeps resultPageCols.
	PageCols int
	// PagePrev and PageNext enable the database page buttons; Status is the
	// footer summary the database block draws on the right, Hint the mute
	// key legend on its left.
	PagePrev, PageNext bool
	Status             string
	Hint               string
	// Pager draws the Prev/Next row even when both sides are disabled, as
	// the TUI's browse pager always does.
	Pager bool
}

// resultGrid renders the visible window of a result set as a cell-selectable
// grid. Each cell carries its own click action and the selected cell is drawn
// with an accent ring.
func resultGrid(snapshot Snapshot, row, col, rowOffset int, options ...gridOptions) el.Div {
	var opts gridOptions
	if len(options) > 0 {
		opts = options[0]
	}
	grid := el.Div{Common: ui.Common{Key: "results", Role: "perk-results"}}
	if len(snapshot.Columns) == 0 {
		grid.Children = append(grid.Children, ui.Text{Text: "No result columns"})
		return grid
	}
	pageCols := opts.PageCols
	if pageCols <= 0 {
		pageCols = resultPageCols
	}
	col = min(max(col, 0), len(snapshot.Columns)-1)
	colStart, colEnd := col/pageCols*pageCols, 0
	if opts.Scroll {
		colStart, colEnd = scrollWindow(opts.TopCol, len(snapshot.Columns), pageCols)
	} else {
		colEnd = min(colStart+pageCols, len(snapshot.Columns))
	}

	head := el.Tr{Children: ui.Nodes(el.Th{Class: "perk-rownum", Text: "#"})}
	for j := colStart; j < colEnd; j++ {
		label := snapshot.Columns[j]
		if opts.Sort != nil && opts.Sort.Column == snapshot.Columns[j] {
			if opts.Sort.Descending {
				label += " ↓"
			} else {
				label += " ↑"
			}
		}
		header := el.Th{Common: ui.Common{Key: "head-" + strconv.Itoa(j), Aria: "Sort by " + snapshot.Columns[j]}, Class: "perk-head", Text: label}
		if opts.Sortable {
			header.Actions = &ui.Actions{Click: "sort-column"}
		}
		head.Children = append(head.Children, header)
	}
	body := el.Tbody{Common: ui.Common{Key: "body"}}
	if len(snapshot.Rows) > 0 {
		row = min(max(row, 0), len(snapshot.Rows)-1)
		start, end := row/resultPageRows*resultPageRows, 0
		if opts.Scroll {
			start, end = scrollWindow(opts.TopRow, len(snapshot.Rows), resultPageRows)
		} else {
			end = min(start+resultPageRows, len(snapshot.Rows))
		}
		for i := start; i < end; i++ {
			line := el.Tr{Common: ui.Common{Key: "row-" + strconv.Itoa(i)}, Children: ui.Nodes(el.Td{Class: "perk-rownum", Text: strconv.Itoa(rowOffset + i + 1)})}
			for j := colStart; j < colEnd; j++ {
				value := resultCell(snapshot, i, j)
				selected := i == row && j == col
				label := fmt.Sprintf("Row %d, column %d (%s): %s", rowOffset+i+1, j+1, snapshot.Columns[j], value)
				line.Children = append(line.Children, el.Td{
					Common: ui.Common{Key: "cell-" + strconv.Itoa(i) + "-" + strconv.Itoa(j), Aria: label, Actions: &ui.Actions{Click: "select-cell", DblClick: "open-detail"}},
					Class:  "perk-cell",
					Attrs:  map[string]any{"role": "gridcell", "aria-selected": selected, "data-row": i, "data-col": j},
					Text:   value,
				})
			}
			body.Children = append(body.Children, line)
		}
	} else {
		body.Children = append(body.Children, el.Tr{Children: ui.Nodes(el.Td{Attrs: map[string]any{"colspan": len(snapshot.Columns) + 1}, Text: "No rows"})})
	}
	table := el.Table{
		Common:   ui.Common{Key: "table"},
		Class:    "perk-grid",
		Attrs:    map[string]any{"role": "grid"},
		Children: ui.Nodes(el.Thead{Children: ui.Nodes(head)}, body),
	}
	grid.Children = append(grid.Children, table)

	if opts.Hint != "" || opts.Status != "" {
		grid.Children = append(grid.Children, ui.Row{
			Common:   ui.Common{Key: "status"},
			Justify:  ui.JustifyBetween,
			Align:    ui.AlignCenter,
			Wrap:     true,
			Children: tern.Nodes{ui.Text{Spans: []ui.Span{{T: opts.Hint, S: "muted"}}}, ui.Text{Spans: []ui.Span{{T: opts.Status, S: "muted"}}}},
		})
	}
	if opts.Pager || opts.PagePrev || opts.PageNext {
		grid.Children = append(grid.Children, ui.Row{
			Common:  ui.Common{Key: "pager"},
			Justify: ui.JustifyBetween,
			Align:   ui.AlignCenter,
			Children: tern.Nodes{
				compactButton(ui.Button{Common: ui.Common{Key: "prevpage"}, Text: "◀ Prev", Disabled: disabledUnless(opts.PagePrev)}),
				compactButton(ui.Button{Common: ui.Common{Key: "nextpage"}, Text: "Next ▶", Disabled: disabledUnless(opts.PageNext)}),
			},
		})
	}

	return grid
}

// disabledUnless disables a control unless enabled is true.
func disabledUnless(enabled bool) ui.Disabled {
	if enabled {
		return ui.Disabled{}
	}
	return ui.Off
}

// selectGridCell moves the browse or result cursor onto one visible grid
// cell, the way the cell's click action does, so a double-click acts on
// the cell it hit.
func (v *viewer) selectGridCell(row, col int) bool {
	if v.browseView {
		start, end := scrollWindow(v.browseRow, len(v.browseSnapshot.Rows), resultPageRows)
		colStart, colEnd := scrollWindow(v.browseCol, len(v.browseColumns), v.gridColumns())
		if row >= start && row < end && col >= colStart && col < colEnd {
			v.browseRow, v.browseCol, v.focus = row, col, 2
			return true
		}
		return false
	}
	if v.results {
		start, end := scrollWindow(v.resultRow, len(v.snapshot.Rows), resultPageRows)
		colStart, colEnd := scrollWindow(v.resultCol, len(v.snapshot.Columns), v.gridColumns())
		if row >= start && row < end && col >= colStart && col < colEnd {
			v.resultRow, v.resultCol, v.focus, v.results, v.logView = row, col, 2, true, false
			return true
		}
	}
	return false
}

// gridCellFromID reads the row and column a cell action targets from its
// canonical id ("...cell-<row>-<column>").
func gridCellFromID(id string) (row, col int, ok bool) {
	index := strings.LastIndex(id, "cell-")
	if index < 0 {
		return 0, 0, false
	}
	rowText, colText, found := strings.Cut(strings.TrimPrefix(id[index:], "cell-"), "-")
	row, rowErr := strconv.Atoi(rowText)
	col, colErr := strconv.Atoi(colText)
	return row, col, found && rowErr == nil && colErr == nil
}

// gridColumnFromID reads the column a header action targets from its id
// ("...head-<column>").
func gridColumnFromID(id string) (int, bool) {
	index := strings.LastIndex(id, "head-")
	if index < 0 {
		return 0, false
	}
	col, err := strconv.Atoi(strings.TrimPrefix(id[index:], "head-"))
	return col, err == nil
}

// resultCell describes the supplied display value, not the untruncated source.
// Values render as the TUI table renders them; only a known SQL NULL becomes
// the word NULL, so ordinary text stays unquoted.
func resultCell(snapshot Snapshot, row, col int) string {
	if row >= len(snapshot.Rows) || col >= len(snapshot.Rows[row]) {
		return "(unavailable)"
	}
	if row < len(snapshot.Nulls) && col < len(snapshot.Nulls[row]) && snapshot.Nulls[row][col] {
		return "NULL"
	}
	value := snapshot.Rows[row][col]
	for i, offset, cutoff := 0, 0, 0; offset < len(value); i++ {
		if i == 299 {
			cutoff = offset
		}
		if i == 300 {
			value = value[:cutoff] + "…"
			break
		}
		_, size := utf8.DecodeRuneInString(value[offset:])
		offset += size
	}
	return value
}

func (v *viewer) start(ctx context.Context, query queryFunc, confirmed bool) {
	statement := string(v.draft)
	if from, to := v.selection(); from < to {
		// A highlighted editor range runs on its own, matching the TUI's
		// "run selection" behavior; an empty selection runs the whole draft.
		statement = string(v.draft[from:to])
	}
	if confirmed {
		statement = v.confirm
	}
	v.startStatement(ctx, query, statement, confirmed)
}

func (v *viewer) startStatement(ctx context.Context, query queryFunc, statement string, confirmed bool) {
	if v.cancel != nil || !confirmed && v.confirm != "" {
		return
	}
	v.explainStatement, v.explainChoices = "", nil
	if strings.TrimSpace(statement) == "" {
		v.message = "Enter a statement to run"
		return
	}
	v.confirm = ""
	v.message = "Running query…"
	queryCtx, cancel := context.WithCancel(ctx)
	v.cancel = cancel
	v.cancelling = false
	v.done = make(chan queryResult, 1)
	done := v.done
	go func() {
		snapshot, err := query(queryCtx, statement, confirmed)
		done <- queryResult{snapshot, err, statement}
	}()
}

func (v *viewer) finish(result queryResult) {
	v.cancel()
	v.cancel = nil
	v.done = nil
	fresh := result.snapshot.Revision >= v.snapshot.Revision
	if fresh {
		v.snapshot.History = result.snapshot.History
		v.remapLogSelection(result.snapshot.QueryLog)
		v.remapNotificationSelection(result.snapshot.Notifications)
		v.snapshot.QueryLog = result.snapshot.QueryLog
		v.snapshot.Notifications = result.snapshot.Notifications
		v.snapshot.NotificationPopup = result.snapshot.NotificationPopup
		v.snapshot.NotificationPopupGeneration = result.snapshot.NotificationPopupGeneration
		v.snapshot.Revision = result.snapshot.Revision
	}
	v.historyIndex = 0
	switch {
	case v.cancelling && errors.Is(result.err, ErrConfirmationRequired):
		v.message = "Cancelled"
	case errors.Is(result.err, ErrConfirmationRequired):
		v.confirm = result.statement
		v.message = "Confirmation required"
	case result.err != nil:
		v.message = result.err.Error()
	default:
		if fresh {
			v.remapChatSnapshot(result.snapshot)
			v.snapshot = result.snapshot
			v.syncExplainPlan()
			if !v.snapshot.Chat.Enabled && (v.chatView || v.chatHidden || v.focus == 10 || v.focus == 11) {
				v.chatView, v.chatHidden = false, false
				if v.focus == 10 || v.focus == 11 {
					v.focus = 0
				}
			}
		}
		v.resultRow = 0
		v.resultCol = 0
		if !v.chatView {
			v.results, v.logView, v.browseView = true, false, false
			if v.focus != 0 && !(v.narrow && v.chatFocused()) {
				v.focus = 2
			}
		}
		v.message = ""
	}
}

func (v *viewer) stop() {
	v.closeInspect()
	v.closeBrowse()
	v.closeScopeDiagram()
	if v.cancel != nil {
		v.cancel()
		<-v.done
		v.cancel = nil
		v.done = nil
	}
	// Older, superseded inspections can still be returning after cancellation.
	// Do not release the database service while any of them is using it.
	v.inspectWorkers.Wait()
	v.browseWorkers.Wait()
	v.browseWriteWorkers.Wait()
	v.scopeWorkers.Wait()
}

func (v *viewer) recordUndo(from, to, inserted int) {
	if len(v.undo) == 100 {
		copy(v.undo, v.undo[1:])
		v.undo = v.undo[:99]
	}
	v.undo = append(v.undo, editorUndo{from: from, inserted: inserted, deleted: append([]rune(nil), v.draft[from:to]...), cursor: v.cursor})
	v.redo = nil
}

func (v *viewer) applyEditHistory(from, to *[]editorUndo) bool {
	v.verticalColumnSet = false
	if len(*from) == 0 {
		return false
	}
	last := len(*from) - 1
	change := (*from)[last]
	(*from)[last] = editorUndo{}
	*from = (*from)[:last]
	end := change.from + change.inserted
	inverse := editorUndo{
		from: change.from, inserted: len(change.deleted),
		deleted: append([]rune(nil), v.draft[change.from:end]...), cursor: v.cursor,
	}
	next := make([]rune, 0, len(v.draft)-change.inserted+len(change.deleted))
	next = append(next, v.draft[:change.from]...)
	next = append(next, change.deleted...)
	next = append(next, v.draft[end:]...)
	*to = append(*to, inverse)
	v.draft, v.cursor, v.confirm = next, change.cursor, ""
	v.selecting = false
	return true
}

func (v *viewer) undoEdit() bool { return v.applyEditHistory(&v.undo, &v.redo) }
func (v *viewer) redoEdit() bool { return v.applyEditHistory(&v.redo, &v.undo) }

func (v *viewer) selection() (int, int) {
	if v.selecting {
		return min(v.anchor, v.cursor), max(v.anchor, v.cursor)
	}
	return v.cursor, v.cursor
}

func (v *viewer) replaceSelection(text []rune) {
	v.verticalColumnSet = false
	from, to := v.selection()
	if from == to && len(text) == 0 {
		return
	}
	v.recordUndo(from, to, len(text))
	oldLen := len(v.draft)
	delta := len(text) - (to - from)
	if delta > 0 {
		v.draft = append(v.draft, make([]rune, delta)...)
	}
	copy(v.draft[from+len(text):], v.draft[to:oldLen])
	copy(v.draft[from:], text)
	v.draft = v.draft[:oldLen+delta]
	v.cursor, v.selecting, v.confirm = from+len(text), false, ""
}

func (v *viewer) insert(text string) {
	if text != "" {
		v.replaceSelection([]rune(text))
	}
}

func (v *viewer) loadLogQuery() bool {
	if v.logRow < 0 || v.logRow >= len(v.snapshot.QueryLog) || !v.snapshot.QueryLog[v.logRow].Replayable {
		return false
	}
	v.chatView, v.notificationsOpen, v.browseView, v.logView = false, false, false, false
	if v.inspectOpen {
		v.closeInspect()
	}
	if v.scopeOpen {
		v.closeScopeDiagram()
	}
	v.loadStatement(v.snapshot.QueryLog[v.logRow].Statement)
	v.message = "Query loaded; Next query restores the previous draft"
	return true
}

func (v *viewer) loadStatement(statement string) {
	v.verticalColumnSet = false
	v.displacedDrafts = append(v.displacedDrafts, savedDraft{
		draft: v.draft, cursor: v.cursor, undo: v.undo, redo: v.redo, historyIndex: v.historyIndex,
		historyDraft: v.historyDraft, historyCursor: v.historyCursor,
		historyUndo: v.historyUndo, historyRedo: v.historyRedo, historyActive: v.historyActive,
	})
	v.draft = []rune(statement)
	v.cursor = len(v.draft)
	v.undo, v.redo = nil, nil
	v.historyUndo, v.historyRedo = nil, nil
	v.historyIndex, v.historyDraft, v.historyCursor, v.historyActive = 0, "", 0, false
	v.focus, v.confirm = 0, ""
	v.selecting = false
}

// explainEditorStatement returns the highlighted editor range when present,
// otherwise the whole draft, matching the TUI's explain shortcut.
func (v *viewer) explainEditorStatement() string {
	if from, to := v.selection(); from < to {
		return string(v.draft[from:to])
	}
	return string(v.draft)
}

func (v *viewer) openExplain(statement string) {
	v.closeCompletion()
	v.explainStatement, v.explainChoices, v.explainChoice = "", nil, 0
	if v.cancel != nil || v.confirm != "" {
		v.message = "Finish the current query first"
		return
	}
	if v.snapshot.ExplainOptions != nil {
		v.explainChoices = v.snapshot.ExplainOptions(statement)
	}
	if len(v.explainChoices) == 0 {
		v.message = "Explain is unavailable for this statement"
		return
	}
	v.explainStatement = statement
	v.message = ""
}

// chooseExplain runs the selected explain mode asynchronously and shows the
// resulting plan in the result area.
func (v *viewer) chooseExplain(ctx context.Context, index int) bool {
	if index < 0 || index >= len(v.explainChoices) {
		return false
	}
	statement := v.explainStatement
	mode := v.explainChoices[index]
	v.explainStatement, v.explainChoices = "", nil
	v.startExplain(ctx, statement, mode)
	return true
}

func (v *viewer) historyMove(older bool) {
	v.verticalColumnSet = false
	v.selecting = false
	if older && v.historyIndex >= len(v.snapshot.History) ||
		!older && v.historyIndex == 0 && !v.historyActive && len(v.displacedDrafts) == 0 {
		return
	}
	if !older && v.historyIndex == 0 && !v.historyActive && len(v.displacedDrafts) > 0 {
		last := len(v.displacedDrafts) - 1
		saved := v.displacedDrafts[last]
		v.displacedDrafts[last] = savedDraft{}
		v.displacedDrafts = v.displacedDrafts[:last]
		v.draft, v.cursor, v.undo, v.redo = saved.draft, saved.cursor, saved.undo, saved.redo
		v.historyIndex = min(saved.historyIndex, len(v.snapshot.History))
		v.historyDraft, v.historyCursor, v.historyActive = saved.historyDraft, saved.historyCursor, saved.historyActive
		v.historyUndo, v.historyRedo = saved.historyUndo, saved.historyRedo
		v.confirm = ""
		return
	}
	if older {
		if v.historyIndex >= len(v.snapshot.History) {
			return
		}
		if !v.historyActive {
			v.historyDraft, v.historyCursor = string(v.draft), v.cursor
			v.historyUndo, v.historyRedo = v.undo, v.redo
			v.historyActive = true
		}
		v.historyIndex++
	} else {
		if v.historyIndex == 0 && !v.historyActive {
			return
		}
		if v.historyIndex > 0 {
			v.historyIndex--
		}
	}
	if v.historyIndex == 0 {
		v.draft, v.cursor = []rune(v.historyDraft), v.historyCursor
		v.undo, v.redo = v.historyUndo, v.historyRedo
		v.historyUndo, v.historyRedo = nil, nil
		v.historyDraft = ""
		v.historyActive = false
	} else {
		v.undo, v.redo = nil, nil
		v.draft = []rune(v.snapshot.History[v.historyIndex-1])
		v.cursor = len(v.draft)
	}
	v.confirm = ""
}

func (v *viewer) lineBoundary(end bool) int {
	pos := v.cursor
	if end {
		for pos < len(v.draft) && v.draft[pos] != '\n' {
			pos++
		}
	} else {
		for pos > 0 && v.draft[pos-1] != '\n' {
			pos--
		}
	}
	return pos
}

// wordBoundary skips whitespace and then one word or punctuation run. Unicode
// marks belong to words so a decomposed identifier is not split by navigation.
func (v *viewer) wordBoundary(right bool) int {
	return wordBoundaryIn(v.draft, v.cursor, right)
}

// wordBoundaryIn moves the caret by one word inside text.
func wordBoundaryIn(text []rune, cursor int, right bool) int {
	class := func(r rune) int {
		switch {
		case unicode.IsSpace(r):
			return 0
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsMark(r), r == '_':
			return 1
		default:
			return 2
		}
	}
	pos := cursor
	if right {
		for pos < len(text) && class(text[pos]) == 0 {
			pos++
		}
		if pos < len(text) {
			kind := class(text[pos])
			for pos < len(text) && class(text[pos]) == kind {
				pos++
			}
		}
	} else {
		for pos > 0 && class(text[pos-1]) == 0 {
			pos--
		}
		if pos > 0 {
			kind := class(text[pos-1])
			for pos > 0 && class(text[pos-1]) == kind {
				pos--
			}
		}
	}
	return pos
}

func (v *viewer) moveLine(down bool) {
	start := v.cursor
	for start > 0 && v.draft[start-1] != '\n' {
		start--
	}
	if !v.verticalColumnSet {
		v.verticalColumn = v.cursor - start
		v.verticalColumnSet = true
	}
	if down {
		end := v.cursor
		for end < len(v.draft) && v.draft[end] != '\n' {
			end++
		}
		if end == len(v.draft) {
			return
		}
		start = end + 1
	} else {
		if start == 0 {
			return
		}
		end := start - 1
		start = end
		for start > 0 && v.draft[start-1] != '\n' {
			start--
		}
	}
	end := start
	for end < len(v.draft) && v.draft[end] != '\n' {
		end++
	}
	v.cursor = min(start+v.verticalColumn, end)
}

// vimEditing reports whether the focused control is a text field vim mode
// owns, so insert mode belongs there.
func (v *viewer) vimEditing() bool {
	if v.writeFocused && v.browseWrite != nil && !v.browseWrite.Saving && !v.browseWrite.Confirming {
		return true
	}
	return v.focus == 0 || v.focus == 4 || v.focus == 5
}

// vimLabel is the mode label a vim-owned input carries; Tern then leaves
// every key to the program. Empty turns native editing back on.
func (v *viewer) vimLabel() string {
	if !v.vimMode {
		return ""
	}
	if v.vimInsert {
		return "insert"
	}
	return "normal"
}

// toggleVimMode switches the focused text field between normal and insert.
// It keeps Tern's caret in both modes.
func (v *viewer) toggleVimMode() {
	if !v.vimMode {
		return
	}
	editing := v.vimEditing()
	v.vimInsert = !v.vimInsert
	if v.vimInsert {
		if !editing {
			v.chatView, v.focus = false, 0
		}
		// The badge is a button; put the caret back in the field it switched.
		if id := v.focusTarget(); id != "" {
			v.focusRequest = &id
		}
	}
}

// vimField is a single-line value vim mode edits itself. commit stores the
// text and caret; value selects a write column's VALUE mode, so moving the
// caret in normal mode never turns a DEFAULT or NULL column into a value.
type vimField struct {
	text   []rune
	cursor int
	commit func([]rune, int)
	value  func()
}

// vimFieldTarget reports the single-line field vim mode may edit right now.
func (v *viewer) vimFieldTarget() (vimField, bool) {
	switch v.focus {
	case 4:
		return vimField{text: v.filter, cursor: v.filterCursor, commit: func(text []rune, cursor int) {
			v.filter, v.filterCursor = text, cursor
		}}, true
	case 5:
		return vimField{text: v.browseFilterValue, cursor: v.browseFilterCursor, commit: func(text []rune, cursor int) {
			v.browseFilterValue, v.browseFilterCursor = text, cursor
		}}, true
	}
	state := v.browseWrite
	if !v.writeFocused || state == nil || state.Saving || state.Confirming {
		return vimField{}, false
	}
	index := state.Focus
	if index < 0 || index >= len(state.Values) {
		return vimField{}, false
	}
	return vimField{
		text:   []rune(state.Values[index]),
		cursor: state.Cursors[index],
		commit: func(text []rune, cursor int) {
			state.Values[index], state.Cursors[index] = string(text), cursor
		},
		value: func() {
			state.Nulls[index] = false
			if state.Defaults != nil {
				state.Defaults[index] = false
			}
		},
	}, true
}

// vimFieldKey applies one key to the focused single-line field. Tab and Enter
// keep their focus meaning, so they are left to the caller.
var emptyFocus = ""

func (v *viewer) vimFieldKey(key tern.Key) bool {
	field, ok := v.vimFieldTarget()
	if !ok {
		return false
	}
	if key.Is("tab") || key.Is("shift+tab") || key.Is("enter") {
		v.vimInsert = false
		return false
	}
	if v.vimInsert {
		if key.Is("escape") {
			v.vimInsert = false
			return true
		}
		switch {
		case key.Is("left"):
			field.cursor = max(0, field.cursor-1)
		case key.Is("right"):
			field.cursor = min(len(field.text), field.cursor+1)
		case key.Is("home"), key.Is("ctrl+a"):
			field.cursor = 0
		case key.Is("end"), key.Is("ctrl+e"):
			field.cursor = len(field.text)
		case key.Is("backspace"):
			if field.cursor > 0 {
				field.text = append(field.text[:field.cursor-1], field.text[field.cursor:]...)
				field.cursor--
			}
		case key.Is("delete"):
			if field.cursor < len(field.text) {
				field.text = append(field.text[:field.cursor], field.text[field.cursor+1:]...)
			}
		case key.Name == "paste" || key.Text != "" && !key.Ctrl && !key.Alt && !key.Meta:
			inserted := []rune(key.Text)
			rest := append([]rune(nil), field.text[field.cursor:]...)
			field.text = append(field.text[:field.cursor], inserted...)
			field.text = append(field.text, rest...)
			field.cursor += len(inserted)
			if field.value != nil {
				field.value()
			}
		default:
			return false
		}
		field.commit(field.text, field.cursor)
		return true
	}
	if key.Ctrl || key.Alt || key.Meta {
		return false
	}
	if key.Is("escape") {
		// Normal-mode Escape leaves a filter the way the CLI does: the filter
		// stays applied but stops owning the keyboard. A write-form field keeps
		// the app's Escape meaning, which cancels the form.
		switch v.focus {
		case 4:
			v.focus = 1
			v.focusRequest = &emptyFocus
			return true
		case 5:
			v.focus = 2
			v.focusRequest = &emptyFocus
			return true
		}
		return false
	}
	switch {
	case key.Is("i"):
		v.vimInsert = true
	case key.Is("a"):
		field.cursor = min(len(field.text), field.cursor+1)
		v.vimInsert = true
	case key.Is("I"), key.Is("0"), key.Is("home"):
		field.cursor = 0
		if key.Is("I") {
			v.vimInsert = true
		}
	case key.Is("A"), key.Is("$"), key.Is("end"):
		field.cursor = len(field.text)
		if key.Is("A") {
			v.vimInsert = true
		}
	case key.Is("h"), key.Is("left"):
		field.cursor = max(0, field.cursor-1)
	case key.Is("l"), key.Is("right"):
		field.cursor = min(len(field.text), field.cursor+1)
	case key.Is("w"):
		field.cursor = wordBoundaryIn(field.text, field.cursor, true)
	case key.Is("b"):
		field.cursor = wordBoundaryIn(field.text, field.cursor, false)
	case key.Is("x"):
		if field.cursor < len(field.text) {
			field.text = append(field.text[:field.cursor], field.text[field.cursor+1:]...)
			if field.value != nil {
				field.value()
			}
		}
	}
	if v.vimInsert && field.value != nil {
		// i, a, I and A type into the column from now on.
		field.value()
	}
	// Normal mode never types: every remaining plain key stops here.
	field.commit(field.text, field.cursor)
	return true
}

// vimNormalKey applies one normal-mode command to the query draft. It reports
// whether the key was a command; plain keys it does not know are consumed by
// the caller so normal mode never types.
func (v *viewer) vimNormalKey(key tern.Key) bool {
	if key.Ctrl || key.Alt || key.Meta {
		return false
	}
	switch {
	case key.Is("i"):
		v.vimInsert = true
	case key.Is("a"):
		if v.cursor < len(v.draft) {
			v.cursor++
		}
		v.vimInsert = true
	case key.Is("I"):
		v.cursor = v.lineBoundary(false)
		v.vimInsert = true
	case key.Is("A"):
		v.cursor = v.lineBoundary(true)
		v.vimInsert = true
	case key.Is("o"):
		v.cursor = v.lineBoundary(true)
		v.insert("\n")
		v.vimInsert = true
	case key.Is("O"):
		start := v.lineBoundary(false)
		v.insert("\n")
		v.cursor = start
		v.vimInsert = true
	case key.Is("h"), key.Is("left"):
		v.cursor = max(0, v.cursor-1)
	case key.Is("l"), key.Is("right"):
		v.cursor = min(len(v.draft), v.cursor+1)
	case key.Is("k"), key.Is("up"):
		v.moveLine(false)
	case key.Is("j"), key.Is("down"):
		v.moveLine(true)
	case key.Is("0"), key.Is("home"):
		v.cursor = v.lineBoundary(false)
	case key.Is("$"), key.Is("end"):
		v.cursor = v.lineBoundary(true)
	case key.Is("w"):
		v.cursor = v.wordBoundary(true)
	case key.Is("b"):
		v.cursor = v.wordBoundary(false)
	case key.Is("x"):
		if v.cursor < len(v.draft) {
			v.anchor, v.selecting = v.cursor, true
			v.cursor++
			v.replaceSelection(nil)
		}
	default:
		return false
	}
	v.selecting = false
	return true
}

func (v *viewer) key(key tern.Key) bool {
	if v.focus != 0 || key.Ctrl || key.Alt || key.Meta || key.Name != "up" && key.Name != "down" {
		v.verticalColumnSet = false
	}
	if v.vimMode && v.vimFieldKey(key) {
		return true
	}
	if v.focus == 4 || v.focus == 5 {
		text, cursor := &v.filter, &v.filterCursor
		if v.focus == 5 {
			text, cursor = &v.browseFilterValue, &v.browseFilterCursor
		}
		switch {
		case key.Is("tab"), key.Is("shift+tab"), key.Is("enter"):
			if v.focus == 5 {
				v.focus = 2
			} else {
				v.focus = 1
			}
		case key.Is("left"):
			*cursor = max(0, *cursor-1)
		case key.Is("right"):
			*cursor = min(len(*text), *cursor+1)
		case key.Is("home"), key.Is("ctrl+a"), key.Is("ctrl+home"):
			*cursor = 0
		case key.Is("end"), key.Is("ctrl+e"), key.Is("ctrl+end"):
			*cursor = len(*text)
		case key.Is("backspace"):
			if *cursor > 0 {
				*text = append((*text)[:*cursor-1], (*text)[*cursor:]...)
				*cursor--
			}
		case key.Is("delete"):
			if *cursor < len(*text) {
				*text = append((*text)[:*cursor], (*text)[*cursor+1:]...)
			}
		case key.Name == "paste" || key.Text != "" && !key.Ctrl && !key.Alt && !key.Meta:
			inserted := []rune(key.Text)
			*text = append(*text, make([]rune, len(inserted))...)
			copy((*text)[*cursor+len(inserted):], (*text)[*cursor:len(*text)-len(inserted)])
			copy((*text)[*cursor:], inserted)
			*cursor += len(inserted)
		default:
			return false
		}
		return true
	}
	if v.focus == 1 && key.Is("/") {
		v.focus = 4
		if v.vimMode {
			v.vimInsert = true
		}
		return true
	}
	if key.Is("tab") || key.Is("shift+tab") {
		back := key.Is("shift+tab")
		if v.chatFocused() {
			// Chat is pane 4; leave it to the next or previous numbered pane.
			if back {
				v.paneFocus(3)
			} else {
				v.paneFocus(1)
			}
			return true
		}
		switch {
		case v.scopeOpen && v.focus == 1 && !back:
			v.focus = 9
		case v.scopeOpen && v.focus == 2 && back:
			v.focus = 9
		case v.focus == 9 && back:
			v.focus = 1
		case v.focus == 9:
			v.focus = 2
		case back:
			// The panes run 1, 2, 3, 4 when chat is docked; the editor and
			// the results grid are the workspace pane's two states, never
			// extra stops.
			switch v.focus {
			case 1:
				if v.chatDockVisible() {
					v.openChat()
					return true
				}
				v.focus = 3
			case 3:
				v.focus = 2
			default:
				v.focus = 1
			}
		default:
			switch v.focus {
			case 1:
				v.focus = 2
			case 3:
				if v.chatDockVisible() {
					v.openChat()
					return true
				}
				v.focus = 1
			default:
				v.focus = 3
			}
		}
		if v.focus > 0 {
			v.focusPane(v.focus)
		}
		if v.narrow {
			switch {
			case v.chatFocused():
				v.narrowPane = narrowPaneChat
			case v.focus == 1 || v.focus == 4:
				v.narrowPane = narrowPaneDatabases
			case v.focus == 3:
				v.narrowPane = narrowPaneQueryLog
			default:
				v.narrowPane = narrowPaneWorkspace
			}
		}
		return true
	}
	if v.focus == 0 && v.vimMode {
		if v.vimInsert {
			if key.Is("escape") {
				v.vimInsert = false
				return true
			}
		} else {
			if v.planShortcut(key) {
				return true
			}
			if v.vimNormalKey(key) {
				return true
			}
			// Normal mode never types: plain keys stop here.
			return !(key.Ctrl || key.Alt || key.Meta)
		}
	}
	if v.focus != 0 {
		if v.focus == 1 && (key.Is("up") || key.Is("k") || key.Is("down") || key.Is("j")) {
			matches := v.schemaMatches()
			if len(matches) == 0 {
				return true
			}
			pos := 0
			for i, index := range matches {
				if index == v.schemaRow {
					pos = i
					break
				}
			}
			if key.Is("up") || key.Is("k") {
				pos = max(0, pos-1)
			} else {
				pos = min(len(matches)-1, pos+1)
			}
			v.schemaRow = matches[pos]
			return true
		}
		if v.planActive() && v.focus == 2 && v.planKey(key) {
			return true
		}
		row, count := &v.schemaRow, len(v.snapshot.Schema)
		if v.logView {
			row, count = &v.logRow, len(v.snapshot.QueryLog)
		} else if v.results {
			row, count = &v.resultRow, len(v.snapshot.Rows)
		}
		switch {
		case v.logView && key.Is("enter"):
			return v.openLogDetail()
		case v.logView && key.Is("l"):
			return v.loadLogQuery()
		case v.logView && key.Is("e"):
			if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) && v.snapshot.QueryLog[v.logRow].Replayable {
				v.openExplain(v.snapshot.QueryLog[v.logRow].Statement)
				return true
			}
			return false
		case v.results && !v.logView && key.Is("enter"):
			return v.openCellDetail()
		case v.logView && (key.Is("p") || key.Is("page_up")):
			v.moveLogPage(-1)
			return true
		case v.logView && (key.Is("n") || key.Is("page_down")):
			v.moveLogPage(1)
			return true
		case v.logView && key.Is("home"):
			v.logRow = 0
			return true
		case v.logView && key.Is("end"):
			v.logRow = max(0, len(v.snapshot.QueryLog)-1)
			return true
		case v.results && !v.logView && key.Is("ctrl+home"):
			v.resultRow, v.resultCol = 0, 0
			return true
		case v.results && !v.logView && key.Is("ctrl+end"):
			v.resultRow = max(0, len(v.snapshot.Rows)-1)
			v.resultCol = max(0, len(v.snapshot.Columns)-1)
			return true
		case v.results && !v.logView && key.Is("home"):
			v.resultCol = 0
			return true
		case v.results && !v.logView && key.Is("end"):
			v.resultCol = max(0, len(v.snapshot.Columns)-1)
			return true
		case v.results && !v.logView && (key.Is("page_up") || key.Is("page_down")):
			delta := -resultPageRows
			if key.Is("page_down") {
				delta = resultPageRows
			}
			v.resultRow = min(max(0, v.resultRow+delta), max(0, len(v.snapshot.Rows)-1))
			return true
		case v.results && !v.logView && (key.Is("left") || key.Is("h")):
			v.resultCol = max(0, v.resultCol-1)
			return true
		case v.results && !v.logView && (key.Is("right") || key.Is("l")):
			v.resultCol = min(max(0, len(v.snapshot.Columns)-1), v.resultCol+1)
			return true
		case key.Is("up"), key.Is("k"):
			if *row > 0 {
				*row--
			}
			return true
		case key.Is("down"), key.Is("j"):
			if *row+1 < count {
				*row++
			}
			return true
		}
		return false
	}
	if key.Ctrl && !key.Alt && !key.Meta {
		switch key.Name {
		case "left", "right", "home", "end":
			if key.Shift {
				if !v.selecting {
					v.anchor, v.selecting = v.cursor, true
				}
			} else {
				from, to := v.selection()
				if from != to {
					if key.Name == "left" {
						v.cursor = from
					} else if key.Name == "right" {
						v.cursor = to
					}
				}
				v.selecting = false
			}
			switch key.Name {
			case "left":
				v.cursor = v.wordBoundary(false)
			case "right":
				v.cursor = v.wordBoundary(true)
			case "home":
				v.cursor = 0
			case "end":
				v.cursor = len(v.draft)
			}
			return true
		}
	}
	if key.Shift && !key.Ctrl && !key.Alt && !key.Meta {
		switch key.Name {
		case "left", "right", "up", "down", "home", "end":
			if !v.selecting {
				v.anchor, v.selecting = v.cursor, true
			}
			switch key.Name {
			case "left":
				v.cursor = max(0, v.cursor-1)
			case "right":
				v.cursor = min(len(v.draft), v.cursor+1)
			case "up":
				v.moveLine(false)
			case "down":
				v.moveLine(true)
			case "home":
				v.cursor = v.lineBoundary(false)
			case "end":
				v.cursor = v.lineBoundary(true)
			}
			return true
		}
	}
	switch {
	case key.Is("ctrl+z"):
		return v.undoEdit()
	case key.Is("ctrl+shift+z"), key.Is("ctrl+y"):
		return v.redoEdit()
	case key.Is("ctrl+p"):
		v.historyMove(true)
	case key.Is("ctrl+n"):
		v.historyMove(false)
	case key.Is("up"):
		v.moveLine(false)
		v.selecting = false
	case key.Is("down"):
		v.moveLine(true)
		v.selecting = false
	case key.Is("left"):
		from, to := v.selection()
		if from != to {
			v.cursor = from
		} else {
			v.cursor = max(0, v.cursor-1)
		}
		v.selecting = false
	case key.Is("right"):
		from, to := v.selection()
		if from != to {
			v.cursor = to
		} else {
			v.cursor = min(len(v.draft), v.cursor+1)
		}
		v.selecting = false
	case key.Is("home"), key.Is("ctrl+a"):
		v.cursor, v.selecting = v.lineBoundary(false), false
	case key.Is("end"), key.Is("ctrl+e"):
		v.cursor, v.selecting = v.lineBoundary(true), false
	case key.Is("ctrl+home"):
		v.cursor, v.selecting = 0, false
	case key.Is("ctrl+end"):
		v.cursor, v.selecting = len(v.draft), false
	case key.Is("backspace"):
		from, to := v.selection()
		if from != to {
			v.replaceSelection(nil)
		} else if v.cursor > 0 {
			v.anchor, v.selecting = v.cursor-1, true
			v.replaceSelection(nil)
		}
	case key.Is("delete"):
		from, to := v.selection()
		if from != to {
			v.replaceSelection(nil)
		} else if v.cursor < len(v.draft) {
			v.anchor, v.selecting = v.cursor+1, true
			v.replaceSelection(nil)
		}
	case key.Is("enter"):
		v.insert("\n")
	case key.Name == "paste" || key.Text != "" && !key.Ctrl && !key.Alt && !key.Meta:
		v.insert(key.Text)
	default:
		return false
	}
	return true
}

// runeOffset converts a UTF-16 boundary to a rune offset.
func runeOffset(text []rune, units int) (int, bool) {
	if units < 0 {
		return 0, false
	}
	for i, r := range text {
		if units == 0 {
			return i, true
		}
		units--
		if r > 0xffff {
			units--
		}
		if units < 0 {
			return 0, false
		}
	}
	return len(text), units == 0
}

func (v *viewer) editBrowseFilter(e *tern.Edit) bool {
	if !v.browseView || e.Len != len(utf16.Encode(v.browseFilterValue)) {
		return false
	}
	from, ok := runeOffset(v.browseFilterValue, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(v.browseFilterValue, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), v.browseFilterValue[:from]...), []rune(e.Text)...), v.browseFilterValue[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	v.browseFilterValue, v.browseFilterCursor, v.focus = next, cursor, 5
	return true
}

// editBrowseWriteField applies one native editor update to an open write
// field and moves it to the VALUE state.
// writeFieldKey applies typing and caret keys to the focused write field:
// Tern delivers field text as keys, and the program owns the text.
func (v *viewer) writeFieldKey(e tern.Key) bool {
	state := v.browseWrite
	if state == nil || state.Saving || state.Confirming || state.Focus < 0 || state.Focus >= len(state.Values) {
		return false
	}
	if e.Ctrl || e.Alt || e.Meta {
		return false
	}
	runes := []rune(state.Values[state.Focus])
	cursor := min(max(state.Cursors[state.Focus], 0), len(runes))
	switch {
	case e.Text != "":
		runes = append(runes[:cursor], append([]rune(e.Text), runes[cursor:]...)...)
		cursor += len([]rune(e.Text))
	case e.Is("backspace"):
		if cursor > 0 {
			runes = append(runes[:cursor-1], runes[cursor:]...)
			cursor--
		}
	case e.Is("delete"):
		if cursor < len(runes) {
			runes = append(runes[:cursor], runes[cursor+1:]...)
		}
	case e.Is("left"):
		cursor--
	case e.Is("right"):
		cursor++
	case e.Is("home"):
		cursor = 0
	case e.Is("end"):
		cursor = len(runes)
	default:
		return false
	}
	state.Values[state.Focus], state.Cursors[state.Focus] = string(runes), cursor
	state.Nulls[state.Focus] = false
	if state.Defaults != nil {
		state.Defaults[state.Focus] = false
	}
	return true
}

// editCellValue applies Tern's editor edit to the cell modal's value.
func (v *viewer) editCellValue(e *tern.Edit) bool {
	state := v.browseWrite
	if state == nil || !v.cellEditOpen() || len(state.Values) == 0 {
		return false
	}
	text := []rune(state.Values[0])
	if e.Len != len(utf16.Encode(text)) {
		return false
	}
	from, ok := runeOffset(text, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(text, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), text[:from]...), []rune(e.Text)...), text[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	state.Values[0], state.Cursors[0] = string(next), cursor
	state.Nulls[0] = false
	return true
}

func (v *viewer) editBrowseWriteField(e *tern.Edit) bool {
	state := v.browseWrite
	if state == nil || state.Saving || state.Confirming {
		return false
	}
	index, err := strconv.Atoi(strings.TrimPrefix(e.ID, "main.browse.write-field-"))
	if err != nil || index < 0 || index >= len(state.Values) {
		return false
	}
	text := []rune(state.Values[index])
	if e.Len != len(utf16.Encode(text)) {
		return false
	}
	from, ok := runeOffset(text, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(text, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), text[:from]...), []rune(e.Text)...), text[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	state.Values[index], state.Cursors[index] = string(next), cursor
	state.Nulls[index] = false
	if state.Defaults != nil {
		state.Defaults[index] = false
	}
	return true
}

func (v *viewer) edit(e *tern.Edit) bool {
	v.verticalColumnSet = false
	if e.ID == "main.browse.filter-value" {
		return v.editBrowseFilter(e)
	}
	if strings.HasPrefix(e.ID, "main.browse.write-field-") {
		return v.editBrowseWriteField(e)
	}
	if e.ID == "main.schema-filter" {
		if e.Len != len(utf16.Encode(v.filter)) {
			return false
		}
		from, ok := runeOffset(v.filter, e.From)
		if !ok {
			return false
		}
		to, ok := runeOffset(v.filter, e.To)
		if !ok || to < from {
			return false
		}
		next := append(append(append([]rune(nil), v.filter[:from]...), []rune(e.Text)...), v.filter[to:]...)
		cursor, ok := runeOffset(next, e.Cursor)
		if !ok {
			return false
		}
		v.filter, v.filterCursor, v.focus = next, cursor, 4
		v.results, v.logView = false, false
		return true
	}
	if e.ID != "dock.editor" || e.Len != len(utf16.Encode(v.draft)) {
		return false
	}
	from, ok := runeOffset(v.draft, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(v.draft, e.To)
	if !ok || to < from {
		return false
	}
	inserted := []rune(e.Text)
	next := append(append(append([]rune(nil), v.draft[:from]...), inserted...), v.draft[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	if !slices.Equal(v.draft, next) {
		v.recordUndo(from, to, len(inserted))
	}
	v.draft, v.cursor, v.confirm = next, cursor, ""
	v.selecting = false
	v.focus = 0
	return true
}

func (v *viewer) input(ctx context.Context, query queryFunc, input tern.Input) (changed, stop bool) {
	canonicalizeInput(input)
	focusBefore := v.focus
	if v.narrow {
		defer func() { v.syncNarrowFocus(focusBefore) }()
	}
	if v.databaseSwitch.confirming {
		changed, _ := v.databaseSwitchConfirmInput(ctx, input)
		return changed, false
	}
	if v.databaseSwitchInFlight() {
		return false, false
	}
	if v.quitDialog {
		switch e := input.(type) {
		case tern.Key:
			switch {
			case e.Is("escape"), e.Is("c"):
				v.quitDialog = false
				return true, false
			case e.Is("d"):
				if !v.quitDialogDisconnectAvailable() {
					return false, false
				}
				v.quitDialog = false
				if v.snapshot.Disconnect != nil {
					v.snapshot.Disconnect()
				}
				return true, false
			case e.Is("q"):
				v.quitDialog = false
				if v.snapshot.Quit != nil {
					v.snapshot.Quit()
				}
				return true, false
			}
		case *tern.Action:
			switch e.ID {
			case "layer.quit-dialog.foot.disconnect":
				if !v.quitDialogDisconnectAvailable() {
					return false, false
				}
				v.quitDialog = false
				if v.snapshot.Disconnect != nil {
					v.snapshot.Disconnect()
				}
				return true, false
			case "layer.quit-dialog.foot.quit":
				v.quitDialog = false
				if v.snapshot.Quit != nil {
					v.snapshot.Quit()
				}
				return true, false
			case "layer.quit-dialog.foot.cancel":
				v.quitDialog = false
				return true, false
			}
		}
		return false, false
	}
	if v.settingsOpen {
		switch e := input.(type) {
		case tern.Key:
			if e.Is("escape") || e.Is("enter") {
				v.settingsOpen = false
				return true, false
			}
		case *tern.Action:
			if e.ID == "layer.settings.foot.close" {
				v.settingsOpen = false
				return true, false
			}
		}
		return false, false
	}
	if v.helpOpen {
		switch e := input.(type) {
		case tern.Key:
			if e.Is("escape") || e.Is("enter") || e.Is("f1") {
				v.helpOpen = false
				return true, false
			}
		case *tern.Action:
			if e.ID == "layer.help.foot.close" {
				v.helpOpen = false
				return true, false
			}
		}
		return false, false
	}
	if v.paletteOpen {
		commands := v.filteredPaletteCommands()
		v.paletteIndex = min(max(v.paletteIndex, 0), max(0, len(commands)-1))
		switch e := input.(type) {
		case tern.Key:
			switch {
			case e.Is("escape"):
				v.paletteOpen = false
				return true, false
			case e.Is("up"), e.Is("k"):
				v.paletteIndex = max(0, v.paletteIndex-1)
				return true, false
			case e.Is("down"), e.Is("j"):
				v.paletteIndex = min(max(0, len(commands)-1), v.paletteIndex+1)
				return true, false
			case e.Is("enter"):
				if len(commands) > 0 {
					return v.runPaletteAction(ctx, query, commands[v.paletteIndex].action)
				}
				return true, false
			case e.Is("backspace") && v.paletteCursor > 0:
				v.paletteQuery = append(v.paletteQuery[:v.paletteCursor-1], v.paletteQuery[v.paletteCursor:]...)
				v.paletteCursor--
				v.paletteIndex = 0
				return true, false
			case e.Is("delete") && v.paletteCursor < len(v.paletteQuery):
				v.paletteQuery = append(v.paletteQuery[:v.paletteCursor], v.paletteQuery[v.paletteCursor+1:]...)
				v.paletteIndex = 0
				return true, false
			case e.Is("left"):
				v.paletteCursor = max(0, v.paletteCursor-1)
				return true, false
			case e.Is("right"):
				v.paletteCursor = min(len(v.paletteQuery), v.paletteCursor+1)
				return true, false
			case e.Is("home"):
				v.paletteCursor = 0
				return true, false
			case e.Is("end"):
				v.paletteCursor = len(v.paletteQuery)
				return true, false
			case e.Name == "paste" || e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
				insert := []rune(strings.ReplaceAll(strings.ReplaceAll(e.Text, "\n", ""), "\r", ""))
				v.paletteQuery = append(append(append([]rune(nil), v.paletteQuery[:v.paletteCursor]...), insert...), v.paletteQuery[v.paletteCursor:]...)
				v.paletteCursor += len(insert)
				v.paletteIndex = 0
				return true, false
			}
		case *tern.Action:
			switch {
			case e.ID == "layer.command-palette.foot.close":
				v.paletteOpen = false
				return true, false
			case strings.HasPrefix(e.ID, "layer.command-palette.item-"):
				index, err := strconv.Atoi(strings.TrimPrefix(e.ID, "layer.command-palette.item-"))
				if err == nil && index >= 0 && index < len(commands) {
					return v.runPaletteAction(ctx, query, commands[index].action)
				}
			}
		}
		return false, false
	}
	if v.document != nil {
		switch e := input.(type) {
		case tern.Key:
			return v.documentKey(ctx, e), false
		case *tern.Edit:
			return v.documentEdit(e), false
		case *tern.Action:
			switch e.ID {
			case "layer.document-editor.foot.save":
				v.requestDocumentSave()
				return true, false
			case "layer.document-editor.foot.cancel":
				if v.document.mode == "delete" {
					v.document = nil
					v.focus = 2
				} else if v.document.confirming {
					v.document.confirming = false
				} else if !v.document.saving {
					v.document, v.documentReadDone = nil, nil
					v.focus = 2
				}
				return true, false
			case "layer.document-confirm.foot.accept":
				v.runDocumentSave(ctx)
				return true, false
			case "layer.document-confirm.foot.cancel":
				if v.document.mode == "delete" {
					v.document = nil
					v.focus = 2
				} else {
					v.document.confirming = false
				}
				return true, false
			}
		}
		return false, false
	}
	if v.aiSettings != nil {
		if v.aiSettingsInput(ctx, input) {
			return true, false
		}
	}
	if v.dataForm != nil {
		return v.dataFormInput(ctx, input), false
	}
	if v.schemaChoice != nil {
		return v.schemaChoiceInput(input), false
	}
	if v.schemaForm != nil {
		switch e := input.(type) {
		case tern.Key:
			return v.schemaFormKey(ctx, query, e), false
		case *tern.Edit:
			return v.schemaFormEdit(e), false
		case *tern.Focus:
			if index, ok := strings.CutPrefix(e.ID, "layer.schema-form.field-"); ok {
				if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(v.schemaForm.fields) {
					v.schemaForm.focus = i
					v.schemaForm.cursor = len([]rune(v.schemaForm.values[i]))
					return true, false
				}
			}
		case *tern.Change:
			switch e.ID {
			case "layer.schema-form.nullable":
				if on, ok := e.Value.(bool); ok {
					v.schemaForm.nullable = on
					return true, false
				}
			}
		case *tern.Select:
			if e.ID == "layer.schema-form.index-kind" {
				switch e.Item {
				case "normal", "unique", "primary":
					v.schemaForm.indexKind = e.Item
					return true, false
				}
			}
		case *tern.Action:
			switch e.ID {
			case "layer.schema-form.foot.cancel":
				if v.schemaForm.confirming {
					v.schemaForm.confirming = false
				} else {
					v.schemaForm = nil
					v.focus, v.results = 1, false
				}
				return true, false
			case "layer.schema-form.foot.run":
				if v.schemaForm.confirming {
					v.runSchemaStatement(ctx, query)
				} else {
					v.requestSchemaRun(ctx, query)
				}
				return true, false
			case "layer.schema-confirm.foot.accept":
				v.runSchemaStatement(ctx, query)
				return true, false
			case "layer.schema-confirm.foot.cancel":
				v.schemaForm.confirming = false
				return true, false
			}
		}
		return false, false
	}
	if v.cellDetail != nil {
		switch e := input.(type) {
		case tern.Key:
			if e.Is("escape") || e.Is("enter") {
				v.cellDetail = nil
				v.focus = 2
				return true, false
			}
		case *tern.Action:
			if e.ID == "layer.cell-detail.foot.close" {
				v.cellDetail = nil
				v.focus = 2
				return true, false
			}
		}
		return false, false
	}
	if v.logDetail != nil {
		entry := *v.logDetail
		switch e := input.(type) {
		case tern.Key:
			switch {
			case e.Is("escape"), e.Is("enter"):
				v.logDetail = nil
				v.focus = 3
				return true, false
			case e.Is("e") && entry.Replayable:
				v.logDetail = nil
				v.focus = 3
				v.openExplain(entry.Statement)
				return true, false
			}
		case *tern.Action:
			switch e.ID {
			case "layer.log-detail.foot.close":
				v.logDetail = nil
				v.focus = 3
				return true, false
			case "layer.log-detail.foot.load":
				v.logDetail = nil
				v.focus = 3
				if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) {
					v.loadStatement(v.snapshot.QueryLog[v.logRow].Statement)
					v.message = "Query loaded; Next query restores the previous draft"
				}
				return true, false
			case "layer.log-detail.foot.explain":
				v.logDetail = nil
				v.focus = 3
				v.openExplain(entry.Statement)
				return true, false
			case "layer.log-detail.foot.run":
				v.logDetail = nil
				v.focus = 3
				if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) {
					v.loadStatement(v.snapshot.QueryLog[v.logRow].Statement)
					v.start(ctx, query, false)
				}
				return true, false
			}
		}
		return false, false
	}
	if v.chatResumeOpen && !(v.snapshot.Chat.Approval != nil && !v.chatApprovalHandled) {
		conversations := v.snapshot.Chat.Conversations
		switch e := input.(type) {
		case tern.Key:
			switch {
			case e.Is("escape"):
				v.closeChatResume()
				return true, false
			case e.Is("up"), e.Is("k"):
				return v.moveChatResume(-1), false
			case e.Is("down"), e.Is("j"):
				return v.moveChatResume(1), false
			case e.Is("home"):
				return v.selectChatResume(0), false
			case e.Is("end"):
				return v.selectChatResume(len(conversations) - 1), false
			case e.Is("enter"):
				return v.resumeChat(ctx), false
			}
		case *tern.Select:
			if e.ID == "layer.chat-resume.list" {
				if i, ok := chatResumeItemIndex(e.Item, v.chatGeneration); ok && i < len(conversations) {
					v.chatResumeID = conversations[i].ID
					return true, false
				}
			}
		case *tern.Activate:
			if e.ID == "layer.chat-resume.list" {
				if i, ok := chatResumeItemIndex(e.Item, v.chatGeneration); ok && i < len(conversations) {
					v.chatResumeID = conversations[i].ID
					return v.resumeChat(ctx), false
				}
			}
		case *tern.Action:
			switch e.ID {
			case "layer.chat-resume.foot.cancel":
				v.closeChatResume()
				return true, false
			case "layer.chat-resume.foot.resume":
				return v.resumeChat(ctx), false
			}
		}
		return false, false
	}
	if v.cellEditOpen() {
		return v.cellEditInput(input), false
	}
	if action, ok := input.(*tern.Action); ok && action.ID == "dock.commands" {
		return v.openPalette(), false
	}
	if key, ok := input.(tern.Key); ok && (key.Is("ctrl+k") || key.Is("f1")) {
		if key.Is("f1") {
			v.helpOpen = true
		} else {
			v.openPalette()
		}
		return true, false
	}
	if key, ok := input.(tern.Key); ok && key.Is("ctrl+q") && v.snapshot.Quit != nil {
		v.quitDialog = true
		return true, false
	}
	if v.snapshot.Connection != nil && v.snapshot.Connection.Open {
		return v.connectionInput(ctx, input)
	}
	if v.snapshot.Plugin != nil && v.snapshot.Plugin.Open {
		return v.pluginInput(ctx, input)
	}
	if key, ok := input.(tern.Key); ok {
		switch {
		case key.Is("ctrl+o") && v.snapshot.ConnectionRequest != nil:
			v.connectionSend(ctx, "open", "", false)
			return true, false
		case key.Is("alt+1"):
			v.paneFocus(1)
			return true, false
		case key.Is("alt+2"):
			v.paneFocus(2)
			return true, false
		case key.Is("alt+3"):
			v.paneFocus(3)
			return true, false
		case key.Is("alt+4"):
			v.paneFocus(4)
			return true, false
		case key.Is("alt+h"):
			return v.cycleWorkspaceTab(ctx, false), false
		case key.Is("alt+l"):
			return v.cycleWorkspaceTab(ctx, true), false
		case key.Is("alt+e"):
			v.openExplain(v.explainEditorStatement())
			return true, false
		}
	}
	if action, ok := input.(*tern.Action); ok && action.ID == "dock.notifications" {
		v.openNotifications(false)
		return true, false
	}
	if action, ok := input.(*tern.Action); ok && action.ID == "dock.plugins" && v.snapshot.Plugin != nil {
		return v.pluginSend(ctx, "open", "", "", false), false
	}
	if key, ok := input.(tern.Key); ok && key.Is("ctrl+shift+p") && v.snapshot.Plugin != nil {
		return v.pluginSend(ctx, "open", "", "", false), false
	}
	if action, ok := input.(*tern.Action); ok && action.ID == "dock.connections" && v.snapshot.ConnectionRequest != nil {
		v.connectionSend(ctx, "open", "", false)
		return true, false
	}
	selected := v.selectedSchema()
	defer func() {
		if v.suppressAutoInspect {
			v.suppressAutoInspect = false
			return
		}
		if selected == v.selectedSchema() {
			return
		}
		if v.scopeOpen {
			v.closeScopeDiagram()
		}
		if v.inspectOpen {
			v.closeInspect()
		}
		if v.browseOpen {
			v.closeBrowse()
		}
		// Selecting a table, view or collection opens its structure, as the
		// TUI does, so Columns is visible without a second step.
		if v.inspect == nil || v.results || v.logView || v.chatView {
			return
		}
		if item := v.selectedSchema(); item >= 0 && inspectable(v.snapshot.Schema[item]) {
			v.startInspect(ctx)
			if v.narrow {
				v.narrowPane = narrowPaneWorkspace
				v.focus = 2
			}
		}
	}()
	switch e := input.(type) {
	case tern.Key:
		if v.completionOpen {
			if handled, stop := v.completionKey(e); handled || stop {
				return handled, stop
			}
		}
		if v.confirm != "" {
			switch {
			case e.Is("escape"), e.Is("ctrl+c"):
				v.confirm = ""
				v.message = "Cancelled"
			case e.Is("ctrl+enter"), e.Is("f5"):
				v.start(ctx, query, true)
			}
			return true, false
		}
		if v.browseWrite != nil && v.browseWrite.Confirming {
			switch {
			case e.Is("escape"), e.Is("ctrl+c"), e.Is("n"):
				v.cancelBrowseWrite()
			case e.Is("enter"), e.Is("y"):
				v.startBrowseWrite(ctx)
			}
			return true, false
		}
		if v.browseWrite != nil && !v.browseWrite.Saving && e.Is("escape") {
			if v.vimMode && v.writeFocused && v.vimInsert {
				v.vimInsert = false
				return true, false
			}
			return v.cancelBrowseWrite(), false
		}
		if len(v.explainChoices) > 0 {
			switch {
			case e.Is("escape"):
				v.explainStatement, v.explainChoices = "", nil
			case e.Is("up"), e.Is("k"):
				v.explainChoice = max(0, v.explainChoice-1)
			case e.Is("down"), e.Is("j"):
				v.explainChoice = min(len(v.explainChoices)-1, v.explainChoice+1)
			case e.Is("enter"):
				v.chooseExplain(ctx, v.explainChoice)
			case len(e.Text) == 1 && e.Text >= "1" && e.Text <= "9":
				v.chooseExplain(ctx, int(e.Text[0]-'1'))
			}
			return true, false
		}
		if v.navigationFocus() {
			switch {
			case e.Is("1"):
				v.paneFocus(1)
				return true, false
			case e.Is("2"):
				v.paneFocus(2)
				return true, false
			case e.Is("3"):
				v.paneFocus(3)
				return true, false
			case e.Is("4") && v.snapshot.Chat.Enabled:
				v.openChat()
				return true, false
			case e.Is("f"):
				v.toggleFullscreen()
				return true, false
			}
		}
		if e.Is("ctrl+space") && v.focus == 0 && (!v.vimMode || v.vimInsert) {
			return v.openCompletion(), false
		}
		if e.Is("tab") && v.focus == 0 && (!v.vimMode || v.vimInsert) && v.acceptCompletion() {
			return true, false
		}
		if e.Is("ctrl+e") && v.focus == 0 && v.cancel == nil {
			return v.startExternalEditor(), false
		}
		if v.vimMode {
			if v.vimFieldKey(e) {
				return true, false
			}
		} else if v.writeFieldKey(e) {
			return true, false
		}
		if v.snapshot.Chat.Enabled && e.Is("ctrl+g") {
			v.toggleChat()
			return true, false
		}
		if v.chatVisible() && (v.focus == 10 || v.focus == 11) {
			before := string(v.chatDraft)
			changed := v.chatKey(ctx, e)
			if before != string(v.chatDraft) {
				v.saveChatDraft(ctx)
			}
			return changed, false
		}
		if v.scopeOpen && v.focus == 9 {
			if changed, handled := v.diagramKey(ctx, e); handled {
				return changed, false
			}
			switch {
			case e.Is("escape"):
				v.closeScopeDiagram()
				v.focus = 1
				return true, false
			case e.Is("r") && v.scopeErr != nil:
				v.loadScopeDiagram(ctx)
				return true, false
			case e.Is("up"), e.Is("k"):
				v.scopeRow = max(0, v.scopeRow-1)
				return true, false
			case e.Is("down"), e.Is("j"):
				v.scopeRow = min(max(0, len(v.scopeData.Items)-1), v.scopeRow+1)
				return true, false
			case e.Is("enter"):
				return v.selectScopeObject(v.scopeRow), false
			case e.Is("tab"), e.Is("shift+tab"):
				return v.key(e), false
			case e.Is("ctrl+enter"), e.Is("f5"), e.Is("ctrl+c"):
				// Global query shortcuts remain available from the diagram.
			default:
				return false, false
			}
		}
		if v.notificationsOpen {
			if changed, handled := v.notificationKey(e); handled {
				return changed, false
			}
		}
		if e.Is("ctrl+b") && v.browseOpen {
			v.notificationsOpen = false
			v.browseView, v.results, v.logView, v.focus = true, false, false, 2
			return true, false
		}
		if changed, handled := v.diagramKey(ctx, e); handled {
			return changed, false
		}
		if v.focus == 6 {
			if !e.Is("escape") && !e.Is("tab") && !e.Is("shift+tab") {
				return false, false
			}
			v.focus = 2
			if v.logView {
				v.focus = 3
			}
			if e.Is("escape") {
				return true, false
			}
		}
		switch {
		case e.Is("escape"):
			if v.focus == 0 && v.vimMode && v.vimInsert {
				v.vimInsert = false
				return true, false
			}
			if v.scopeOpen && !v.results && !v.logView && !v.browseView {
				v.closeScopeDiagram()
				v.focus = 1
				return true, false
			}
			if v.browseView && v.focus == 5 {
				v.focus = 2
				v.browseFilterOpen = false
				return true, false
			}
			if v.browseView && v.browseFilterOpen {
				v.browseFilterOpen = false
				return true, false
			}
			if v.browseView {
				v.closeBrowse()
				v.focus = 1
				return true, false
			}
			if len(v.explainChoices) > 0 {
				v.explainStatement, v.explainChoices = "", nil
				return true, false
			}
			if v.focus == 4 {
				v.focus = 1
				return true, false
			}
			if v.inspectOpen {
				if v.explorer.back != nil && v.restoreDiagram(ctx) {
					return true, false
				}
				v.closeInspect()
				return true, false
			}
			if v.confirm != "" {
				v.confirm = ""
				v.message = "Cancelled"
				return true, false
			}
			if v.snapshot.Native {
				return false, false
			}
			return false, v.snapshot.Connection == nil || !v.snapshot.Connection.Locked
		case e.Is("shift+h") && v.workspaceTabFocused():
			return v.cycleWorkspaceTab(ctx, false), false
		case e.Is("shift+l") && v.workspaceTabFocused():
			return v.cycleWorkspaceTab(ctx, true), false
		case e.Is("s") && v.browseView && v.focus == 2:
			return v.sortBrowse(ctx), false
		case e.Is("r") && v.browseView && v.focus == 2:
			v.browseSort, v.browseFilters, v.browseFilterValue = nil, nil, nil
			v.browseFilterCursor, v.browseFilterOpen, v.browseCol = 0, false, 0
			v.loadBrowse(ctx, 0)
			return true, false
		case e.Is("/") && v.browseView && v.focus == 2:
			if len(v.browseColumns) == 0 {
				return false, false
			}
			v.browseFilterOpen, v.focus = true, 5
			return true, false
		case e.Is("a") && v.browseView && v.focus == 2 && v.browseWrite == nil:
			return v.openBrowseInsert(), false
		case e.Is("e") && v.browseView && v.focus == 2 && v.browseWrite == nil:
			return v.openBrowseRowEdit(), false
		case e.Is("i") && v.browseView && v.focus == 2 && v.browseWrite == nil:
			return v.openBrowseEdit(), false
		case e.Is("d") && v.browseView && v.focus == 2 && v.browseWrite == nil && v.document == nil:
			if v.openBrowseDelete() {
				return true, false
			}
			return v.openDocumentDelete(), false
		case e.Is("a") && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if item, ok := v.selectedSchemaItem(); ok {
				switch kind := strings.ToLower(item.Kind); kind {
				case "database", "schema":
					return v.openSchemaForm("create-table"), false
				case "table":
					return v.openSchemaForm("add-column"), false
				}
			}
			return false, false
		case e.Is("A") && v.focus == 1 && !v.results && !v.logView && !v.browseView && v.supportsCreateDatabase():
			return v.openSchemaForm("create-database"), false
		case e.Is("n") && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if item, ok := v.selectedSchemaItem(); ok && strings.EqualFold(item.Kind, "table") {
				return v.openSchemaForm("create-index"), false
			}
			return false, false
		case e.Is("N") && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if item, ok := v.selectedSchemaItem(); ok && strings.EqualFold(item.Kind, "table") {
				return v.openSchemaForm("create-fk"), false
			}
			return false, false
		case (e.Is("m") || e.Is("r")) && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if item, ok := v.selectedSchemaItem(); ok && strings.EqualFold(item.Kind, "table") {
				return v.openSchemaForm("rename-table"), false
			}
			return false, false
		case e.Is("d") && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if item, ok := v.selectedSchemaItem(); ok && strings.EqualFold(item.Kind, "table") {
				return v.openSchemaForm("drop-table"), false
			}
			return v.startScopeDiagram(ctx), false
		case e.Is("b") && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if v.browseOpen {
				v.browseView, v.results, v.logView, v.focus = true, false, false, 2
				return true, false
			}
			return v.startBrowse(ctx), false
		case e.Is("v") && v.focus == 1 && !v.results && !v.logView:
			if item, ok := v.selectedSchemaItem(); ok && v.openDefinitionDetail(item) {
				return true, false
			}
			return false, false
		case e.Is("enter") && v.focus == 1 && !v.results && !v.logView:
			if item, ok := v.selectedSchemaItem(); ok && v.canSwitchDatabase(item) {
				return v.requestDatabaseSwitch(ctx, item.Name), false
			}
			if v.toggleSchemaGroup() {
				return true, false
			}
			if item, ok := v.selectedSchemaItem(); ok && !inspectable(item) && v.openDefinitionDetail(item) {
				return true, false
			}
			return v.startInspect(ctx), false
		case e.Is("g") && v.inspectOpen && v.focus == 1 && !v.results && !v.logView && !v.browseView && v.snapshot.TableDiagram != nil:
			switch v.inspectSection {
			case SchemaIndexes:
				v.indexDiagram = !v.indexDiagram
				if v.indexDiagram {
					v.relationshipDiagram = false
				}
				return true, false
			case SchemaForeignKeys:
				v.relationshipDiagram = !v.relationshipDiagram
				if v.relationshipDiagram {
					v.indexDiagram = false
				}
				return true, false
			}
			return false, false
		case (e.Is("{") || e.Is("}")) && v.tableDiagramActive() && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if e.Is("}") {
				v.diagramDepth = min(v.diagramDepth+1, schema.MaxDiagramDepth)
			} else {
				v.diagramDepth = max(v.diagramDepth-1, 1)
			}
			v.explorer.reload()
			return true, false
		case v.inspectOpen && v.focus == 1 && !v.results && !v.logView && !v.browseView && (e.Is("left") || e.Is("right")):
			sections := [...]SchemaSection{SchemaColumns, SchemaIndexes, SchemaForeignKeys}
			index := slices.Index(sections[:], v.inspectSection)
			if index >= 0 {
				next := index
				if e.Is("left") {
					next = max(0, index-1)
				} else {
					next = min(len(sections)-1, index+1)
				}
				if next != index {
					v.loadInspectSection(ctx, sections[next])
				}
			}
			return true, false
		case e.Is("ctrl+c"):
			if v.browseView && v.browseCancel != nil {
				v.browseCancel()
				v.browseCancel, v.browseDone = nil, nil
				v.browseErr = context.Canceled
			} else if v.cancel != nil {
				v.cancel()
				v.cancelling = true
				v.message = "Cancelling query…"
			} else if v.confirm != "" {
				v.confirm = ""
				v.message = "Cancelled"
			}
			return true, false
		case e.Is("ctrl+enter"), e.Is("f5"):
			if v.confirm != "" {
				v.start(ctx, query, true)
			} else {
				v.start(ctx, query, false)
			}
			return true, false
		}
		if v.browseView && v.focus == 2 && !e.Is("tab") && !e.Is("shift+tab") {
			switch {
			case e.Is("enter"):
				return v.openCellDetail(), false
			case e.Is("ctrl+page_up"):
				return v.moveBrowsePage(ctx, false), false
			case e.Is("ctrl+page_down"):
				return v.moveBrowsePage(ctx, true), false
			case e.Is("left"), e.Is("h"):
				v.browseCol = max(0, v.browseCol-1)
			case e.Is("right"), e.Is("l"):
				v.browseCol = min(max(0, len(v.browseColumns)-1), v.browseCol+1)
			case e.Is("up"), e.Is("k"):
				v.browseRow = max(0, v.browseRow-1)
			case e.Is("down"), e.Is("j"):
				v.browseRow = min(max(0, len(v.browseSnapshot.Rows)-1), v.browseRow+1)
			case e.Is("page_up"):
				v.browseRow = max(0, v.browseRow-resultPageRows)
			case e.Is("page_down"):
				v.browseRow = min(max(0, len(v.browseSnapshot.Rows)-1), v.browseRow+resultPageRows)
			case e.Is("ctrl+home"):
				v.browseRow, v.browseCol = 0, 0
			case e.Is("ctrl+end"):
				v.browseRow = max(0, len(v.browseSnapshot.Rows)-1)
				v.browseCol = max(0, len(v.browseColumns)-1)
			case e.Is("home"):
				v.browseCol = 0
			case e.Is("end"):
				v.browseCol = max(0, len(v.browseColumns)-1)
			default:
				return false, false
			}
			return true, false
		}
		return v.key(e), false
	case *tern.Change:
		state := v.browseWrite
		if state == nil || state.Saving || state.Confirming || !strings.HasPrefix(e.ID, "main.browse.write-field-") {
			return false, false
		}
		index, err := strconv.Atoi(strings.TrimPrefix(e.ID, "main.browse.write-field-"))
		value, ok := e.Value.(string)
		if err != nil || !ok || index < 0 || index >= len(state.Values) {
			return false, false
		}
		state.Values[index] = value
		state.Cursors[index] = len([]rune(value))
		state.Nulls[index] = false
		if state.Defaults != nil {
			state.Defaults[index] = false
		}
		return true, false
	case *tern.Edit:
		if e.ID == "main.chat.input" {
			changed := v.editChat(e)
			if changed {
				v.chatSlashEdited()
				v.chatHistoryIndex = -1
				v.saveChatDraft(ctx)
			}
			return changed, false
		}
		return v.edit(e), false
	case *tern.Undo:
		if e.ID == "dock.editor" {
			return v.undoEdit(), false
		}
	case *tern.Focus:
		v.verticalColumnSet = false
		if v.browseWrite == nil || !strings.HasPrefix(e.ID, "main.browse.write-") {
			v.writeFocused = false
		}
		if index, ok := strings.CutPrefix(e.ID, "main.browse.write-field-"); ok && v.browseWrite != nil && !v.browseWrite.Saving {
			i, err := strconv.Atoi(index)
			if err == nil && i >= 0 && i < len(v.browseWrite.Values) {
				v.browseWrite.Focus = i
				v.writeFocused = true
				if v.vimMode {
					v.vimInsert = true
				}
				return true, false
			}
		}
		if e.ID == "main.chat.input" && v.chatVisible() {
			v.focus = 10
			return true, false
		}
		if e.ID == "main.results.detail" && v.results ||
			e.ID == "main.browse.results.detail" && v.browseView {
			v.focus = 6
			return true, false
		}
		if e.ID == "main.browse.filter-value" && v.browseView {
			v.focus = 5
			if v.vimMode {
				v.vimInsert = true
			}
			return true, false
		}
		if e.ID == "main.schema-filter" {
			v.focus, v.results, v.logView = 4, false, false
			if v.vimMode {
				v.vimInsert = true
			}
			return true, false
		}
		if e.ID == "dock.editor" {
			v.chatView = false
			v.focus = 0
			// Clicking the editor is how a pointer user starts typing.
			v.vimInsert = v.vimMode
			return true, false
		}
	case *tern.Select:
		if e.ID == "main.panes" {
			if v.narrow {
				v.setNarrowPane(e.Item)
				return true, false
			}
			return false, false
		}
		if index, ok := strings.CutPrefix(e.ID, "main.browse.write-mode-"); ok {
			state := v.browseWrite
			if state == nil || state.Saving || state.Confirming {
				return false, false
			}
			i, err := strconv.Atoi(index)
			if err != nil || i < 0 || i >= len(state.Values) || i >= len(state.Columns) {
				return false, false
			}
			switch e.Item {
			case "value":
			case "null":
				if !state.Columns[i].Nullable {
					return false, false
				}
			case "default":
				if state.Defaults == nil {
					return false, false
				}
			default:
				return false, false
			}
			state.Nulls[i] = e.Item == "null"
			if state.Defaults != nil {
				state.Defaults[i] = e.Item == "default"
			}
			state.Focus = i
			id := ""
			if e.Item == "value" {
				// Reveal the field and put the caret in it, ready to type.
				id = "main.browse.write-field-" + strconv.Itoa(i)
			}
			if v.vimMode {
				v.vimInsert = e.Item == "value"
			}
			v.focusRequest = &id
			return true, false
		}
		switch e.ID {
		case "main.scope-diagram.objects":
			item, ok := strings.CutPrefix(e.Item, fmt.Sprintf("main.scope-diagram.objects.item-%d-", v.scopeGeneration))
			i, err := strconv.Atoi(item)
			if v.scopeOpen && ok && err == nil && i >= 0 && i < len(v.scopeData.Items) {
				v.scopeRow, v.focus = i, 9
				return true, false
			}
		case "main.browse.filter-operator":
			if v.browseView {
				operator := sharedsql.BrowseFilterOperator(e.Item)
				if slices.Contains(browseFilterOperators, operator) {
					v.browseFilterOperator = operator
					if v.focus == 5 && (operator == sharedsql.BrowseFilterIsNull || operator == sharedsql.BrowseFilterIsNotNull) {
						v.focus = 2
					}
					return true, false
				}
			}
		case "main.browse.filter-limit":
			if v.browseView {
				if size, err := strconv.Atoi(e.Item); err == nil && size > 0 && size <= sharedsql.MaxRows {
					v.browseLimit, v.browseOffset = size, 0
					v.loadBrowse(ctx, 0)
				}
				return true, false
			}

		case "main.tabs":
			return v.selectWorkspaceTab(ctx, e.Item), false
		case "layer.notifications.list":
			return v.selectNotification(e.Item), false
		case "main.query-log.list":
			prefix := fmt.Sprintf(".item-%d-", v.logGeneration)
			index := strings.LastIndex(e.Item, prefix)
			item := ""
			if index >= 0 {
				item = e.Item[index+len(prefix):]
			}
			i, err := strconv.Atoi(item)
			if index >= 0 && err == nil && i >= 0 && i < len(v.snapshot.QueryLog) {
				v.logRow, v.focus, v.logView = i, 3, true
				return true, false
			}
		case "main.chat.slash.list":
			if v.chatVisible() {
				if i, ok := chatSlashItemIndex(e.Item); ok {
					matches := v.chatSlashMatches()
					if i < len(matches) {
						v.chatSlashIndex = i
						v.acceptChatSlash(matches[i])
						v.focus = 10
						v.saveChatDraft(ctx)
						if id := v.focusTarget(); id != "" {
							v.focusRequest = &id
						}
						return true, false
					}
				}
			}
		case "main.schema":
			if i := v.schemaListRow(e.Item); i >= 0 {
				v.schemaRow = i
				v.focus = 1
				v.results = false
				v.logView = false
				if inspectable(v.snapshot.Schema[i]) {
					v.startInspect(ctx)
				}
				return true, false
			}
		}
	case *tern.Activate:
		if e.ID == "main.schema" {
			if i := v.schemaListRow(e.Item); i >= 0 {
				item := v.snapshot.Schema[i]
				switch strings.ToLower(item.Kind) {
				case "database", "schema":
					v.schemaRow = i
					v.focus = 1
					v.results = false
					v.logView = false
					// Double-clicking a non-current PostgreSQL root is the
					// pointer equivalent of Enter: switch databases explicitly
					// instead of merely expanding an unloaded root.
					if v.canSwitchDatabase(item) {
						return v.requestDatabaseSwitch(ctx, item.Name), false
					}
					return v.toggleSchemaGroup(), false
				}
			}
			return false, false
		}
		if v.chatVisible() && e.ID == "main.chat.slash.list" {
			if i, ok := chatSlashItemIndex(e.Item); ok {
				matches := v.chatSlashMatches()
				if i < len(matches) {
					v.chatSlashIndex = i
					v.acceptChatSlash(matches[i])
					v.focus = 10
					v.saveChatDraft(ctx)
					if id := v.focusTarget(); id != "" {
						v.focusRequest = &id
					}
					return true, false
				}
			}
		}
		if v.chatVisible() && e.ID == "main.chat.suggestions" && !v.snapshot.Chat.Busy && !v.snapshot.Chat.Selecting {
			if prompt, ok := chatSuggestionPrompt(e.Item); ok {
				v.chatDraft = []rune(prompt)
				v.chatCursor = len(v.chatDraft)
				v.chatHistoryIndex = -1
				v.chatSlashEdited()
				v.focus = 10
				v.saveChatDraft(ctx)
				if id := v.focusTarget(); id != "" {
					v.focusRequest = &id
				}
				return true, false
			}
		}
		return false, false
	case *tern.Action:
		if changed, handled := v.diagramAction(ctx, e.Act); handled {
			return changed, false
		}
		if changed, handled := v.planAction(e.Act); handled {
			return changed, false
		}
		if e.Act == "toggle-vim" {
			v.toggleVimMode()
			return true, false
		}
		if e.Act == "vim-insert" {
			v.chatView, v.focus, v.vimInsert = false, 0, true
			return true, false
		}
		if strings.HasPrefix(e.ID, "layer.chat-confirm-") {
			return v.chatAction(ctx, e.ID), false
		}
		if v.completionOpen {
			if index, ok := strings.CutPrefix(e.ID, "layer.completion.option-"); ok {
				if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(v.completionItems) {
					v.completionIndex = i
					v.acceptCompletionChoice()
				}
				return true, false
			}
			v.closeCompletion()
		}
		if v.confirm != "" {
			switch e.ID {
			case "layer.query-confirm.foot.accept":
				v.start(ctx, query, true)
				return true, false
			case "layer.query-confirm.foot.cancel":
				v.confirm = ""
				v.message = "Cancelled"
				return true, false
			}
		}
		if v.browseWrite != nil && v.browseWrite.Confirming {
			switch e.ID {
			case "layer.browse-confirm.foot.accept":
				return v.startBrowseWrite(ctx), false
			case "layer.browse-confirm.foot.cancel":
				return v.cancelBrowseWrite(), false
			}
		}
		if index, ok := strings.CutPrefix(e.ID, "layer.explain-picker.option-"); ok {
			i, err := strconv.Atoi(index)
			if err == nil && i >= 0 {
				return v.chooseExplain(ctx, i), false
			}
		}
		if e.ID == "layer.explain-picker.foot.cancel" {
			v.explainStatement, v.explainChoices = "", nil
			return true, false
		}
		if v.chatVisible() && strings.HasPrefix(e.ID, "main.chat.") {
			return v.chatAction(ctx, e.ID), false
		}
		if v.snapshot.NotificationPopup != nil && e.ID == fmt.Sprintf("dock.notification-%d", v.snapshot.NotificationPopupGeneration) {
			v.openNotifications(true)
			return true, false
		}
		if v.notificationsOpen && e.ID == "layer.notifications.foot.close" {
			v.closeNotifications()
			return true, false
		}
		if v.notificationsOpen && (e.ID == "layer.notifications.foot.prevpage" || e.ID == "layer.notifications.foot.nextpage") {
			delta := -1
			if e.ID == "layer.notifications.foot.nextpage" {
				delta = 1
			}
			v.moveNotificationPage(delta)
			return true, false
		}
		if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) {
			switch e.ID {
			case "main.query-log." + logActionKey("detail", v.logGeneration, v.logRow):
				v.logView, v.focus = true, 3
				return v.openLogDetail(), false
			case "main.query-log." + logActionKey("load", v.logGeneration, v.logRow):
				return v.loadLogQuery(), false
			case "main.query-log." + logActionKey("replay", v.logGeneration, v.logRow):
				if v.snapshot.QueryLog[v.logRow].Replayable && v.snapshot.QueryLog[v.logRow].DirectReplay && v.cancel == nil && v.confirm == "" {
					v.startStatement(ctx, query, v.snapshot.QueryLog[v.logRow].Statement, false)
					return true, false
				}
				return false, false
			case "main.query-log." + logActionKey("explain", v.logGeneration, v.logRow):
				if v.snapshot.QueryLog[v.logRow].Replayable {
					v.openExplain(v.snapshot.QueryLog[v.logRow].Statement)
					return true, false
				}
				return false, false
			}
		}
		if e.Act == "focus-detail" && (e.ID == "main.results.detail" && v.results ||
			e.ID == "main.browse.results.detail" && v.browseView) {
			v.focus = 6
			return true, false
		}
		if index, ok := strings.CutPrefix(e.ID, "main.browse.filter-"); ok && v.browseView {
			if index, ok = strings.CutSuffix(index, ".remove"); ok {
				i, err := strconv.Atoi(index)
				if err == nil && i >= 0 && i < len(v.browseFilters) {
					v.browseFilters = slices.Delete(v.browseFilters, i, i+1)
					v.loadBrowse(ctx, 0)
					return true, false
				}
				return false, false
			}
		}
		if e.Act == "open-detail" {
			row, col, ok := gridCellFromID(e.ID)
			if !ok {
				return false, false
			}
			v.selectGridCell(row, col)
			// A writable browse cell edits in a modal; results stay
			// read-only, as does a browse cell without a typed identity.
			if v.browseView && v.openBrowseEdit() {
				return true, false
			}
			return v.openCellDetail(), false
		}
		if e.Act == "sort" && v.browseView && e.ID == "main.browse.results.table" {
			return v.sortBrowseFromHeader(ctx, e.Value), false
		}
		if e.Act == "select-cell" {
			row, col, ok := gridCellFromID(e.ID)
			if !ok {
				return false, false
			}
			return v.selectGridCell(row, col), false
		}
		if e.Act == "sort-column" && v.browseView {
			if index, ok := gridColumnFromID(e.ID); ok && index >= 0 && index < len(v.browseColumns) {
				v.browseCol = index
				return v.sortBrowse(ctx), false
			}
			return false, false
		}
		if v.browseView && e.ID == "main.browse.table-menu" {
			index, ok := strings.CutPrefix(e.Act, "table-")
			i, err := strconv.Atoi(index)
			if ok && err == nil && i >= 0 && i < len(v.snapshot.Schema) && inspectable(v.snapshot.Schema[i]) {
				v.schemaRow = i
				v.suppressAutoInspect = true
				return v.startBrowse(ctx), false
			}
			return false, false
		}
		if v.browseWrite != nil && (strings.HasPrefix(e.ID, "main.browse.write-null-") || strings.HasPrefix(e.ID, "main.browse.write-default-") || strings.HasPrefix(e.ID, "main.browse.write-value-")) {
			state := v.browseWrite
			if state.Saving || state.Confirming {
				return false, false
			}
			indexText := e.ID[strings.LastIndex(e.ID, "-")+1:]
			index, err := strconv.Atoi(indexText)
			if err != nil || index < 0 || index >= len(state.Values) {
				return false, false
			}
			state.Nulls[index] = false
			if state.Defaults != nil {
				state.Defaults[index] = false
			}
			switch {
			case strings.HasPrefix(e.ID, "main.browse.write-null-"):
				state.Nulls[index] = true
			case strings.HasPrefix(e.ID, "main.browse.write-default-"):
				if state.Defaults == nil {
					return false, false
				}
				state.Defaults[index] = true
			}
			return true, false
		}
		switch e.ID {
		case "main.switch-database":
			if item, ok := v.selectedSchemaItem(); ok && v.canSwitchDatabase(item) {
				return v.requestDatabaseSwitch(ctx, item.Name), false
			}
			return false, false
		case "main.new-table":
			return v.openSchemaForm("create-table"), false
		case "main.create-database":
			return v.openSchemaForm("create-database"), false
		case "main.rename-database":
			return v.openSchemaForm("rename-database"), false
		case "main.drop-database":
			return v.openSchemaForm("drop-database"), false
		case "main.create-schema":
			return v.openSchemaForm("create-schema"), false
		case "main.rename-schema":
			return v.openSchemaForm("rename-schema"), false
		case "main.drop-schema":
			return v.openSchemaForm("drop-schema"), false
		case "main.add-column":
			return v.openSchemaForm("add-column"), false
		case "main.add-column-edit":
			return v.openSchemaChoice(ctx, choiceEditColumn), false
		case "main.edit-column":
			return v.openSchemaChoice(ctx, choiceEditColumn), false
		case "main.drop-column":
			return v.openSchemaChoice(ctx, choiceDropColumn), false
		case "main.create-index":
			return v.openSchemaForm("create-index"), false
		case "main.edit-index":
			return v.openSchemaChoice(ctx, choiceEditIndex), false
		case "main.drop-index":
			return v.openSchemaChoice(ctx, choiceDropIndex), false
		case "main.create-fk":
			return v.openSchemaForm("create-fk"), false
		case "main.edit-fk":
			return v.openSchemaChoice(ctx, choiceEditFK), false
		case "main.drop-fk":
			return v.openSchemaChoice(ctx, choiceDropFK), false
		case "main.rename-table":
			return v.openSchemaForm("rename-table"), false
		case "main.drop-table":
			return v.openSchemaForm("drop-table"), false
		case "main.open-scope-diagram":
			return v.startScopeDiagram(ctx), false
		case "main.scope-diagram.close":
			if v.scopeOpen {
				v.closeScopeDiagram()
				v.focus = 1
				return true, false
			}
		case "main.scope-diagram.retry":
			if v.scopeOpen && v.scopeErr != nil {
				v.loadScopeDiagram(ctx)
				v.focus = 9
				return true, false
			}
		case "main.scope-diagram.open":
			if v.scopeOpen {
				return v.selectScopeObject(v.scopeRow), false
			}
		case "main.browse.results.prevcol":
			v.browseCol, v.focus = max(0, v.browseCol-1), 2
			return true, false
		case "main.browse.results.nextcol":
			v.browseCol, v.focus = min(max(0, len(v.browseColumns)-1), v.browseCol+1), 2
			return true, false
		case "main.browse.results.prevpage":
			if v.browseWrite != nil {
				return false, false
			}
			return v.moveBrowsePage(ctx, false), false
		case "main.browse.results.nextpage":
			if v.browseWrite != nil {
				return false, false
			}
			return v.moveBrowsePage(ctx, true), false
		case "main.browse.document-insert":
			return v.openDocumentInsert(), false
		case "main.browse.document-edit":
			return v.openDocumentEdit(ctx), false
		case "main.browse.document-delete":
			return v.openDocumentDelete(), false
		case "main.browse.write-insert":
			return v.openBrowseInsert(), false
		case "main.browse.write-row":
			return v.openBrowseRowEdit(), false
		case "main.browse.write-edit":
			return v.openBrowseEdit(), false
		case "main.browse.write-delete":
			return v.openBrowseDelete(), false
		case "main.browse.write-review":
			return v.reviewBrowseWrite(), false
		case "main.browse.write-cancel":
			return v.cancelBrowseWrite(), false
		case "main.browse-schema":
			if !v.browseView && !v.results && !v.logView {
				return v.startBrowse(ctx), false
			}
		case "main.browse.close":
			v.closeBrowse()
			v.focus = 1
			return true, false
		case "main.browse.cancel":
			if v.browseCancel != nil {
				v.browseCancel()
				v.browseCancel, v.browseDone = nil, nil
				v.browseErr = context.Canceled
			}
			return true, false
		case "main.browse.sort":
			if v.browseWrite != nil {
				return false, false
			}
			return v.sortBrowse(ctx), false
		case "main.browse.filter-toggle":
			if !v.browseView || len(v.browseColumns) == 0 {
				return false, false
			}
			v.browseFilterOpen = !v.browseFilterOpen
			if v.browseFilterOpen {
				v.focus = 5
				if v.vimMode {
					v.vimInsert = true
				}
			} else if v.focus == 5 {
				v.focus = 2
			}
			return true, false
		case "main.browse.filter-apply":
			if v.browseWrite != nil {
				return false, false
			}
			return v.applyBrowseFilter(ctx), false
		case "main.browse.filter-clear-column":
			if v.browseView && v.browseCol >= 0 && v.browseCol < len(v.browseColumns) {
				column := v.browseColumns[v.browseCol]
				index := slices.IndexFunc(v.browseFilters, func(filter sharedsql.BrowseFilter) bool { return filter.Column == column })
				if index >= 0 {
					v.browseFilters = slices.Delete(v.browseFilters, index, index+1)
					v.loadBrowse(ctx, 0)
					return true, false
				}
			}
		case "main.browse.filter-clear":
			if v.browseView && len(v.browseFilters) > 0 {
				v.browseFilters = nil
				v.browseFilterValue, v.browseFilterCursor = nil, 0
				v.loadBrowse(ctx, 0)
				return true, false
			}
		case "main.browse.retry":
			v.loadBrowse(ctx, v.browseOffset)
			return true, false
		case "main.browse.previous", "main.browse.results.previous":
			if v.browseWrite != nil {
				return false, false
			}
			return v.moveBrowsePage(ctx, false), false
		case "main.browse.next", "main.browse.results.next":
			if v.browseWrite != nil {
				return false, false
			}
			return v.moveBrowsePage(ctx, true), false
		case "main.toggle-schema-group":
			if !v.results && !v.logView && !v.browseView {
				return v.toggleSchemaGroup(), false
			}
		case "main.expand-schema-groups", "main.collapse-schema-groups":
			if !v.results && !v.logView && !v.browseView {
				return v.setSchemaGroups(e.ID == "main.collapse-schema-groups"), false
			}
		case "main.inspect-schema":
			if !v.results && !v.logView {
				return v.startInspect(ctx), false
			}
		case "main.structure.close":
			if v.inspectOpen {
				v.closeInspect()
				return true, false
			}
		case "main.structure.retry":
			if v.inspectOpen && v.inspectErr != nil && v.inspectDone == nil {
				v.loadInspectSection(ctx, v.inspectSection)
				return true, false
			}
		case "main.filter-schema":
			v.focus, v.results, v.logView = 4, false, false
			return true, false
		case "main.schema-filter":
			if e.Act == "clear" {
				v.filter, v.filterCursor = nil, 0
				return true, false
			}
		case "dock.actions.explain":
			v.openExplain(v.explainEditorStatement())
			return true, false
		case "dock.actions.edit":
			return v.startExternalEditor(), false
		case "dock.actions.view-cell":
			if !v.openCellDetail() {
				v.message = "Select a result cell first"
			}
			return true, false
		case "main.query-log.prevpage", "main.query-log.nextpage":
			delta := -1
			if e.ID == "main.query-log.nextpage" {
				delta = 1
			}
			v.moveLogPage(delta)
			v.focus, v.logView = 3, true
			return true, false
		case "dock.actions.undo", "dock.actions.redo":
			changed := v.undoEdit
			if e.ID == "dock.actions.redo" {
				changed = v.redoEdit
			}
			v.focus = 0
			return changed(), false
		case "dock.actions.previous-query", "dock.actions.next-query":
			v.historyMove(e.ID == "dock.actions.previous-query")
			v.focus = 0
			return true, false
		case "main.results.prevcol":
			v.resultCol = max(0, v.resultCol-1)
			v.focus, v.results = 2, true
			v.logView = false
			return true, false
		case "main.results.nextcol":
			v.resultCol = min(max(0, len(v.snapshot.Columns)-1), v.resultCol+1)
			v.focus, v.results = 2, true
			v.logView = false
			return true, false
		case "main.results.prevpage":
			v.resultRow = max(0, v.resultRow-resultPageRows)
			v.focus, v.results = 2, true
			v.logView = false
			return true, false
		case "main.results.nextpage":
			v.resultRow = min(max(0, len(v.snapshot.Rows)-1), v.resultRow+resultPageRows)
			v.focus, v.results = 2, true
			v.logView = false
			return true, false
		case "dock.actions.run":
			if v.cancel != nil {
				v.cancel()
				v.cancelling = true
				v.message = "Cancelling query…"
			} else if v.confirm == "" {
				v.start(ctx, query, false)
			}
			return true, false
		}
	}
	return false, false
}

// focusTarget is the native control that owns the caret for a viewer focus
// slot; "" means the surface takes no text focus.
func (v *viewer) focusTarget() string {
	if v.snapshot.Connection != nil && v.snapshot.Connection.Open {
		return v.connectionFocusTarget()
	}
	if v.databaseSwitch.confirming || v.databaseSwitchInFlight() {
		return ""
	}
	switch v.focus {
	case 0:
		return v.editorNodeID()
	case 4:
		return nativeSchemaFilterID
	case 5:
		return "main.browse.filter-value"
	case 10:
		if v.chatVisible() {
			return v.chatInputID()
		}
		return ""
	}
	if v.writeFocused && v.browseWrite != nil && !v.browseWrite.Saving && !v.browseWrite.Confirming {
		if v.browseWrite.Mode == "edit" {
			return "layer.cell-edit.value"
		}
		index := v.browseWrite.Focus
		if index >= 0 && index < len(v.browseWrite.Values) {
			return "main.browse.write-field-" + strconv.Itoa(index)
		}
	}
	return ""
}

// Run displays the viewer until closed, returning the final editor draft.
// The caller must release any other terminal UI before invoking it.
func Run(ctx context.Context, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), inspect SchemaInspectFunc, in io.Reader, out io.Writer) (draft string, err error) {
	return RunWithUpdates(ctx, snapshot, query, inspect, nil, in, out)
}

// Session is a connected Tern host. The native view opens and closes surfaces
// on it; the session itself stays connected until Close. A host that presents
// the native view as its whole app keeps one session for its lifetime.
type Session struct{ session *tern.Session }

// Connect attaches to the Tern hosting this process. It returns
// tern.ErrUnsupported when TSP is not available and leaves the terminal as it
// was.
func Connect(ctx context.Context) (*Session, error) {
	session, err := tern.Connect(ctx, tern.Options{App: "perk-workbench", Features: []string{tern.FeatureEdit}})
	if err != nil {
		return nil, err
	}
	return &Session{session: session}, nil
}

// Close ends the session, closing its surfaces and restoring the terminal.
func (s *Session) Close() error {
	if s == nil || s.session == nil {
		return nil
	}
	return s.session.Close()
}

// Run displays the viewer on the connected session until it closes, returning
// the final editor draft. The surface closes with the run; the session stays
// connected for the next one.
func (s *Session) Run(ctx context.Context, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), inspect SchemaInspectFunc, updates <-chan Snapshot) (draft string, err error) {
	if s == nil || s.session == nil {
		return snapshot.Statement, errors.New("tern: session is not connected")
	}
	return runSurface(ctx, s.session, snapshot, query, inspect, updates)
}

// RunWithUpdates displays the viewer and applies immutable, authoritative
// snapshots from updates until it closes. A closed updates channel is ignored.
func RunWithUpdates(ctx context.Context, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), inspect SchemaInspectFunc, updates <-chan Snapshot, in io.Reader, out io.Writer) (draft string, err error) {
	session, err := tern.Connect(ctx, tern.Options{App: "perk-workbench", Features: []string{tern.FeatureEdit}, In: in, Out: out})
	if err != nil {
		return snapshot.Statement, fmt.Errorf("connect Tern viewer: %w", err)
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	return runSurface(ctx, session, snapshot, query, inspect, updates)
}

// runSurface presents one screen surface on an open session.
func runSurface(ctx context.Context, session *tern.Session, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), inspect SchemaInspectFunc, updates <-chan Snapshot) (draft string, err error) {
	v := newViewer(snapshot)
	v.inspect = inspect
	v.setViewport(session.Caps().Cols)
	defer func() { v.stop(); draft = string(v.draft) }()
	surface, err := session.Open(tern.SurfaceOptions{Mode: tern.Screen, Title: "Perk Workbench", Font: tern.FontSans, Discard: true})
	if err != nil {
		return draft, fmt.Errorf("open Tern viewer: %w", err)
	}
	defer func() { err = errors.Join(err, surface.Close()) }()
	if err := surface.Stylesheet("perk-workbench", nativeGridCSS+diagramCardsCSS+diagramPanCSS+explainPlanCSS); err != nil {
		return draft, fmt.Errorf("style Tern viewer: %w", err)
	}
	v.syncDiagramColumns(ctx)
	if err := surface.Render(v.view()); err != nil {
		return draft, fmt.Errorf("render Tern viewer: %w", err)
	}
	if err := surface.Focus(v.focusTarget()); err != nil {
		return draft, fmt.Errorf("focus Tern viewer: %w", err)
	}

	inputCtx, cancel := context.WithCancel(ctx)
	type nextInput struct {
		input tern.Input
		err   error
	}
	inputs := make(chan nextInput)
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		for {
			input, err := session.Next(inputCtx)
			select {
			case inputs <- nextInput{input, err}:
			case <-inputCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); <-inputDone }()
	var toastTimer *time.Timer
	var toastC <-chan time.Time
	var toastDeadline time.Time
	syncToastTimer := func() {
		d := v.connectionToastDeadline()
		if d.Equal(toastDeadline) {
			return
		}
		if toastTimer != nil {
			toastTimer.Stop()
			toastTimer = nil
		}
		toastDeadline = d
		toastC = nil
		if d.IsZero() {
			return
		}
		if wait := time.Until(d); wait > 0 {
			toastTimer = time.NewTimer(wait)
			toastC = toastTimer.C
		}
	}
	defer func() {
		if toastTimer != nil {
			toastTimer.Stop()
		}
	}()
	syncToastTimer()
	for {
		var changed bool
		var focusAfterRender *string
		select {
		case <-ctx.Done():
			return draft, ctx.Err()
		case <-toastC:
			toastTimer = nil
			toastC = nil
			toastDeadline = time.Time{}
			changed = true
		case snapshot, ok := <-updates:
			if !ok {
				updates = nil
				continue
			}
			oldFocus := v.focus
			oldEditor := v.editorNodeID()
			oldConnectionOpen := v.snapshot.Connection != nil && v.snapshot.Connection.Open
			oldTarget := v.focusTarget()
			v.updateSnapshot(snapshot)
			if v.narrow {
				v.syncNarrowFocus(oldFocus)
			}
			if v.focus == 0 && oldEditor != v.editorNodeID() {
				id := v.editorNodeID()
				focusAfterRender = &id
			}
			if section := v.inspectReloadPending; section != "" {
				v.inspectReloadPending = ""
				v.loadInspectSection(ctx, section)
			}
			if oldFocus == 8 && v.focus != 8 {
				if err := surface.Focus(""); err != nil {
					return draft, fmt.Errorf("focus Tern viewer: %w", err)
				}
			} else if chatFocusReturned(oldFocus, v.focus) {
				id := v.focusTarget()
				focusAfterRender = &id
			} else if oldFocus != v.focus {
				id := v.focusTarget()
				focusAfterRender = &id
			}
			if oldConnectionOpen || (v.snapshot.Connection != nil && v.snapshot.Connection.Open) {
				if target := v.focusTarget(); target != oldTarget {
					focusAfterRender = &target
				}
			}
			changed = true
		case result := <-v.done:
			oldFocus := v.focus
			v.closeInspect()
			v.closeScopeDiagram()
			if v.focus == 9 {
				v.focus = 1
			}
			v.finish(result)
			if v.narrow {
				v.syncNarrowFocus(oldFocus)
			}
			if oldFocus == 8 && v.focus != 8 {
				if err := surface.Focus(""); err != nil {
					return draft, fmt.Errorf("focus Tern viewer: %w", err)
				}
			} else if chatFocusReturned(oldFocus, v.focus) {
				id := v.focusTarget()
				focusAfterRender = &id
			} else if oldFocus != v.focus {
				id := v.focusTarget()
				focusAfterRender = &id
			}
			changed = true
		case result := <-v.inspectDone:
			v.finishInspect(result)
			changed = true
		case result := <-v.scopeDone:
			v.finishScopeDiagram(result)
			changed = true
		case result := <-v.explorer.done:
			v.explorer.finishColumns(result)
			changed = true
		case result := <-v.browseDone:
			v.finishBrowse(result)
			changed = true
		case result := <-v.browseWriteDone:
			v.finishBrowseWrite(ctx, result)
			changed = true
		case result := <-v.documentReadDone:
			v.finishDocumentRead(result)
			changed = true
		case result := <-v.documentWriteDone:
			v.finishDocumentWrite(ctx, result)
			changed = true
		case result := <-v.externalEditor:
			oldFocus := v.focus
			v.externalEditor = nil
			if result.err != nil {
				v.message = "External editor failed: " + result.err.Error()
			} else {
				next := []rune(result.value)
				if !slices.Equal(next, v.draft) {
					v.recordUndo(0, len(v.draft), len(next))
					v.draft, v.cursor = next, len(next)
				}
				v.focus = 0
				v.message = "Query updated from external editor"
				if v.narrow {
					v.syncNarrowFocus(oldFocus)
				}
			}
			if err := surface.Focus(v.focusTarget()); err != nil {
				return draft, fmt.Errorf("focus Tern editor: %w", err)
			}
			changed = true
		case next := <-inputs:
			if next.err != nil {
				return draft, next.err
			}
			if resize, ok := next.input.(*tern.Resize); ok {
				if v.setViewport(resize.Cols) {
					changed = true
					if !v.modalScreenOpen() {
						id := v.focusTarget()
						focusAfterRender = &id
					}
				}
				break
			}
			oldFocus := v.focus
			oldQuitDialog := v.quitDialog
			oldEditor := v.editorNodeID()
			oldConnectionOpen := v.snapshot.Connection != nil && v.snapshot.Connection.Open
			oldTarget := v.focusTarget()
			var stop bool
			changed, stop = v.input(ctx, query, next.input)
			if stop {
				return draft, nil
			}
			if v.vimMode && v.vimInsert && !v.vimEditing() {
				// Insert mode belongs to the focused field; leaving it is normal.
				v.vimInsert = false
			}
			_, requestedFocus := next.input.(*tern.Focus)
			action, isAction := next.input.(*tern.Action)
			editorAction := isAction && (action.ID == "dock.actions.undo" || action.ID == "dock.actions.redo" || action.ID == "dock.actions.previous-query" || action.ID == "dock.actions.next-query" || strings.HasPrefix(action.ID, "main.query-log.load-") && changed)
			// Notification detail editors receive focus directly from Tern.
			// Cell and query-log detail sheets are read-only and take none.
			if oldQuitDialog != v.quitDialog {
				// The dialog's single-key answers must not type into the
				// editor behind it, so it blurs the editor while open and
				// gives focus back to the active screen when it closes.
				id := ""
				if !v.quitDialog && !v.modalScreenOpen() {
					id = v.focusTarget()
				}
				focusAfterRender = &id
			} else if v.focus != 8 && (oldFocus != v.focus || requestedFocus || editorAction) {
				id := v.focusTarget()
				focusAfterRender = &id
			}
			if v.focus == 0 && oldEditor != v.editorNodeID() {
				id := v.editorNodeID()
				focusAfterRender = &id
			}
			if oldConnectionOpen || (v.snapshot.Connection != nil && v.snapshot.Connection.Open) {
				if target := v.focusTarget(); target != oldTarget {
					focusAfterRender = &target
				}
			}
			if v.focusRequest != nil {
				focusAfterRender = v.focusRequest
				v.focusRequest = nil
			}
		}
		if changed {
			v.syncDiagramColumns(ctx)
			if err := surface.Render(v.view()); err != nil {
				return draft, fmt.Errorf("render Tern viewer: %w", err)
			}
		}
		if focusAfterRender != nil {
			if err := surface.Focus(*focusAfterRender); err != nil {
				return draft, fmt.Errorf("focus Tern viewer: %w", err)
			}
		}
		syncToastTimer()
	}
}

// openDataForm shows the native single-field prompt for one data action.
func (v *viewer) openDataForm(action string) {
	if v.snapshot.DataAction == nil {
		return
	}
	form := &nativeDataForm{action: action}
	switch action {
	case "export":
		form.title, form.label, form.placeholder = "Export query result", "File path", "export.csv"
		form.meta = "Format from extension: .csv, .tsv, .json"
	case "import":
		item, ok := v.selectedSchemaItem()
		if !ok {
			v.message = "Select a table or collection first"
			return
		}
		form.title, form.label, form.placeholder = "Import into "+item.Name, "File path", "import.csv"
		form.meta = "CSV, TSV, or JSON rows; target " + item.Name
		form.table, form.database, form.kind = item.Name, item.Database, item.Kind
	case "run-sql":
		form.title, form.label, form.placeholder = "Run SQL file", "SQL file", "schema.sql"
		form.meta = "Statements run in order; the script stops on the first error"
	case "schema-diff":
		form.title, form.label, form.placeholder = "Schema diff", "Other profile name", "staging"
		form.meta = "Compare the active schema with a saved connection profile"
	default:
		return
	}
	v.dataForm = form
}

func (v *viewer) dataFormOverlay() tern.Element {
	form := v.dataForm
	text := []rune(form.value)
	offset := len(utf16.Encode(text))
	body := tern.Nodes{
		ui.Text{Spans: []ui.Span{{T: form.label, S: "muted"}}},
		ui.Input{Common: ui.Common{Key: "input", Aria: form.label}, Field: ui.Field{Text: form.value, Cursor: &offset, Placeholder: ui.T(form.placeholder), Variant: ui.InputField}},
	}
	if form.err != "" {
		body = append(body, ui.Text{Spans: []ui.Span{{T: form.err, S: "error"}}})
	}
	return ui.Overlay{
		Common: ui.Common{Key: "data-form"},
		Modal:  true,
		Size:   ui.SizeSM,
		Icon:   ui.IconFile,
		Head:   ui.T(form.title),
		Meta:   ui.T(form.meta),
		Foot: ui.Row{Common: ui.Common{Key: "foot"}, Gap: ui.GapSM, Justify: ui.JustifyEnd, Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
			ui.Button{Common: ui.Common{Key: "run"}, Text: "Run", Variant: ui.ButtonPrimary, Keys: []string{"enter"}},
		}},
		Children: body,
	}
}

func (v *viewer) dataFormInput(ctx context.Context, input tern.Input) bool {
	form := v.dataForm
	if form == nil {
		return false
	}
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"):
			v.dataForm = nil
			return true
		case e.Is("enter"):
			v.submitDataForm(ctx)
			return true
		case e.Name == "paste" || (e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta):
			value := []rune(form.value)
			insert := []rune(strings.ReplaceAll(strings.ReplaceAll(e.Text, "\n", ""), "\r", ""))
			form.value = string(append(append(append([]rune(nil), value...), insert...), []rune{}...))
			form.err = ""
			return true
		}
	case *tern.Edit:
		if e.ID != "layer.data-form.input" {
			return false
		}
		text := []rune(form.value)
		if e.Len != len(utf16.Encode(text)) {
			return false
		}
		from, okFrom := runeOffset(text, e.From)
		to, okTo := runeOffset(text, e.To)
		if !okFrom || !okTo || to < from {
			return false
		}
		next := append(append(append([]rune(nil), text[:from]...), []rune(e.Text)...), text[to:]...)
		form.value, form.err = string(next), ""
		return true
	case *tern.Action:
		switch e.ID {
		case "layer.data-form.foot.cancel":
			v.dataForm = nil
			return true
		case "layer.data-form.foot.run":
			v.submitDataForm(ctx)
			return true
		}
	}
	return false
}

func (v *viewer) submitDataForm(ctx context.Context) {
	form := v.dataForm
	if form == nil || v.snapshot.DataAction == nil {
		return
	}
	value := strings.TrimSpace(form.value)
	if value == "" {
		form.err = "A value is required"
		return
	}
	request := DataActionRequest{Action: form.action, Table: form.table, Database: form.database, Kind: form.kind}
	switch form.action {
	case "schema-diff":
		request.Profile = value
	default:
		request.Path = value
		request.Format = formatFromPath(value)
	}
	text, err := v.snapshot.DataAction(ctx, request)
	if err != nil {
		form.err = err.Error()
		return
	}
	v.dataForm = nil
	if text != "" {
		v.message = text
	}
}

// formatFromPath guesses the data format from the file extension.
func formatFromPath(path string) string {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".json"):
		return "json"
	case strings.HasSuffix(lower, ".tsv"), strings.HasSuffix(lower, ".tab"):
		return "tsv"
	default:
		return "csv"
	}
}
