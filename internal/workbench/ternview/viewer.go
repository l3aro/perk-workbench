// Package ternview displays and edits workbench queries in a Tern surface.
package ternview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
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
	// ExplainOptions returns the commands supported for a valid statement.
	ExplainOptions func(string) []string
	// EditorLabel names the query tab ("SQL", "Command"); empty means SQL.
	EditorLabel string
	// Browse loads a bounded, read-only page for a schema object.
	Browse BrowseFunc
	// BrowseWrite executes a confirmed row write; nil leaves browse read-only.
	BrowseWrite BrowseWriteFunc
	// ScopeDiagram loads the objects and foreign keys in a database or schema.
	ScopeDiagram      func(context.Context, SchemaItem) (ScopeDiagramData, error)
	Chat              ChatSnapshot
	ChatRequest       func(context.Context, ChatRequest)
	Connection        *ConnectionSnapshot
	ConnectionRequest func(context.Context, ConnectionRequest)
	Plugin            *PluginSnapshot
	PluginRequest     func(context.Context, PluginRequest)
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
type SchemaItem struct{ Name, Database, Kind string }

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

// ScopeRelationship is one foreign key declared by Child.
type ScopeRelationship struct {
	Child SchemaItem
	Key   SchemaForeignKey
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
	notificationView         bool
	notificationRow          int
	notificationGeneration   uint64
	chatView                 bool
	chatDraft                []rune
	chatCursor               int
	chatDrafts               map[string]string
	chatPendingID            uint64
	chatPendingConversation  string
	chatPendingEdited        bool
	chatSwitchPending        uint64
	chatHistoryIndex         int
	chatHistoryDraft         string
	chatControl              string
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
	explainChoices           []string
	explainChoice            int
	message                  string
	cancel                   context.CancelFunc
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
	inspectWorkers       sync.WaitGroup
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
	browseMore           bool
	browseErr            error
	browseCancel         context.CancelFunc
	browseDone           chan browseResult
	browseWorkers        sync.WaitGroup
	browseRow, browseCol int
	browseWriteFn        BrowseWriteFunc
	browseWrite          *browseWriteState
	browseWriteDone      chan browseWriteResult
	browseWriteCancel    context.CancelFunc
	browseWriteWorkers   sync.WaitGroup
	connection           connectionUI
	plugin               pluginUI
}

func newViewer(s Snapshot) *viewer {
	draft := []rune(s.Statement)
	v := &viewer{snapshot: s, browse: s.Browse, browseWriteFn: s.BrowseWrite, draft: draft, cursor: len(draft), chatDrafts: make(map[string]string), chatHistoryIndex: -1}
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
	if !snapshot.Chat.Enabled && v.chatView {
		v.chatView, v.focus = false, 0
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
		} else if snapshot.SchemaForeignKeysRevision != oldForeignKeysRevision || snapshot.SchemaIndexesRevision != oldIndexesRevision {
			if v.inspectCancel != nil {
				v.inspectCancel()
			}
			v.inspectCancel, v.inspectDone = nil, nil
			v.inspection = SchemaInspection{}
			v.inspectErr = errors.New("Schema changed; retry structure")
		}
	}
	v.resultRow = min(v.resultRow, max(0, len(snapshot.Rows)-1))
	v.resultCol = min(v.resultCol, max(0, len(snapshot.Columns)-1))
}

func chatFocusReturned(oldFocus, newFocus int) bool {
	return (oldFocus == 10 || oldFocus == 11) && newFocus == 0
}

func (v *viewer) remapChatSnapshot(snapshot Snapshot) {
	oldID, newID := v.snapshot.Chat.ActiveID, snapshot.Chat.ActiveID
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
}

// Layout paths of the native workbench controls. Canonical view ids keep the
// event handlers independent of where the panes sit in the view tree.
// nativeGridCSS styles the cell-selectable result grid: compact native rows,
// hairline separators and an accent box around the selected cell.
const nativeGridCSS = `
.perk-grid { width: 100%; border-collapse: collapse; }
.perk-grid thead th { padding: 2px 10px; text-align: left; font-size: 11.5px; font-weight: 600; color: var(--ink3); border-bottom: 1px solid var(--l2); white-space: nowrap; }
.perk-grid th.perk-rownum, .perk-grid td.perk-rownum { width: 1%; text-align: right; padding-right: 8px; }
.perk-grid td { padding: 0 10px; font-family: var(--mono); font-size: 12px; line-height: 1.4; white-space: nowrap; border-bottom: 1px solid var(--l1); }
.perk-grid td.perk-rownum { color: var(--ink3); font-size: 11.5px; }
.perk-grid tbody tr:hover td { background: var(--l1); }
.perk-grid td[aria-selected="true"] { background: color-mix(in srgb, var(--accent) 12%, transparent); box-shadow: inset 0 0 0 2px var(--accent); }
[data-role^="schema-"]:not([data-role="schema-database"]):not([data-role="schema-schema"]) { padding-left: 18px; }
`

const (
	nativeWorkspaceID    = "main.body.right.workspace"
	nativeEditorID       = nativeWorkspaceID + ".editor"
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
		case strings.HasPrefix(rest, "actions."):
			return "dock." + rest
		}
		return "main." + flattenAnonymous(rest)
	case strings.HasPrefix(id, "main.body.right.query-log."):
		rest := strings.TrimPrefix(id, "main.body.right.query-log.")
		return "main.query-log." + flattenAnonymous(rest)
	case strings.HasPrefix(id, "main.body.sidebar."):
		rest := strings.TrimPrefix(id, "main.body.sidebar.")
		return "main." + flattenAnonymous(strings.TrimPrefix(rest, "actions."))
	}
	return id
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

