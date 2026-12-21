package app

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/core"
	"github.com/l3aro/perk-workbench/internal/database"
	"github.com/l3aro/perk-workbench/internal/log"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/browse"
	"github.com/l3aro/perk-workbench/internal/workbench/chat"
	"github.com/l3aro/perk-workbench/internal/workbench/connection"
	"github.com/l3aro/perk-workbench/internal/workbench/notification"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	"github.com/l3aro/perk-workbench/internal/workbench/querylog"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	"github.com/l3aro/perk-workbench/third_party/bubbles/list"
	"github.com/l3aro/perk-workbench/third_party/bubbles/table"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

const compactWidth = 90
const defaultBrowsePageSize = core.BrowsePageSize

type modelState = core.State
type focus = core.Focus
type workspaceTab = core.Tab

const (
	stateConnection = core.StateConnection
	statePicking    = core.StatePicking
	stateOpening    = core.StateOpening
	stateReady      = core.StateReady
	stateFailure    = core.StateFailure

	focusSchema    = core.FocusSchema
	focusWorkspace = core.FocusWorkspace
	focusQueryLog  = core.FocusQueryLog
	focusChat      = core.FocusChat

	tabStructure   = core.TabStructure
	tabBrowse      = core.TabBrowse
	tabQuery       = core.TabSQL
	tabIndexes     = core.TabIndexes
	tabForeignKeys = core.TabForeignKeys
	tabDiagram     = core.TabDiagram
	tabCustom      = core.TabCustom
)

type Model struct {
	core.Workflow
	// Global lifecycle: application context, database opener, and the
	// connection scope that binds query log, notifications, and chat
	// history to the active profile. Feature-owned state lives in the
	// grouped structs below; root coordinates, features render.
	appContext        context.Context
	openDatabase      OpenDatabase
	reconnectPending  bool
	openTag           uint64
	serviceGeneration uint64
	// connectionID is the active history scope: the profile ID for most
	// products, and profile+database for PostgreSQL so switching databases
	// keeps history stable per actual database.
	connectionID string
	// profileID is the saved connection profile identity. PostgreSQL scopes
	// append the database to connectionID, so profile lookups must use this
	// field (or connectionProfileID) instead.
	profileID string
	// connectionTarget is the full opener target (driver prefix intact)
	// of the current connection, captured at open time.
	connectionTarget string
	connectionPlugin string
	// tunnel owns the active SSH tunnel, when the connection runs through
	// one. It outlives individual service opens during PostgreSQL database
	// switches and is closed on disconnect or replaced by a new connection.
	tunnel        *sshTunnelHandle
	databaseInfo  sharedsql.DatabaseInfo
	queryLanguage sharedsql.QueryLanguage
	keybindings   Keybindings
	// noQuit locks the session: every in-app quit affordance (Ctrl+C,
	// Ctrl+Q, the header quit button, the palette quit entry, and the
	// footer hints) is disabled. The program still exits when its context
	// is cancelled, so the embedding host owns session teardown.
	noQuit         bool
	readOnlyForced bool
	autoTernViewer bool
	ternSession    uint64
	ternRuntime    *TernRuntime
	ternActive     *ternSessionState
	vimMode        bool
	configPath     string
	pluginControl  PluginControl
	connection     connectionState
	schema         schemaState
	queryLog       queryState
	browse         browseState
	workspace      workspaceViewState
	notifications  notificationState
	overlay        overlayState
	aiConfigPath   string
	aiConfigLoader func() (chat.Client, error)
	layout         layoutState
	chat           chatState
}

// editorLanguage returns the active query editor language. A zero value
// (no advertisement, e.g. before any successful open) falls back to the
// legacy SQL default so a fresh session presents SQL exactly as before.
func (m Model) editorLanguage() sharedsql.QueryLanguage {
	return sharedsql.NormalizeQueryLanguage(m.queryLanguage)
}

// isSQLLanguage reports whether the active query editor language is
// SQL — the only language with relational completion and validation.
func (m Model) isSQLLanguage() bool {
	return m.editorLanguage().Lexer == "sql"
}

// chatState owns the assistant pane's root half: the chat component
// (input, viewport, runs, tool rounds, rendering) plus the root-side
// write-confirmation overlay.
type chatState struct {
	component chat.Model
	// writeConfirmation is the root-owned dialog for an assistant
	// sql_write call awaiting approval; writePending carries the request
	// until the dialog resolves.
	writeConfirmation *confirmationDialog
	writePending      *chat.WriteRequest
	writeQueue        []chat.WriteRequest
	workers           *chatDBWorkers
	nativeDrafts      map[string]string
}

// connectionState owns the connection screen's root half: the database
// file picker. The profile form, recent list/filter, and persisted
// profiles live in the connection component; root dispatches its messages
// and performs the database flows.
type connectionState struct {
	component connection.Model
	picker    list.Model
	pickerDir string
}