func (v *viewer) view() tern.View {
	if v.snapshot.Connection != nil && v.snapshot.Connection.Open {
		return v.connectionView()
	}
	if v.snapshot.Plugin != nil && v.snapshot.Plugin.Open {
		return v.pluginView()
	}
	tabs := v.viewTabs()
	if v.chatView || v.notificationView {
		var content tern.Element
		if v.chatView {
			content = v.chatContent()
		} else {
			content = v.notificationContent()
		}
		return tern.View{Main: tern.Nodes{v.headerRow(), tabs, content}, Dock: v.statusDock(), Layer: v.workspaceLayer()}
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
			tabs.Items = append(tabs.Items,
				ui.Tab{ID: string(SchemaColumns), Label: ui.T("Columns")},
				ui.Tab{ID: string(SchemaIndexes), Label: ui.T("Indexes")},
				ui.Tab{ID: string(SchemaForeignKeys), Label: ui.T("Foreign Keys")})
		}
	} else if open && v.snapshot.ScopeDiagram != nil {
		kind := strings.ToLower(item.Kind)
		if kind == "database" || kind == "schema" {
			tabs.Items = append(tabs.Items, ui.Tab{ID: "diagram", Label: ui.T("Diagram")})
		}
	}
	if v.notificationView || len(v.snapshot.Notifications) > 0 {
		tabs.Items = append(tabs.Items, ui.Tab{ID: "notifications", Label: ui.T("Notifications")})
	}

	if v.snapshot.Chat.Enabled {
		tabs.Items = append(tabs.Items, ui.Tab{ID: "chat", Label: ui.T("Assistant")})
	}
	active := "query"
	switch {
	case v.chatView:
		active = "chat"
	case v.notificationView:
		active = "notifications"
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
	return v.focus != 3 && !v.inSidebar()
}

// inQueryLog reports whether the keys are driving the pinned query log.
func (v *viewer) inQueryLog() bool { return v.focus == 3 }