// schemaState owns the schema sidebar and the structure/index/foreign-key
// tabs: the tree list and filter, the loaded schema objects, database/schema
// expansion, the accordion animation, the structure tables and forms, and
// the relationship diagram all live in the schema component; root keeps the
// query lifecycle, the confirmations, and the dispatch.
type schemaState struct {
	component schema.Model
	// foreignKeysAll and indexesAll cache the whole-schema foreign-key and
	// index listings for the current connection. The relationship and index
	// diagrams read them through the schema snapshot for focus rings beyond
	// the selected table. Loaded on connect, refreshed whenever DDL mutates
	// the schema.
	foreignKeysAll map[string][]sharedsql.ForeignKeyInfo
	indexesAll     map[string][]sharedsql.IndexInfo
	// foreignKeysRev and indexesRev order same-connection refreshes: each
	// load stamps its revision and a stale result (an older snapshot whose
	// message arrives late) is dropped.
	foreignKeysRev  uint64
	indexesRev      uint64
	scopeDiagramRev uint64
}

// queryState owns the query workspace: the editor, result table and raw
// result, completion, validation, editor history, and the query-log
// component (pane, paging, detail).
type queryState struct {
	component             querylog.Model
	path                  string
	history               []string
	historyIndex          int
	editor                *editor
	editorValidity        sqlValidity
	editorEditTag         uint64
	validationTag         uint64
	completionRequestTag  uint64
	completionColumns     map[string][]string
	completionTable       string
	results               table.Model
	resultsRaw            [][]*string
	resultsNulls          [][]bool
	resultsStatus         string
	resultsColumnCount    int
	resultsNumericColumns []bool
	// explain is the active visual query plan shown in place of the result
	// table; nil shows the ordinary result table, and a normal query
	// completion clears it.
	explain *explainState
	// transientStatements holds the verbatim statements of in-session
	// sensitive entries, index-aligned with the component's entry list
	// (an empty slot for every other entry). The original never appears
	// in the component, the store, or loaded entries; explicit copy
	// resolves it here, and the cache lives and dies with the scope.
	transientStatements []string
}

// browseState owns the browse tab's root half: the browse component
// (result table, editors, settings, rendering) and the cached database
// adapter. Root keeps the query lifecycle and the overlays; the component
// owns the browse state and interactions.
type browseState struct {
	component browse.Model
	backend   browse.Backend
}

// workspaceViewState owns the driver-advertised workspace tab state for
// the active connection: the advertisement, the active custom view, and
// the loaded plain-data result. The workbench owns lifecycle, rendering,
// input, and cancellation; drivers only answer bounded table data.
type workspaceViewState struct {
	// advertised is the active connection's workspace capability; nil
	// keeps the legacy per-product tab policy exactly.
	advertised *sharedsql.WorkspaceCapability
	// active is the id of the currently selected custom view; "" means
	// a standard tab is selected (m.Tab holds it).
	active string
	// loading is true while a view request is in flight.
	loading bool
	// err is the last failed load's error; nil after a success or
	// before the first load. The prior result stays visible until a
	// newer success replaces it, mirroring failed query retention.
	err error
	// result is the last successful load's table data.
	result sharedsql.Result
	// status is the rendered status line of the loaded result.
	status string
	// table renders the loaded result with the shared results styles.
	table table.Model
	// numericColumns mirrors result.ColumnTypes for alignment.
	numericColumns []bool
	// selectedColumn is the cursor's column; offset pans the viewport.
	selectedColumn int
	offset         int
	// tag stamps every load; a reply carrying a stale tag (superseded
	// by a newer load, selection, target change, or connection change)
	// is dropped.
	tag uint64
	// cancel cancels the in-flight view request, if any.
	cancel context.CancelFunc
}

// notificationState owns the notification pipeline's root half: the resolved
// data path and status-popup suppression flags. The popup/detail/history state,
// queue, and rendering live in the notification component; root routes messages
// and applies its events.
type notificationState struct {
	component               notification.Model
	path                    string
	skipStatusPopup         bool
	skipNotificationPersist bool
	statusRevision          uint64
}

// overlayState owns transient root overlays: palette, pickers, menus,
// confirmations, quit/delete dialogs, and the shared form-mode
// controller.
type overlayState struct {
	commandPalette          *commandPalette
	dataTransfer            *dataTransferForm
	sqlFile                 *sqlFilePicker
	schemaDiff              *schemaDiffForm
	themePicker             *themePicker
	appearancePicker        *appearancePicker
	tableTargetPicker       *tableTargetPicker
	pluginManager           *pluginManager
	quitDialog              *confirmationDialog
	queryConfirmation       *queryConfirmation
	explainPicker           *explainPicker
	aiWizard                *aiWizard
	contextMenu             *contextMenuModel
	deleteConfirm           *confirmationDialog
	deletePending           string
	deletePendingName       string
	deletePendingDatabase   string
	deletePendingConnection *profile.Profile
	formMode                *formModeController
}

// layoutState owns terminal geometry and pointer tracking: window and
// pane dimensions, table offsets/columns, and click debounce state.
type layoutState struct {
	width, height, schemaWidth, editorWidth, chatWidth int
	workspaceHeight, queryLogHeight                    int
	editorHeight, resultsHeight, tableViewportWidth    int
	structureOffset, browseOffset, resultsOffset       int
	indexesOffset, foreignKeysOffset                   int
	structureColumn, browseColumn, resultsColumn       int
	indexesColumn, foreignKeysColumn                   int
	compact, fullscreen                                bool
	lastClickTime                                      time.Time
	lastClickX, lastClickY                             int
	lastClickTab                                       workspaceTab
	lastClickRow                                       int
	lastFormClickTime                                  time.Time
	lastFormClickX, lastFormClickY                     int
	formButtonHit                                      bool
	// sidebarPressPending records that the last press landed on the schema
	// sidebar: the trailing release must neither re-activate the item nor
	// re-apply the sidebar focus transition (the press's table selection
	// already moved focus to the workspace).
	sidebarPressPending bool
}

type pickerItem struct{ raw, title, description string }

func (i pickerItem) FilterValue() string { return i.title }
func (i pickerItem) Title() string       { return i.title }
func (i pickerItem) Description() string { return i.description }

type menuOption struct {
	label  string
	action string
	keys   string
}

type contextMenuModel struct {
	options  []menuOption
	selected int
	x, y     int // screen position (top-left of border)
	database string
	schema   string
	table    string
	title    string // menu title; empty renders the default "Row actions"
	visible  bool
}

type databaseOpenedMsg struct {
	pluginID      string
	requested     string
	target        string
	service       sharedsql.Service
	info          sharedsql.DatabaseInfo
	objects       []sharedsql.SchemaObject
	queryLanguage sharedsql.QueryLanguage
	workspace     *sharedsql.WorkspaceCapability
	reconnect     bool
	openTag       uint64
	err           error
	nativeOpen    *ternPendingOpen
	tunnel        *sshTunnelHandle
}

type directoryReadMsg struct {
	dir   string
	items []pickerItem
	err   error
}

type pickerSelectionMsg struct {
	pluginID string
	target   string
	dir      bool
	err      error
}

type OpenDatabase func(context.Context, string, string) (sharedsql.Opened, error)

func New(target string, ctx context.Context, openDatabase OpenDatabase, readOnly bool) Model {
	model := Model{
		Workflow:     core.New(target),
		appContext:   ctx,
		openDatabase: openDatabase,
		connection: connectionState{
			component: connection.New(),
			picker:    newList("Choose database", true),
		},
		schema: schemaState{
			component: schema.New(),
		},
		queryLog: queryState{
			component:         querylog.New(queryLogPageSize()),
			results:           newResultsTable(),
			editor:            newEditor(),
			completionColumns: map[string][]string{},
			historyIndex:      -1,
		},
		browse: browseState{
			component: browse.New(),
		},
		workspace: workspaceViewState{
			table: newResultsTable(),
		},
		overlay: overlayState{
			formMode: &formModeController{},
		},
		chat: chatState{
			component: chat.New(),
		},
		keybindings: DefaultKeybindings(),
		vimMode:     vimModeEnabled(),
	}
	model.ReadOnly = readOnly || appConfig.ReadOnly
	model.readOnlyForced = readOnly
	model.browse.component.PageSize = browsePageSizeDefault()
	if appConfig.ReadOnly {
		// Pre-check the per-connection toggle so fresh forms keep the
		// configured default; the user can still opt a connection back.
		model.connection.component.Form.Values.ReadOnly = true
	}
	model.overlay.commandPalette = newCommandPalette(model)
	model.chat.component.SetContext(ctx)
	model.focusActiveTable()
	model.queryLog.path, _ = queryLogPath()
	model.notifications.path, _ = notificationPath()
	model.connection.component.Path, _ = profile.Path()
	model.configPath = ConfigPath()
	model.connectionPlugin = model.connection.component.Form.Values.Plugin
	if target != "" {
		if pluginID, err := database.ResolvePlugin(target); err == nil {
			model.connectionPlugin = pluginID
			model.connection.component.Form.SelectPlugin(pluginID)
		}
	}
	profiles, migrated, secretFail := profile.Load(model.connection.component.Path)
	for index := range profiles {
		if profiles[index].Plugin != "" {
			continue
		}
		candidates := database.PluginsByDriver(string(profiles[index].Driver))
		if len(candidates) == 1 {
			profiles[index].Plugin = candidates[0].PluginID
			migrated = true
		}
	}
	model.connection.component.SetProfiles(profiles)
	if migrated && !secretFail {
		model.connection.component.Save()
	}
	if secretFail {
		model.setStatus("a saved profile's password could not be decrypted; re-enter it to save")
	}
	// Route every logged event into the notification popup pipeline.
	log.SetNotifier(notification.EnqueueLogEntry)
	notification.SetNerdFont(appConfig.NerdFont == nil || *appConfig.NerdFont)
	schema.SetNerdFont(appConfig.NerdFont == nil || *appConfig.NerdFont)
	return model
}
func (m Model) openTarget(target string) tea.Cmd { return m.openTargetWith(target, false) }