// headerRow mirrors the TUI header: the product mark on the left and the
// global controls at the right. The connection status belongs in the dock,
// not the header.
func (v *viewer) headerRow() ui.Row {
	end := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter}
	if v.snapshot.Connection != nil && v.snapshot.ConnectionRequest != nil {
		end.Children = append(end.Children, compactButton(ui.Button{Common: ui.Common{Key: "connections"}, Text: "Connections"}))
	}
	if v.snapshot.Plugin != nil && v.snapshot.PluginRequest != nil {
		end.Children = append(end.Children, compactButton(ui.Button{Common: ui.Common{Key: "plugins"}, Text: "Plugins", Keys: []string{"ctrl", "shift", "p"}}))
	}
	start := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Children: tern.Nodes{
		ui.Badge{Common: ui.Common{Tone: ui.ToneAccent}, Text: "PERK WORKBENCH"},
	}}
	return ui.Row{Common: ui.Common{Key: "header"}, Justify: ui.JustifyBetween, Align: ui.AlignCenter, Children: tern.Nodes{start, end}}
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
		Children: tern.Nodes{paneTitle("Databases", 1, v.inSidebar()), paneCount(len(databases), "database", "databases")},
	})
	cursor := len(utf16.Encode(v.filter[:v.filterCursor]))
	pane.Children = append(pane.Children, ui.Input{
		Common: ui.Common{Key: "schema-filter"},
		Field:  ui.Field{Text: string(v.filter), Cursor: &cursor, Placeholder: ui.T("filter")},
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
	if v.results || v.browseView || v.notificationView || v.chatView {
		return nil
	}
	var actions []tern.Element
	i := v.selectedSchema()
	if i < 0 {
		return actions
	}
	item := v.snapshot.Schema[i]
	if kind := strings.ToLower(item.Kind); kind == "database" || kind == "schema" {
		if v.snapshot.ScopeDiagram != nil {
			actions = append(actions, compactButton(ui.Button{Common: ui.Common{Key: "open-scope-diagram"}, Text: "Diagram", Keys: []string{"D"}}))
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
	}
	return actions
}

// compactButton keeps sidebar actions at the content density.
func compactButton(button ui.Button) ui.Button {
	button.Size = ui.SizeSM
	button.Variant = ui.ButtonQuiet
	return button
}

// workspacePane is the editor and its results, or the active browse view.
func (v *viewer) workspacePane(tabs ui.Tabs) tern.Element {
	pane := ui.Col{Common: ui.Common{Key: "workspace", Grow: 1}, Gap: ui.GapSM}
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Children: tern.Nodes{paneTitle("Workspace", 2, v.inWorkspace()), ui.Text{Spans: []ui.Span{{T: "Ctrl+Enter runs · Tab moves focus", S: "muted"}}}},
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
		Common: ui.Common{Key: "editor", Tone: v.editorTone(), Min: &ui.Bounds{H: ui.Lines(4)}},
		Field: ui.Field{
			Text:        string(v.draft),
			Cursor:      &cursor,
			Placeholder: ui.T("Enter a query…"),
			Lang:        lang,
			Variant:     ui.InputField,
		},
		MaxLines: 4,
	}
	if v.selecting && v.anchor != v.cursor {
		anchor := len(utf16.Encode(v.draft[:v.anchor]))
		editor.Anchor = &anchor
	}
	button := compactButton(ui.Button{Common: ui.Common{Key: "run"}, Text: "Run", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "enter"}})
	if v.cancel != nil {
		button.Text = "Cancel"
		button.Variant = ui.ButtonDanger
		button.Keys = []string{"ctrl", "c"}
	}
	pane.Children = append(pane.Children, editor, ui.Row{
		Common: ui.Common{Key: "actions"},
		Gap:    ui.GapSM,
		Wrap:   true,
		Children: ui.Nodes(button,
			compactButton(ui.Button{Common: ui.Common{Key: "explain"}, Text: "Explain draft"}),
			compactButton(ui.Button{Common: ui.Common{Key: "undo"}, Text: "Undo", Keys: []string{"ctrl", "z"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "redo"}, Text: "Redo", Keys: []string{"ctrl", "y"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "previous-query"}, Text: "Previous query", Keys: []string{"ctrl", "p"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "next-query"}, Text: "Next query", Keys: []string{"ctrl", "n"}})),
	})
	if len(v.snapshot.Columns) > 0 || v.results {
		first, last := v.resultWindow()
		pane.Children = append(pane.Children, resultGrid(v.snapshot, v.resultRow, v.resultCol, 0, gridOptions{
			PagePrev: first > 0,
			PageNext: last < len(v.snapshot.Rows),
			Pager:    len(v.snapshot.Rows) > resultPageRows,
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

// resultWindow returns the inclusive first and exclusive last row of the
// visible result page, one-based for display.
func (v *viewer) resultWindow() (int, int) {
	if len(v.snapshot.Rows) == 0 {
		return 0, 0
	}
	first := v.resultRow / resultPageRows * resultPageRows
	last := min(first+resultPageRows, len(v.snapshot.Rows))
	return first + 1, last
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
	if v.message != "" {
		status = v.message
	}
	return ui.Row{
		Common:   ui.Common{Key: "status"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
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
		if entry.Replayable {
			actions.Children = append(actions.Children,
				compactButton(ui.Button{Common: ui.Common{Key: logActionKey("load", v.logGeneration, v.logRow)}, Text: "Load", Keys: []string{"enter"}}),
				compactButton(ui.Button{Common: ui.Common{Key: logActionKey("explain", v.logGeneration, v.logRow)}, Text: "Explain"}))
			if entry.DirectReplay {
				actions.Children = append(actions.Children, compactButton(ui.Button{Common: ui.Common{Key: logActionKey("replay", v.logGeneration, v.logRow)}, Text: "Run"}))
			}
		}
	}
	pane.Children = append(pane.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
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
	return fmt.Sprintf("%s | fastest %s | slowest %s", summary, fastest.Round(time.Microsecond), slowest.Round(time.Microsecond))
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
			{ID: "time", Head: ui.T("Time"), Mono: true},
			{ID: "status", Head: ui.T("Status")},
			{ID: "statement", Head: ui.T("Statement"), Mono: true, Grow: 1},
			{ID: "duration", Head: ui.T("Duration"), Mono: true, Priority: 1},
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
		tone := ui.ToneSuccess
		switch entry.Status {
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
				"status":    ui.TextCell{Text: ui.T(entry.Status), Dot: tone},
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

// workspaceLayer holds the active modal: a destructive-query confirmation,
// an open browse write, an assistant write approval, or the explain picker.
func (v *viewer) workspaceLayer() tern.Element {
	var overlay tern.Element
	switch {
	case v.confirm != "":
		overlay = v.queryConfirmOverlay()
	case v.browseWrite != nil && v.browseWrite.Confirming:
		overlay = v.browseConfirmOverlay()
	case v.snapshot.Chat.Approval != nil && !v.chatApprovalHandled:
		overlay = v.chatConfirmOverlay()
	case len(v.explainChoices) > 0:
		overlay = v.explainOverlay()
	}
	if overlay == nil {
		return nil
	}
	return ui.Col{Children: tern.Nodes{overlay}}
}

// queryConfirmOverlay asks before running a statement that may modify data.
func (v *viewer) queryConfirmOverlay() tern.Element {
	return confirmSpec{
		Key:         "query-confirm",
		Title:       "Run statement?",
		Icon:        ui.IconWarn,
		Body:        []tern.Element{ui.Text{Spans: []ui.Span{{T: "This statement may modify data.", S: "muted"}}}, confirmCode(v.confirm)},
		AcceptLabel: "Run",
		Danger:      true,
		AcceptKey:   "ctrl+enter",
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
	body := []tern.Element{confirmCode(v.browseWriteSummary())}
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
		Body:        []tern.Element{confirmCode(approval.Statement)},
		AcceptLabel: "Approve write",
		Danger:      true,
	}.overlay()
}

// explainOverlay is the native explain-flavor picker.
func (v *viewer) explainOverlay() tern.Element {
	options := tern.Nodes{confirmCode(v.explainStatement)}
	for i, choice := range v.explainChoices {
		variant := ui.ButtonQuiet
		if i == v.explainChoice {
			variant = ui.ButtonPrimary
		}
		options = append(options, ui.Button{Common: ui.Common{Key: "option-" + strconv.Itoa(i)}, Text: choice, Variant: variant})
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
		Size:     ui.SizeSM,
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
		dock = append(dock, ui.Row{
			Common:  ui.Common{Key: "notification-popup"},
			Justify: ui.JustifyBetween,
			Align:   ui.AlignCenter,
			Children: tern.Nodes{
				ui.Text{Spans: []ui.Span{{T: "● ", S: "warning"}, {T: popup.Title, S: "strong"}, {T: " — " + popup.Description, S: "muted"}}},
				ui.Button{Common: ui.Common{Key: fmt.Sprintf("notification-%d", v.snapshot.NotificationPopupGeneration)}, Text: "View notifications", Variant: ui.ButtonQuiet, Size: ui.SizeSM},
			},
		})
	}
	left := []ui.Span{}
	if v.snapshot.ReadOnly {
		left = append(left, ui.Span{T: "READONLY", S: "warning strong"})
	}
	if v.snapshot.Product != "" {
		if len(left) > 0 {
			left = append(left, ui.Span{T: "  |  ", S: "muted"})
		}
		left = append(left, ui.Span{T: strings.TrimSpace(v.snapshot.Product + " " + v.snapshot.Version), S: "muted"})
	}
	if len(left) == 0 {
		left = append(left, ui.Span{T: "Ready", S: "muted"})
	}
	right := []ui.Span{
		{T: "Ctrl+Enter", S: "key"}, {T: " run  ", S: "muted"},
		{T: "Ctrl+C", S: "key"}, {T: " cancel  ", S: "muted"},
		{T: "Tab", S: "key"}, {T: " focus", S: "muted"},
	}
	if v.snapshot.Chat.Enabled {
		right = append(right, ui.Span{T: "  " + "Ctrl+G", S: "key"}, ui.Span{T: " assistant", S: "muted"})
	}
	dock = append(dock, ui.Row{
		Common:   ui.Common{Key: "status"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: tern.Nodes{ui.Text{Spans: left}, ui.Text{Spans: right}},
	})
	return dock
}

func (v *viewer) schemaList() ui.List {
	matches := v.schemaMatches()
	list := ui.List{CommonWithoutMax: ui.CommonWithoutMax{Key: "schema"}, Empty: ui.T("No schema items"), Max: ui.MaxFrac(0.8)}
	if len(v.filter) > 0 && len(v.snapshot.Schema) > 0 {
		list.Empty = ui.T("No matching schema items")
	}
	for _, i := range matches {
		list.Children = append(list.Children, v.schemaListItem(i, v.snapshot.Schema[i]))
	}
	if len(matches) > 0 {
		list.Selected = nativeSchemaListID + ".item" + strconv.Itoa(v.selectedSchema())
	}
	return list
}

// schemaListItem draws one schema object the way the TUI tree does: a
// bold database with its object count on the right, and each object under
// it as a plain name with a kind icon. While filtering, the row keeps the
// database and kind so duplicate names stay distinguishable.
func (v *viewer) schemaListItem(i int, item SchemaItem) ui.Item {
	kind := strings.ToLower(item.Kind)
	row := ui.Item{Common: ui.Common{Key: "item" + strconv.Itoa(i), Role: "schema-" + kind}, Label: ui.T(item.Name)}
	switch kind {
	case "database", "schema":
		row.Icon = ui.IconDatabase
		row.Label = ui.Spans(ui.Span{T: item.Name, S: "strong"})
		row.Value = ui.T("(" + strconv.Itoa(v.schemaObjectCount(item)) + ")")
	case "table", "collection":
		row.Icon = ui.IconGrid
	case "view":
		row.Icon = ui.IconEye
	case "index":
		row.Icon = ui.IconKey
	default:
		row.Icon = ui.IconFile
	}
	if len(v.filter) > 0 {
		if item.Database != "" {
			row.Detail = ui.T(item.Database + " · " + item.Kind)
		} else {
			row.Detail = ui.T(item.Kind)
		}
	}
	return row
}

// schemaObjectCount counts the objects a database or schema holds; the
// group rows themselves are not objects.
func (v *viewer) schemaObjectCount(group SchemaItem) int {
	name := schemaDatabase(group)
	count := 0
	for _, item := range v.snapshot.Schema {
		switch strings.ToLower(item.Kind) {
		case "database", "schema":
			continue
		}
		if strings.EqualFold(schemaDatabase(item), name) || strings.EqualFold(item.Database, group.Name) {
			count++
		}
	}
	return count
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
	if len(v.filter) > 0 {
		namespaces := make(map[string]struct{})
		for _, item := range v.snapshot.Schema {
			if item.Kind == "schema" {
				namespaces[item.Database+"\x00"+item.Name] = struct{}{}
			}
		}
		targets := make([]string, len(v.snapshot.Schema))
		for i, item := range v.snapshot.Schema {
			name, namespace := item.Name, ""
			if item.Kind == "schema" {
				namespace = item.Name
			} else if prefix, suffix, ok := strings.Cut(item.Name, "."); ok {
				if _, exists := namespaces[item.Database+"\x00"+prefix]; exists {
					namespace, name = prefix, suffix
				}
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
		if !strings.EqualFold(item.Kind, "database") {
			if v.collapsedDatabases[item.Database] {
				continue
			}
			if !strings.EqualFold(item.Kind, "schema") {
				if namespace, _, ok := strings.Cut(item.Name, "."); ok && v.collapsedSchemas[item.Database+"\x00"+namespace] {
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
	options := sharedsql.BrowseOptions{Offset: offset, Limit: browsePageSize, Columns: slices.Clone(v.browseColumns)}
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
	Mode       string // insert, edit, delete
	Row        int
	Column     int
	Columns    []BrowseColumn
	Values     []string
	Cursors    []int
	Nulls      []bool
	Defaults   []bool
	Confirming bool
	Saving     bool
	Focus      int
	Err        string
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
		Focus:    -1,
		Columns:  slices.Clone(info.Columns),
		Values:   make([]string, len(info.Columns)),
		Cursors:  make([]int, len(info.Columns)),
		Nulls:    make([]bool, len(info.Columns)),
		Defaults: make([]bool, len(info.Columns)),
	}
	for i := range state.Defaults {
		state.Defaults[i] = true
	}
	v.browseWrite = state
	v.focus = 2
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
	v.browseWrite = nil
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
		v.loadBrowse(ctx, v.browseOffset+browsePageSize)
	} else {
		if v.browseOffset == 0 {
			return false
		}
		v.loadBrowse(ctx, max(0, v.browseOffset-browsePageSize))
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
			compactButton(ui.Button{Common: ui.Common{Key: "write-insert"}, Text: "Insert row"}),
			compactButton(ui.Button{Common: ui.Common{Key: "write-edit"}, Text: "Edit cell"}),
			compactButton(ui.Button{Common: ui.Common{Key: "write-delete"}, Text: "Delete row"}))
	}
	content.Children = append(content.Children, ui.Row{Gap: ui.GapSM, Wrap: true, Children: actions})
	if info := v.browseSnapshot.BrowseWriteInfo; info != nil && !info.Enabled && !info.ReadOnly {
		content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: "Writes unavailable: " + info.Reason, S: "muted"}}})
	}
	if v.browseWrite != nil && !v.browseWrite.Confirming {
		content.Children = append(content.Children, v.browseWritePanel()...)
		content.Children = append(content.Children, ui.Button{Common: ui.Common{Key: "close"}, Text: "Close browse"})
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
					Sortable: true,
					Sort:     v.browseSort,
					PagePrev: v.browseOffset > 0,
					PageNext: v.browseMore,
					Pager:    true,
					Hint:     "/ filter | r reset | s sort column",
					Status:   fmt.Sprintf("%s | %d-%d | %d/%d | page %d", v.browseItem.Name, first, last, position, rows, v.browseOffset/browsePageSize+1),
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
			ui.Input{Common: ui.Common{Key: "filter-value", Grow: 1}, Field: ui.Field{Text: string(v.browseFilterValue), Cursor: &cursor, Placeholder: ui.T("Filter value (empty is valid)")}},
			compactButton(ui.Button{Common: ui.Common{Key: "filter-apply"}, Text: "Apply filter"}),
		}})
	} else {
		nodes = append(nodes, compactButton(ui.Button{Common: ui.Common{Key: "filter-apply"}, Text: "Apply filter"}))
	}
	return nodes
}

// browseWritePanel renders the open insert/edit/delete form.
func (v *viewer) browseWritePanel() tern.Nodes {
	state := v.browseWrite
	var nodes tern.Nodes
	switch state.Mode {
	case "insert":
		nodes = append(nodes, ui.Text{Text: "Insert row · every column starts on DEFAULT"})
	case "edit":
		nodes = append(nodes, ui.Text{Text: fmt.Sprintf("Edit %s · row %d", state.Columns[0].Name, v.browseOffset+state.Row+1)})
	case "delete":
		nodes = append(nodes, ui.Text{Text: fmt.Sprintf("Delete row %d?", v.browseOffset+state.Row+1)})
	}
	if state.Mode != "delete" {
		for i, column := range state.Columns {
			label := column.Name + " (" + column.Type + ")"
			switch {
			case state.Nulls[i]:
				label += " · NULL"
			case state.Defaults != nil && state.Defaults[i]:
				label += " · DEFAULT"
			}
			nodes = append(nodes, ui.Text{Text: label})
			if state.Mode == "insert" && state.Defaults[i] {
				nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: "Value is ignored while DEFAULT is selected", S: "muted"}}})
			}
			cursor := state.Cursors[i]
			nodes = append(nodes, ui.Input{
				Common: ui.Common{Key: "write-field-" + strconv.Itoa(i)},
				Field:  ui.Field{Text: state.Values[i], Cursor: &cursor, Placeholder: ui.T("Value")},
			})
			buttons := tern.Nodes{
				compactButton(ui.Button{Common: ui.Common{Key: "write-value-" + strconv.Itoa(i)}, Text: "VALUE"}),
			}
			if column.Nullable {
				buttons = append(buttons, compactButton(ui.Button{Common: ui.Common{Key: "write-null-" + strconv.Itoa(i)}, Text: "NULL"}))
			}
			if state.Mode == "insert" {
				buttons = append(buttons, compactButton(ui.Button{Common: ui.Common{Key: "write-default-" + strconv.Itoa(i)}, Text: "DEFAULT"}))
			}
			nodes = append(nodes, ui.Row{Gap: ui.GapSM, Wrap: true, Children: buttons})
		}
	}
	if state.Err != "" {
		nodes = append(nodes, ui.Text{Spans: []ui.Span{{T: state.Err, S: "error"}}})
	}
	switch {
	case state.Saving:
		nodes = append(nodes, ui.Text{Text: "Writing…"})
	default:
		nodes = append(nodes, ui.Button{Common: ui.Common{Key: "write-review"}, Text: "Review write"}, ui.Button{Common: ui.Common{Key: "write-cancel"}, Text: "Cancel"})
	}
	return nodes
}

// browseWriteSummary is the confirmation text for the open write.
func (v *viewer) browseWriteSummary() string {
	state := v.browseWrite
	switch state.Mode {
	case "insert":
		var parts []string
		for i, column := range state.Columns {
			switch {
			case state.Defaults[i]:
				continue
			case state.Nulls[i]:
				parts = append(parts, column.Name+" = NULL")
			default:
				parts = append(parts, column.Name+" = "+strconv.Quote(state.Values[i]))
			}
		}
		if len(parts) == 0 {
			return "Insert one row using engine defaults for every column?"
		}
		return "Insert one row with " + strings.Join(parts, ", ") + "?"
	case "edit":
		value := strconv.Quote(state.Values[0])
		if state.Nulls[0] {
			value = "NULL"
		}
		return fmt.Sprintf("Update row %d: %s = %s?", v.browseOffset+state.Row+1, state.Columns[0].Name, value)
	default:
		return fmt.Sprintf("Delete row %d? This cannot be undone.", v.browseOffset+state.Row+1)
	}
}

func (v *viewer) closeInspect() {
	if v.inspectCancel != nil {
		v.inspectCancel()
	}
	v.inspectCancel, v.inspectDone = nil, nil
	v.inspectOpen = false
	v.inspection, v.inspectErr = SchemaInspection{}, nil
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
	v.closeInspect()
	v.closeBrowse()
	v.closeScopeDiagram()
	v.schemaRow, v.inspectItem, v.inspectOpen = i, i, true
	v.targetItem, v.targetOpen = item, true
	v.loadInspectSection(ctx, section)
	return true
}

func (v *viewer) loadInspectSection(ctx context.Context, section SchemaSection) {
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
}

func (v *viewer) structureView() el.Div {
	item := v.snapshot.Schema[v.inspectItem]
	content := el.Div{Common: ui.Common{Key: "structure"}}
	content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: item.Name, S: "muted"}}})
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
			{ID: "name", Head: ui.T("Column"), Mono: true},
			{ID: "type", Head: ui.T("Type"), Mono: true},
			{ID: "nullable", Head: ui.T("Nullable")},
			{ID: "default", Head: ui.T("Default"), Mono: true, Priority: 1},
			{ID: "key", Head: ui.T("Key"), Priority: 2},
			{ID: "attributes", Head: ui.T("Attributes"), Priority: 3},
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
			{ID: "name", Head: ui.T("Index"), Mono: true},
			{ID: "columns", Head: ui.T("Columns"), Mono: true},
			{ID: "unique", Head: ui.T("Unique"), Priority: 1},
			{ID: "primary", Head: ui.T("Primary"), Priority: 2},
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
			{ID: "name", Head: ui.T("Foreign key"), Mono: true},
			{ID: "columns", Head: ui.T("Columns"), Mono: true},
			{ID: "references", Head: ui.T("References"), Mono: true},
			{ID: "on-delete", Head: ui.T("On delete"), Priority: 1},
			{ID: "on-update", Head: ui.T("On update"), Priority: 2},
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
	resultPageCols = 3
)