// reopenTarget mirrors openTarget for sidebar database switching: the open
// completes without recording a new connection profile.
func (m Model) reopenTarget(target string) tea.Cmd { return m.openTargetWith(target, true) }

func (m Model) openTargetWith(target string, reconnect bool) tea.Cmd {
	return m.openTargetWithTunnel(target, reconnect, nil)
}

// openTargetWithTunnel mirrors openTargetWith, optionally opening through
// the SSH tunnel described by plan. The plan's target builder points the
// driver at the tunnel's loopback listener.
func (m Model) openTargetWithTunnel(target string, reconnect bool, plan *tunnelPlan) tea.Cmd {
	tag := m.openTag
	pluginID := m.connectionPlugin
	return func() tea.Msg {
		opened, tunnel, err := openWithTunnelPlan(m.appContext, m.openDatabase, pluginID, target, plan)
		if err != nil {
			return databaseOpenedMsg{pluginID: pluginID, requested: target, err: err, reconnect: reconnect, openTag: tag}
		}
		return databaseOpenedMsg{
			pluginID:      pluginID,
			requested:     target,
			target:        opened.Target,
			service:       opened.Service,
			info:          opened.Info,
			objects:       opened.Objects,
			queryLanguage: opened.QueryLanguage,
			workspace:     opened.Workspace,
			reconnect:     reconnect,
			openTag:       tag,
			tunnel:        tunnel,
		}
	}
}

// SetPluginID selects the plugin used by the initial direct-target open.
func (m *Model) SetPluginID(pluginID string) {
	if pluginID == "" {
		return
	}
	m.connectionPlugin = pluginID
	_ = m.connection.component.Form.SelectPlugin(pluginID)
}

// reconnectDatabase switches a PostgreSQL session to another database on
// the same server: the sidebar's non-connected roots become the connected
// database. PostgreSQL cannot address objects outside the connected
// database, so opening the root is the only way to reach it.
func (m Model) reconnectDatabase(database string) (tea.Model, tea.Cmd) {
	if m.reconnectPending {
		return m, nil // a switch is already in flight
	}
	target := m.postgresTargetFor(database)
	if target == "" {
		m.setStatus(safeText("cannot reconnect to " + database))
		return m, nil
	}
	// Stay in stateReady so the current view keeps rendering while the
	// switch loads; the previous database stays usable until the swap.
	m.reconnectPending = true
	m.openTag++
	m.schema.scopeDiagramRev++
	m.schema.component.Anim = nil
	m.setStatus(safeText("switching to " + database))
	return m, m.reopenTarget(target)
}