// resultGrid keeps both dimensions bounded while navigation exposes every cell.
// gridOptions carries the browse-only behavior of a result grid: sortable
// headers and the arrow on the sorted column. Query results pass none.
type gridOptions struct {
	Sortable bool
	Sort     *sharedsql.BrowseSort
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
	grid := el.Div{Common: ui.Common{Key: "results"}}
	if len(snapshot.Columns) == 0 {
		grid.Children = append(grid.Children, ui.Text{Text: "No result columns"})
		return grid
	}
	col = min(max(col, 0), len(snapshot.Columns)-1)
	colStart := col / resultPageCols * resultPageCols
	colEnd := min(colStart+resultPageCols, len(snapshot.Columns))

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
		start := row / resultPageRows * resultPageRows
		end := min(start+resultPageRows, len(snapshot.Rows))
		for i := start; i < end; i++ {
			line := el.Tr{Common: ui.Common{Key: "row-" + strconv.Itoa(i)}, Children: ui.Nodes(el.Td{Class: "perk-rownum", Text: strconv.Itoa(rowOffset + i + 1)})}
			for j := colStart; j < colEnd; j++ {
				value := resultCell(snapshot, i, j)
				selected := i == row && j == col
				label := fmt.Sprintf("Row %d, column %d (%s): %s", rowOffset+i+1, j+1, snapshot.Columns[j], value)
				line.Children = append(line.Children, el.Td{
					Common: ui.Common{Key: "cell-" + strconv.Itoa(i) + "-" + strconv.Itoa(j), Aria: label, Actions: &ui.Actions{Click: "select-cell"}},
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
			if !v.snapshot.Chat.Enabled && v.chatView {
				v.chatView, v.focus = false, 0
			}
		}
		v.resultRow = 0
		v.resultCol = 0
		if !v.notificationView && !v.chatView {
			v.results, v.logView, v.browseView = true, false, false
			if v.focus != 0 {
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
	v.chatView, v.notificationView, v.browseView, v.logView = false, false, false, false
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

func (v *viewer) openExplain(statement string) {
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

// chooseExplain loads one explain flavor in front of the statement.
func (v *viewer) chooseExplain(index int) bool {
	if index < 0 || index >= len(v.explainChoices) {
		return false
	}
	statement := v.explainChoices[index] + "\n" + v.explainStatement
	v.explainStatement, v.explainChoices = "", nil
	v.loadStatement(statement)
	v.message = "Explain loaded; Next query restores the previous draft"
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
	pos := v.cursor
	if right {
		for pos < len(v.draft) && class(v.draft[pos]) == 0 {
			pos++
		}
		if pos < len(v.draft) {
			kind := class(v.draft[pos])
			for pos < len(v.draft) && class(v.draft[pos]) == kind {
				pos++
			}
		}
	} else {
		for pos > 0 && class(v.draft[pos-1]) == 0 {
			pos--
		}
		if pos > 0 {
			kind := class(v.draft[pos-1])
			for pos > 0 && class(v.draft[pos-1]) == kind {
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

func (v *viewer) key(key tern.Key) bool {
	if v.focus != 0 || key.Ctrl || key.Alt || key.Meta || key.Name != "up" && key.Name != "down" {
		v.verticalColumnSet = false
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
		case key.Is("home"), key.Is("ctrl+a"):
			*cursor = 0
		case key.Is("end"), key.Is("ctrl+e"):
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
		return true
	}
	if key.Is("tab") || key.Is("shift+tab") {
		v.notificationView = false
		switch {
		case v.scopeOpen && v.focus == 1 && !key.Shift:
			v.focus = 9
		case v.scopeOpen && v.focus == 2 && key.Shift:
			v.focus = 9
		case v.focus == 9 && key.Shift:
			v.focus = 1
		case v.focus == 9:
			v.focus = 2
		case key.Shift:
			v.focus = (v.focus + 3) % 4
		default:
			v.focus = (v.focus + 1) % 4
		}
		if v.focus > 0 {
			v.browseView = false
			v.results = v.focus == 2
			v.logView = v.focus == 3
		}
		return true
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
		row, count := &v.schemaRow, len(v.snapshot.Schema)
		if v.logView {
			row, count = &v.logRow, len(v.snapshot.QueryLog)
		} else if v.results {
			row, count = &v.resultRow, len(v.snapshot.Rows)
		}
		switch {
		case v.logView && key.Is("enter"):
			return v.loadLogQuery()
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
	if v.snapshot.Connection != nil && v.snapshot.Connection.Open {
		return v.connectionInput(ctx, input)
	}
	if v.snapshot.Plugin != nil && v.snapshot.Plugin.Open {
		return v.pluginInput(ctx, input)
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
		if v.inspect == nil || v.results || v.logView || v.notificationView || v.chatView {
			return
		}
		if item := v.selectedSchema(); item >= 0 && inspectable(v.snapshot.Schema[item]) {
			v.startInspect(ctx)
		}
	}()
	switch e := input.(type) {
	case tern.Key:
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
		if len(v.explainChoices) > 0 {
			switch {
			case e.Is("escape"):
				v.explainStatement, v.explainChoices = "", nil
			case e.Is("up"), e.Is("k"):
				v.explainChoice = max(0, v.explainChoice-1)
			case e.Is("down"), e.Is("j"):
				v.explainChoice = min(len(v.explainChoices)-1, v.explainChoice+1)
			case e.Is("enter"):
				v.chooseExplain(v.explainChoice)
			case len(e.Text) == 1 && e.Text >= "1" && e.Text <= "9":
				v.chooseExplain(int(e.Text[0] - '1'))
			}
			return true, false
		}
		if v.writeFieldKey(e) {
			return true, false
		}
		if v.snapshot.Chat.Enabled && e.Is("ctrl+g") {
			v.openChat()
			return true, false
		}
		if v.chatView && (v.focus == 10 || v.focus == 11) {
			before := string(v.chatDraft)
			changed := v.chatKey(ctx, e)
			if before != string(v.chatDraft) {
				v.saveChatDraft(ctx)
			}
			return changed, false
		}
		if v.scopeOpen && v.focus == 9 {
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
		if v.notificationView && (v.focus == 7 || v.focus == 8) {
			if changed, handled := v.notificationKey(e); handled {
				return changed, false
			}
		}
		if e.Is("ctrl+b") && v.browseOpen {
			v.notificationView = false
			v.browseView, v.results, v.logView, v.focus = true, false, false, 2
			return true, false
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
			if v.scopeOpen && !v.results && !v.logView && !v.browseView && !v.notificationView {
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
				v.closeInspect()
				return true, false
			}
			if v.confirm != "" {
				v.confirm = ""
				v.message = "Cancelled"
				return true, false
			}
			return false, v.snapshot.Connection == nil || !v.snapshot.Connection.Locked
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
		case e.Is("d") && v.focus == 1 && !v.results && !v.logView && !v.browseView && !v.notificationView:
			return v.startScopeDiagram(ctx), false
		case e.Is("b") && v.focus == 1 && !v.results && !v.logView && !v.browseView:
			if v.browseOpen {
				v.browseView, v.results, v.logView, v.focus = true, false, false, 2
				return true, false
			}
			return v.startBrowse(ctx), false
		case e.Is("enter") && v.focus == 1 && !v.results && !v.logView:
			if v.toggleSchemaGroup() {
				return true, false
			}
			return v.startInspect(ctx), false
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
		if index, ok := strings.CutPrefix(e.ID, "main.browse.write-field-"); ok && v.browseWrite != nil && !v.browseWrite.Saving {
			i, err := strconv.Atoi(index)
			if err == nil && i >= 0 && i < len(v.browseWrite.Values) {
				v.browseWrite.Focus = i
				return true, false
			}
		}
		if e.ID == "main.chat.input" && v.chatView {
			v.focus = 10
			return true, false
		}
		if e.ID == "main.notifications.description" && v.notificationView {
			v.focus = 8
			return true, false
		}
		if e.ID == "main.results.detail" && v.results ||
			e.ID == "main.browse.results.detail" && v.browseView {
			v.focus = 6
			return true, false
		}
		if e.ID == "main.browse.filter-value" && v.browseView {
			v.focus = 5
			return true, false
		}
		if e.ID == "main.schema-filter" {
			v.focus, v.results, v.logView = 4, false, false
			return true, false
		}
		if e.ID == "dock.editor" {
			v.chatView = false
			v.focus = 0
			return true, false
		}
	case *tern.Select:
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

		case "main.tabs":
			switch e.Item {
			case "chat":
				if v.snapshot.Chat.Enabled {
					v.openChat()
					return true, false
				}
			case "notifications":
				v.openNotifications(false)
				return true, false
			case "browse":
				item, open := v.openSchemaItem()
				if !open {
					selected := v.selectedSchema()
					if selected < 0 {
						return false, false
					}
					item = v.snapshot.Schema[selected]
				}
				if !inspectable(item) {
					return false, false
				}
				v.chatView, v.notificationView, v.results, v.logView = false, false, false, false
				if v.inspectOpen {
					v.closeInspect()
				}
				if v.scopeOpen {
					v.closeScopeDiagram()
				}
				if !v.browseOpen && !v.startBrowseItem(ctx, item) {
					return false, false
				}
				v.browseView, v.focus = true, 2
				return true, false
			case string(SchemaColumns), string(SchemaIndexes), string(SchemaForeignKeys):
				section := SchemaSection(e.Item)
				item, open := v.openSchemaItem()
				if !open {
					return false, false
				}
				v.chatView, v.notificationView, v.browseView, v.results = false, false, false, false
				if v.scopeOpen {
					v.closeScopeDiagram()
				}
				if !v.inspectOpen || v.inspectItem != slices.Index(v.snapshot.Schema, item) {
					return v.startInspectItem(ctx, item, section), false
				}
				if section != v.inspectSection {
					v.loadInspectSection(ctx, section)
				}
				v.focus = 1
				return true, false
			case "diagram":
				item, open := v.openSchemaItem()
				if !open {
					return false, false
				}
				v.chatView, v.notificationView, v.browseView = false, false, false
				if v.inspectOpen {
					v.closeInspect()
				}
				if !v.scopeOpen {
					return v.startScopeDiagramItem(ctx, item), false
				}
				v.focus = 9
				return true, false
			case "query":
				v.chatView, v.notificationView, v.browseView, v.results, v.logView = false, false, false, false, false
				if v.inspectOpen {
					v.closeInspect()
				}
				if v.scopeOpen {
					v.closeScopeDiagram()
				}
				v.focus = 0
				return true, false
			}
		case "main.notifications.list":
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
		case "main.schema":
			item := e.Item
			if index := strings.LastIndex(item, ".item"); index >= 0 {
				item = item[index+len(".item"):]
			}
			i, err := strconv.Atoi(item)
			if err == nil {
				for _, match := range v.schemaMatches() {
					if i == match {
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
			}
		}
	case *tern.Action:
		if strings.HasPrefix(e.ID, "layer.chat-confirm-") {
			return v.chatAction(ctx, e.ID), false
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
				return v.chooseExplain(i), false
			}
		}
		if e.ID == "layer.explain-picker.foot.cancel" {
			v.explainStatement, v.explainChoices = "", nil
			return true, false
		}
		if v.chatView && strings.HasPrefix(e.ID, "main.chat.") {
			return v.chatAction(ctx, e.ID), false
		}
		if v.snapshot.NotificationPopup != nil && e.ID == fmt.Sprintf("dock.notification-%d", v.snapshot.NotificationPopupGeneration) {
			v.openNotifications(true)
			return true, false
		}
		if v.notificationView && e.ID == "main.notifications.description" && e.Act == "focus-detail" {
			v.focus = 8
			return true, false
		}
		if v.notificationView && (e.ID == "main.notifications.prevpage" || e.ID == "main.notifications.nextpage") {
			delta := -1
			if e.ID == "main.notifications.nextpage" {
				delta = 1
			}
			v.moveNotificationPage(delta)
			v.focus = 7
			return true, false
		}
		if v.logRow >= 0 && v.logRow < len(v.snapshot.QueryLog) {
			switch e.ID {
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
		if e.Act == "sort" && v.browseView && e.ID == "main.browse.results.table" {
			return v.sortBrowseFromHeader(ctx, e.Value), false
		}
		if e.Act == "select-cell" {
			row, col, ok := gridCellFromID(e.ID)
			if !ok {
				return false, false
			}
			if v.browseView {
				start := v.browseRow / resultPageRows * resultPageRows
				colStart := v.browseCol / resultPageCols * resultPageCols
				if row >= start && row < min(start+resultPageRows, len(v.browseSnapshot.Rows)) && col >= colStart && col < min(colStart+resultPageCols, len(v.browseColumns)) {
					v.browseRow, v.browseCol, v.focus = row, col, 2
					return true, false
				}
				return false, false
			}
			if v.results {
				start := v.resultRow / resultPageRows * resultPageRows
				colStart := v.resultCol / resultPageCols * resultPageCols
				if row >= start && row < min(start+resultPageRows, len(v.snapshot.Rows)) && col >= colStart && col < min(colStart+resultPageCols, len(v.snapshot.Columns)) {
					v.resultRow, v.resultCol, v.focus, v.results, v.logView = row, col, 2, true, false
					return true, false
				}
			}
			return false, false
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
		case "main.browse.write-insert":
			return v.openBrowseInsert(), false
		case "main.browse.write-edit":
			return v.openBrowseEdit(), false
		case "main.browse.write-delete":
			return v.openBrowseDelete(), false
		case "main.browse.write-review":
			if v.browseWrite != nil && v.browseWriteDone == nil {
				if _, err := v.browseWriteRequest(); err != nil {
					v.browseWrite.Err = err.Error()
					return true, false
				}
				v.browseWrite.Confirming = true
				return true, false
			}
			return false, false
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
			v.openExplain(string(v.draft))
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

// Run displays the viewer until closed, returning the final editor draft.
// The caller must release any other terminal UI before invoking it.
func Run(ctx context.Context, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), inspect SchemaInspectFunc, in io.Reader, out io.Writer) (draft string, err error) {
	return RunWithUpdates(ctx, snapshot, query, inspect, nil, in, out)
}

// RunWithUpdates displays the viewer and applies immutable, authoritative
// snapshots from updates until it closes. A closed updates channel is ignored.
func RunWithUpdates(ctx context.Context, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), inspect SchemaInspectFunc, updates <-chan Snapshot, in io.Reader, out io.Writer) (draft string, err error) {
	v := newViewer(snapshot)
	v.inspect = inspect
	defer func() { v.stop(); draft = string(v.draft) }()
	session, err := tern.Connect(ctx, tern.Options{App: "perk-workbench", Features: []string{tern.FeatureEdit}, In: in, Out: out})
	if err != nil {
		return draft, fmt.Errorf("connect Tern viewer: %w", err)
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	surface, err := session.Open(tern.SurfaceOptions{Mode: tern.Screen, Title: "Perk Workbench", Font: tern.FontSans, Discard: true})
	if err != nil {
		return draft, fmt.Errorf("open Tern viewer: %w", err)
	}
	defer func() { err = errors.Join(err, surface.Close()) }()
	if err := surface.Stylesheet("perk-workbench", nativeGridCSS); err != nil {
		return draft, fmt.Errorf("style Tern viewer: %w", err)
	}
	if err := surface.Render(v.view()); err != nil {
		return draft, fmt.Errorf("render Tern viewer: %w", err)
	}
	if err := surface.Focus(nativeEditorID); err != nil {
		return draft, fmt.Errorf("focus Tern editor: %w", err)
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
	for {
		var changed bool
		var focusAfterRender *string
		select {
		case <-ctx.Done():
			return draft, ctx.Err()
		case snapshot, ok := <-updates:
			if !ok {
				updates = nil
				continue
			}
			oldFocus := v.focus
			v.updateSnapshot(snapshot)
			if oldFocus == 8 && v.focus != 8 {
				if err := surface.Focus(""); err != nil {
					return draft, fmt.Errorf("focus Tern viewer: %w", err)
				}
			} else if chatFocusReturned(oldFocus, v.focus) {
				id := nativeEditorID
				focusAfterRender = &id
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
			if oldFocus == 8 && v.focus != 8 {
				if err := surface.Focus(""); err != nil {
					return draft, fmt.Errorf("focus Tern viewer: %w", err)
				}
			} else if chatFocusReturned(oldFocus, v.focus) {
				id := nativeEditorID
				focusAfterRender = &id
			}
			changed = true
		case result := <-v.inspectDone:
			v.finishInspect(result)
			changed = true
		case result := <-v.scopeDone:
			v.finishScopeDiagram(result)
			changed = true
		case result := <-v.browseDone:
			v.finishBrowse(result)
			changed = true
		case result := <-v.browseWriteDone:
			v.finishBrowseWrite(ctx, result)
			changed = true
		case next := <-inputs:
			if next.err != nil {
				return draft, next.err
			}
			oldFocus := v.focus
			var stop bool
			changed, stop = v.input(ctx, query, next.input)
			if stop {
				return draft, nil
			}
			_, requestedFocus := next.input.(*tern.Focus)
			action, isAction := next.input.(*tern.Action)
			editorAction := isAction && (action.ID == "dock.actions.undo" || action.ID == "dock.actions.redo" || action.ID == "dock.actions.previous-query" || action.ID == "dock.actions.next-query" || strings.HasPrefix(action.ID, "main.query-log.load-") && changed)
			// Detail editors receive focus directly from Tern. Clearing focus here
			// would immediately remove their caret and prevent text selection.
			if v.focus != 6 && v.focus != 8 && (oldFocus != v.focus || requestedFocus || editorAction) {
				id := ""
				if v.focus == 0 {
					id = nativeEditorID
				} else if v.focus == 4 {
					id = nativeSchemaFilterID
				} else if v.focus == 10 {
					id = "main.chat.input"
				}
				focusAfterRender = &id
			}
		}
		if changed {
			if err := surface.Render(v.view()); err != nil {
				return draft, fmt.Errorf("render Tern viewer: %w", err)
			}
		}
		if focusAfterRender != nil {
			if err := surface.Focus(*focusAfterRender); err != nil {
				return draft, fmt.Errorf("focus Tern viewer: %w", err)
			}
		}
	}
}