// postgresTargetFor rewrites the current PostgreSQL target to connect to
// database on the same host, preserving user, port, and TLS settings.
func (m Model) postgresTargetFor(database string) string {
	u, err := url.Parse(m.Target)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || database == "" {
		return ""
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	// pgx gives both query aliases precedence over the path and strips
	// leading slashes from path names. Keep an exact identifier in either case.
	params.Del("database")
	params.Del("dbname")
	u.Path, u.RawPath = "/"+database, ""
	if strings.HasPrefix(database, "/") {
		u.Path = ""
		params.Set("dbname", database)
	}
	u.RawQuery = params.Encode()
	return u.String()
}

// connectedDatabase resolves the actual PostgreSQL database from the
// server catalog first, then the target URL. A blank target still has a
// concrete database; environment defaults are covered by the catalog.
func (m Model) connectedDatabase() string {
	product := m.databaseInfo.Product
	if product == "" {
		product = "PostgreSQL"
	}
	return postgresDatabaseForOpen(product, m.schema.component.Objects, m.Target)
}

func (m Model) databaseRootConnected(database string) bool {
	return m.connectedDatabase() == database
}

func (m *Model) Service() sharedsql.Service { return m.Database }

func (m *Model) SetKeybindings(b Keybindings) {
	m.keybindings = b
	m.overlay.commandPalette = newCommandPalette(*m)
}

// SetAutoTernViewer enables a one-time TSP probe after the first connection.
func (m *Model) SetAutoTernViewer(enabled bool) {
	m.autoTernViewer = enabled
}

// SetNoQuit locks the session: every in-app quit affordance (Ctrl+C,
// Ctrl+Q, the header quit button, the command-palette quit entry, and
// the footer hints) is removed. The program still exits when its context
// is cancelled, so the embedding host owns the session lifecycle.
func (m *Model) SetNoQuit(noQuit bool) {
	m.noQuit = noQuit
	// Rebuild the palette so a locked session never lists the quit entry.
	m.overlay.commandPalette = newCommandPalette(*m)
}

// SetPluginControl injects the live plugin lifecycle controller (the
// real plugin.Loader from cmd main, or a fake in tests). Without it the
// plugin manager shows add/remove only: no live status or restart.
func (m *Model) SetPluginControl(control PluginControl) {
	m.pluginControl = control
}

// browsePageSizeDefault returns the configured default browse page size,
// falling back to the built-in value when unset.
func browsePageSizeDefault() int {
	if appConfig.BrowsePageSize > 0 {
		return appConfig.BrowsePageSize
	}
	return core.BrowsePageSize
}

func (m *Model) disconnect() {
	m.chat.component.Reset()
	if m.chat.workers != nil {
		m.chat.workers.stop()
		m.chat.workers = nil
	}
	if m.Database != nil {
		_ = m.Database.Close()
	}
	m.closeTunnel()
	m.notifications.reset()
	m.State = stateConnection
	m.reconnectPending = false
	// The accordion animation is dropped before relayout, matching the
	// original transition order; the component reset below re-clears it.
	m.schema.component.Anim = nil
	m.openTag++ // supersede any open still in flight
	m.schema.scopeDiagramRev++
	m.applyLayout(m.layout.width, m.layout.height)
	m.Database = nil
	m.SelectedTable = ""
	m.WorkspaceTarget = core.WorkspaceTarget{}
	m.BrowsePage = 0
	m.setStatus("")
	m.refreshBrowseBackend()
	m.queryLog.reset()
	m.schema.component.Reset()
	m.schema.foreignKeysAll = nil
	m.schema.indexesAll = nil
	m.schema.foreignKeysRev = 0
	m.schema.indexesRev = 0
	m.databaseInfo = sharedsql.DatabaseInfo{}
	m.connectionID = ""
	m.profileID = ""
	m.browse.reset()
	m.connection.reset()
	m.overlay.reset()
	m.chat.nativeDrafts = nil
	m.chat.writeConfirmation = nil
	m.chat.writePending = nil
	m.chat.writeQueue = nil
}

// reset clears query workspace state: the editor, result table, raw
// result, completion data, validation tag, editor history, and the
// query-log component. The component is cleared in place so its sized
// table survives the disconnect layout pass. Transient sensitive originals
// die with the scope: they never survive a connection or profile reset.
func (s *queryState) reset() {
	s.component.Reset()
	s.transientStatements = nil
	s.history = nil
	s.historyIndex = -1
	s.editor.setValue("")
	s.editorValidity = sqlValidityPending
	s.validationTag++
	s.completionColumns = map[string][]string{}
	s.completionTable = ""
	s.resultsRaw = nil
	s.resultsNulls = nil
	s.resultsColumnCount = 0
	s.explain = nil
	s.results.SetRows(nil)
}

// reset clears the browse result table and result data.
func (s *browseState) reset() {
	s.component.Reset()
}

// reset reloads the persisted profile list and clears the profile list
// and filter inputs.
func (s *connectionState) reset() {
	s.component.Path, _ = profile.Path()
	profiles, _, _ := profile.Load(s.component.Path)
	s.component.SetProfiles(profiles)
	s.component.Recent.ResetFilter()
	s.component.RecentFilter.SetValue("")
	s.component.RecentFilter.Blur()
}

// reset clears the notification component's captured entries, popup, detail,
// and history state.
func (s *notificationState) reset() {
	s.component.Reset()
}

// reset clears connection-scoped overlays. The current disconnect
// transition leaves transient overlays (palette, menus, dialogs) alone;
// this is the hook that owns them when a later step needs to.
func (s *overlayState) reset() {
}
func (m Model) Init() tea.Cmd {
	if m.State == core.StateOpening {
		return m.openTarget(m.Target)
	}
	if m.State == core.StateConnection {
		if m.autoTernViewer && m.ternRuntime != nil {
			return func() tea.Msg { return ternStartConnectionMsg{} }
		}
		return m.connection.component.Form.Huh.Init()
	}
	return nil
}

func (m *Model) setSchemaObjects(objects []sharedsql.SchemaObject) tea.Cmd {
	m.schema.scopeDiagramRev++
	return m.schema.component.SetObjects(objects, m.schemaSnapshot())
}

// rebuildSchemaTree rebuilds the schema sidebar from the loaded objects.
func (m *Model) rebuildSchemaTree() tea.Cmd {
	return m.schema.component.RebuildTree(m.schemaSnapshot())
}

// schemaExpansionKey identifies a schema under a database root; the
// separator cannot appear in either name.
func (m Model) schemaExpansionKey(database, schema string) string {
	return database + "\x00" + schema
}

// schemaTable returns the qualified name of a schema item for the active
// product (MySQL qualifies with the database).
func (m Model) schemaTable(item schema.Item) string {
	return m.schema.component.TableName(item, m.schemaSnapshot())
}

// schemaSnapshot builds the session snapshot root hands to the schema
// component for one update or render. DatabaseScopeCapable mirrors the
// active driver's explicit workspace advertisement: only then may an
// unknown/non-built-in product serve a generic database scope.
func (m Model) schemaSnapshot() schema.Snapshot {
	return schema.Snapshot{
		SelectedTable:        m.SelectedTable,
		Database:             m.databaseInfo,
		Target:               m.Target,
		ReadOnly:             m.ReadOnly,
		WorkspaceTarget:      m.WorkspaceTarget,
		DatabaseScopeCapable: m.workspace.advertised != nil,
		ForeignKeysAll:       m.schema.foreignKeysAll,
		IndexesAll:           m.schema.indexesAll,
	}
}

// schemaLayout builds the layout snapshot root hands to the schema
// component for the sidebar: the pane's own width and the shared form
// viewport height.
func (m Model) schemaLayout() uikit.Layout {
	return uikit.Layout{
		Width:         m.layout.width,
		Height:        m.layout.height,
		ViewportWidth: m.layout.schemaWidth,
		PaneHeight:    m.formViewportHeight(),
	}
}

// workspaceLayout builds the layout snapshot root hands to the schema
// component for the workspace tabs: the table viewport width and the
// workspace body height.
func (m Model) workspaceLayout() uikit.Layout {
	return uikit.Layout{
		Width:         m.layout.width,
		Height:        m.layout.workspaceHeight,
		ViewportWidth: m.layout.tableViewportWidth,
		PaneHeight:    m.formViewportHeight(),
	}
}

// applySchemaEvent applies one schema component event: status transitions,
// clipboard copies, table selection, DDL execution, schema reloads,
// reconnects, delete confirmations, and context menus all stay root-owned.
func (m Model) applySchemaEvent(event schema.Event, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	switch e := event.(type) {
	case nil:
		return m, cmd
	case uikit.StatusChanged:
		m.setStatus(uikit.SafeText(e.Text))
		return m, cmd
	case uikit.ClipboardRequested:
		m.setStatus("copied to clipboard")
		if cmd == nil {
			return m, copyQueryLogStatement(e.Text)
		}
		return m, tea.Batch(cmd, copyQueryLogStatement(e.Text))
	case schema.TableSelected:
		cmd := m.selectSchemaTableBy(e.Table, e.Database, e.Schema)
		return m, cmd
	case schema.DatabaseSelected:
		return m, tea.Batch(cmd, m.selectDatabaseTarget(e.Database))
	case schema.SchemaSelected:
		return m, tea.Batch(cmd, m.selectSchemaTarget(e.Database, e.Schema))
	case schema.QueryRequested:
		return m.startQueryStatement(e.Statement, e.ReadOnly)
	case schema.SchemaRequested:
		return m, tea.Batch(cmd, m.loadSchema())
	case schema.ReconnectRequested:
		return m.reconnectDatabase(e.Database)
	case schema.DeleteTableRequested:
		m.confirmTableDelete(e.Database, e.Table)
		return m, cmd
	case schema.ColumnDeleteRequested:
		m.overlay.deletePending = "column"
		m.overlay.deletePendingName = e.Name
		m.overlay.deleteConfirm = newConfirmationDialog("Delete column?", "", []confirmationOption{
			{Label: "Yes, delete", Action: "delete"},
			{Label: "Cancel", Action: "cancel"},
		})
		return m, cmd
	case schema.IndexDeleteRequested:
		m.overlay.deletePending = "index"
		m.overlay.deletePendingName = e.Name
		m.overlay.deleteConfirm = newConfirmationDialog("Delete index?", "", []confirmationOption{
			{Label: "Yes, delete", Action: "delete"},
			{Label: "Cancel", Action: "cancel"},
		})
		return m, cmd
	case schema.ForeignKeyDeleteRequested:
		m.overlay.deletePending = "foreign_key"
		m.overlay.deletePendingName = e.ID
		m.overlay.deleteConfirm = newConfirmationDialog("Delete foreign key?", "", []confirmationOption{
			{Label: "Yes, delete", Action: "delete"},
			{Label: "Cancel", Action: "cancel"},
		})
		return m, cmd
	case schema.ColumnFormRequested:
		cmd := m.openColumnForm()
		return m, cmd
	case schema.NewColumnFormRequested:
		cmd := m.openNewColumnForm()
		return m, cmd
	case schema.IndexFormRequested:
		if e.Selected {
			if index := m.schema.component.SelectedIndex(); index != nil {
				cmd := m.openIndexForm(index)
				return m, cmd
			}
			return m, nil
		}
		cmd := m.openIndexForm(nil)
		return m, cmd
	case schema.ForeignKeyFormRequested:
		if e.Selected {
			if foreignKey := m.schema.component.SelectedForeignKey(); foreignKey != nil {
				cmd := m.openForeignKeyForm(foreignKey)
				return m, cmd
			}
			return m, nil
		}
		cmd := m.openForeignKeyForm(nil)
		return m, cmd
	case schema.TableFormRequested:
		switch e.Kind {
		case schema.TableFormDatabase:
			cmd := m.openDatabaseForm(e.OriginalName)
			return m, cmd
		case schema.TableFormSchema:
			cmd := m.openSchemaForm(e.OriginalName)
			return m, cmd
		default:
			cmd := m.openTableForm(e.Database, e.Table)
			return m, cmd
		}
	case schema.ContextMenuRequested:
		m.openSchemaComponentMenu(e.Menu)
		return m, cmd
	case schema.ObjectDefinitionRequested:
		cmd := m.openDefinitionViewer(e.Object)
		return m, cmd
	}
	return m, cmd
}

// openSchemaComponentMenu maps a component-built schema menu onto the root's
// context-menu overlay.
func (m *Model) openSchemaComponentMenu(menu schema.Menu) {
	options := make([]menuOption, 0, len(menu.Options))
	for _, option := range menu.Options {
		options = append(options, menuOption{label: option.Label, action: option.Action, keys: option.Keys})
	}
	m.overlay.contextMenu = &contextMenuModel{
		options:  options,
		selected: 0,
		visible:  true,
		x:        menu.X,
		y:        menu.Y,
		database: menu.Database,
		schema:   menu.Schema,
		table:    menu.Table,
	}
}

// selectSchemaTableBy opens the given qualified table in the workflow and
// loads its structure, index, and foreign-key data. database and schema
// are the table's structured identifiers (the sidebar item's, or the
// scope object's derived ones); they are preserved on the workspace
// target so table-scoped custom workspace views receive the full
// structured target.
func (m *Model) selectSchemaTableBy(table, database, schema string) tea.Cmd {
	m.SelectTable(table)
	// SelectTable replaces the workspace target; restore the table's
	// structured scope identifiers on top of the table kind.
	m.WorkspaceTarget.Database, m.WorkspaceTarget.Schema = database, schema
	m.resetWorkspaceView()
	// The landing tab is configurable; SelectTable defaults to the
	// Structure (columns) tab.
	m.Tab = tableOpenTargetTab()
	m.browse.component.SetObjects(nil)
	m.browse.component.Settings = browse.Settings{}
	m.schema.component.Structure.Columns = nil
	m.browse.component.Structure = nil
	m.browse.component.Page = 0
	m.schema.component.Structure.ForeignKeyInfo = nil
	m.schema.component.Structure.ReferencingForeignKeyInfo = nil
	m.schema.component.Structure.RelationshipDiagram = false
	m.browse.component.Pending = true
	m.focusActiveTable()
	return tea.Batch(m.rebuildSchemaTree(), m.loadTableInfo(), m.loadIndexes(), m.loadForeignKeys(), m.loadReferencingForeignKeys(), m.loadPendingBrowse())
}

// selectSchemaTable opens the table of the given sidebar item.
func (m *Model) selectSchemaTable(item schema.Item) tea.Cmd {
	return m.selectSchemaTableBy(m.schemaTable(item), item.Database, item.Schema)
}

// selectDatabaseTarget opens a database scope in the workflow: table-owned
// browse/structure state is cleared, the object list filters to the
// scope, the tree rebuilds without the old open-table path, and the
// workspace lands on the Browse tab. Loading is deferred until the
// active tab needs it.
func (m *Model) selectDatabaseTarget(database string) tea.Cmd {
	m.SelectDatabase(database)
	m.clearTableWorkspace()
	m.browse.component.SetObjects(m.scopeObjects(m.schema.component.Objects))
	m.resizeScopeObjectsTable()
	m.focusActiveTable()
	return m.rebuildSchemaTree()
}

// selectSchemaTarget opens a PostgreSQL schema scope, mirroring
// selectDatabaseTarget for schema targets.
func (m *Model) selectSchemaTarget(database, schema string) tea.Cmd {
	m.SelectSchema(database, schema)
	m.clearTableWorkspace()
	m.browse.component.SetObjects(m.scopeObjects(m.schema.component.Objects))
	m.resizeScopeObjectsTable()
	m.focusActiveTable()
	return m.rebuildSchemaTree()
}

// selectScopeObject opens a scope-listed table/view through the existing
// table-selection path, loading its structure, index, and foreign-key
// data like any other table open. The object's structured identifiers —
// its database, and the schema prefix of a PostgreSQL qualified name —
// are preserved so table-scoped custom workspace views receive the full
// structured target.
func (m *Model) selectScopeObject(object sharedsql.SchemaObject) tea.Cmd {
	if object.Type != "table" && object.Type != "view" && object.Type != "collection" {
		return m.openDefinitionViewer(object)
	}
	database, schema := object.Database, ""
	if database == "" {
		database = m.WorkspaceTarget.Database
	}
	if m.databaseInfo.Product == "PostgreSQL" {
		if before, _, ok := strings.Cut(m.scopeObjectTable(object), "."); ok {
			schema = before
		}
	}
	return m.selectSchemaTableBy(m.scopeObjectTable(object), database, schema)
}

// scopeObjectTable returns the qualified table name of a scope object:
// MySQL qualifies with the database (the sidebar tables are bare names
// under database roots), every other product's objects already carry
// their qualifier (PostgreSQL schema.table, MongoDB collection names).
func (m Model) scopeObjectTable(object sharedsql.SchemaObject) string {
	if m.databaseInfo.Product == "MySQL" {
		return object.Database + "." + object.Name
	}
	return object.Name
}

// scopeObjects returns the schema objects visible in the active
// database/schema target, in sidebar order; nil keeps the table-row
// browse (table targets and SQLite have no scope). MySQL scopes take
// the database's own objects, MongoDB the sole root's collections,
// PostgreSQL database scopes every loaded table/view (all belong to the
// connected database), and PostgreSQL schema scopes the
// schema-prefixed names. Unknown/non-built-in products scope to the
// selected database's non-root objects only when their driver advertises
// explicit workspace metadata.
func (m Model) scopeObjects(objects []sharedsql.SchemaObject) []sharedsql.SchemaObject {
	switch m.WorkspaceTarget.Kind {
	case core.WorkspaceDatabase:
		switch m.databaseInfo.Product {
		case "MySQL":
			return filterSchemaObjects(objects, func(object sharedsql.SchemaObject) bool {
				return object.Database == m.WorkspaceTarget.Database && object.Type != "database"
			})
		case "MongoDB":
			return filterSchemaObjects(objects, func(object sharedsql.SchemaObject) bool {
				return object.Database == m.WorkspaceTarget.Database && object.Type == "collection"
			})
		case "PostgreSQL":
			return filterSchemaObjects(objects, func(object sharedsql.SchemaObject) bool {
				return object.Type != "database" && object.Type != "schema"
			})
		default:
			// Non-legacy products (SQLite excluded) scope only when the
			// driver explicitly advertises workspace metadata; without
			// it an unknown product keeps the SQL-only root behavior.
			if m.databaseInfo.Product != "SQLite" && m.workspace.advertised != nil {
				return filterSchemaObjects(objects, func(object sharedsql.SchemaObject) bool {
					return object.Database == m.WorkspaceTarget.Database && object.Type != "database"
				})
			}
		}
	case core.WorkspaceSchema:
		if m.databaseInfo.Product == "PostgreSQL" {
			prefix := m.WorkspaceTarget.Schema + "."
			return filterSchemaObjects(objects, func(object sharedsql.SchemaObject) bool {
				return object.Type != "database" && object.Type != "schema" && strings.HasPrefix(object.Name, prefix)
			})
		}
	}
	return nil
}

// filterSchemaObjects returns the loaded schema objects that keep
// accepts, preserving their order.
func filterSchemaObjects(objects []sharedsql.SchemaObject, keep func(sharedsql.SchemaObject) bool) []sharedsql.SchemaObject {
	filtered := make([]sharedsql.SchemaObject, 0, len(objects))
	for _, object := range objects {
		if keep(object) {
			filtered = append(filtered, object)
		}
	}
	return filtered
}

// clearTableWorkspace drops table-owned browse/structure/form state so a
// database/schema scope starts from an empty object view: no row fetch is
// pending, the table tabs hold no stale structure data, an open table
// form (sidebar selection can arrive mid-edit) closes with its input
// mode, and any custom workspace view selection resets to the standard
// tab row.
func (m *Model) clearTableWorkspace() {
	m.resetWorkspaceView()
	m.browse.component.Reset()
	m.browse.component.Settings = browse.Settings{}
	m.browse.component.Structure = nil
	m.browse.component.Pending = false
	m.browse.component.Form = browse.Form{}
	m.browse.component.FilterForm = nil
	m.browse.component.CellEditor = nil
	m.browse.component.DocumentEditor = nil
	m.browse.component.CellViewer = nil
	m.schema.component.Structure.Columns = nil
	m.schema.component.Structure.ForeignKeyInfo = nil
	m.schema.component.Structure.ReferencingForeignKeyInfo = nil
	m.schema.component.Structure.RelationshipDiagram = false
	m.schema.component.Structure.IndexDiagram = false
	m.schema.component.Structure.ColumnForm = schema.ColumnForm{}
	m.schema.component.Structure.IndexForm = schema.IndexForm{}
	m.schema.component.Structure.ForeignKeyForm = schema.ForeignKeyForm{}
	m.schema.component.Structure.TableForm = schema.TableForm{}
	m.schema.component.Structure.TableFormRunning = false
	m.overlay.formMode.Mode = formModeNormal
	m.overlay.formMode.ButtonsFocused = false
	m.overlay.formMode.ButtonChoice = 0
}
