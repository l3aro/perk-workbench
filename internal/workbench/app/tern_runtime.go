package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/l3aro/perk-workbench/internal/ai"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/chat"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

// NativeSession is a connected Tern host that presents the native view as the
// whole app; *ternview.Session implements it.
type NativeSession interface {
	Run(context.Context, ternview.Snapshot, func(context.Context, string, bool) (ternview.Snapshot, error), ternview.SchemaInspectFunc, <-chan ternview.Snapshot) (draft string, err error)
}

// TernRuntime connects the terminal supervisor to the model's event loop.
// Attach must be called before the program starts.
type TernRuntime struct {
	program     *tea.Program
	native      NativeSession
	queries     sync.WaitGroup
	nativeViews sync.WaitGroup
	chatWorkers *chatDBWorkers
	active      *ternSessionState
	openMu      sync.Mutex
	openWorkers sync.WaitGroup
	openClosing bool
	openPending map[*ternPendingOpen]struct{}
}

type ternPendingOpen struct{ service sharedsql.Service }

func (r *TernRuntime) beginConnectionOpen() bool {
	r.openMu.Lock()
	defer r.openMu.Unlock()
	if r.openClosing {
		return false
	}
	r.openWorkers.Add(1)
	return true
}

func (r *TernRuntime) retainConnectionOpen(service sharedsql.Service) *ternPendingOpen {
	r.openMu.Lock()
	defer r.openMu.Unlock()
	if r.openClosing {
		return nil
	}
	if r.openPending == nil {
		r.openPending = make(map[*ternPendingOpen]struct{})
	}
	pending := &ternPendingOpen{service: service}
	r.openPending[pending] = struct{}{}
	return pending
}

func (r *TernRuntime) claimConnectionOpen(pending *ternPendingOpen) {
	if pending == nil {
		return
	}
	r.openMu.Lock()
	delete(r.openPending, pending)
	r.openMu.Unlock()
}

func NewTernRuntime() *TernRuntime                 { return &TernRuntime{} }
func (r *TernRuntime) Attach(program *tea.Program) { r.program = program }

// AttachNative attaches the program and the connected Tern session. Every
// native surface then runs on that session without taking over the program's
// terminal, which the session already owns; the program stays headless.
func (r *TernRuntime) AttachNative(program *tea.Program, session NativeSession) {
	r.program = program
	r.native = session
}

// Native reports whether the native view is the whole app rather than a
// temporary handoff from the terminal UI.
func (r *TernRuntime) Native() bool { return r != nil && r.native != nil }

// deliver posts one message to the program's event loop when the runtime
// is attached; a detached runtime (tests, failed startup) drops it.
func (r *TernRuntime) deliver(message tea.Msg) {
	if r == nil || r.program == nil {
		return
	}
	r.program.Send(message)
}

// ActiveService retains the session's service if a Bubble Tea panic prevents
// Program.Run from returning its final model.
func (r *TernRuntime) ActiveService() sharedsql.Service {
	if r.active == nil {
		return nil
	}
	return r.active.service
}

// Wait waits for canceled database queries whose drivers have not returned yet.
func (r *TernRuntime) Wait() {
	r.openMu.Lock()
	r.openClosing = true
	r.openMu.Unlock()
	if r.active != nil && r.active.connectionCancel != nil {
		r.active.connectionCancel()
	}
	r.openWorkers.Wait()
	r.openMu.Lock()
	for pending := range r.openPending {
		_ = pending.service.Close()
		delete(r.openPending, pending)
	}
	r.openMu.Unlock()
	r.nativeViews.Wait()
	if r.chatWorkers != nil {
		r.chatWorkers.stop()
	}
	r.queries.Wait()
	if r.active != nil {
		for _, message := range r.active.deferred {
			if opened, ok := message.(databaseOpenedMsg); ok && opened.err == nil && opened.service != nil {
				_ = opened.service.Close()
			}
		}
		r.active = nil
	}
}
func (m *Model) SetTernRuntime(runtime *TernRuntime) { m.ternRuntime = runtime }

type ternSessionState struct {
	id                         uint64
	openTag                    uint64
	connectionID               string
	cancel                     context.CancelFunc
	ctx                        context.Context
	updates                    chan ternview.Snapshot
	browse                     ternview.BrowseFunc
	service                    sharedsql.Service
	revision                   uint64
	pending                    *ternQueryRequestMsg
	pendingExplain             *ternExplainRequestMsg
	deferred                   []tea.Msg
	chatError                  string
	chatRuns                   map[int64]bool
	conversations              []ai.Conversation
	historySeq                 uint64
	chatRequests               chan ternChatDispatch
	sendRequestID              uint64
	sendAccepted               bool
	sendError                  string
	selecting                  bool
	switchRequestID            uint64
	pendingSwitchID            uint64
	switchError                string
	draftSendID                uint64
	draftFrom                  string
	draftTo                    string
	connectionOpen             bool
	connectionBusy             bool
	connectionAccepted         bool
	connectionMessage          string
	connectionConfirm          string
	connectionConfirmHash      [32]byte
	connectionRequestID        uint64
	connectionCancel           context.CancelFunc
	connectionPreviousReadOnly bool
	connectionNextReadOnly     bool
	connectionPreviousPlugin   string
	databaseSwitchPending      bool
	databaseSwitchSucceeded    bool
	databaseSwitchRequestID    uint64
	databaseSwitchAccepted     bool
	databaseSwitchMessage      string
	databaseSwitchCancel       context.CancelFunc
	plugins                    nativePluginState
}

type ternQueryReply struct {
	snapshot ternview.Snapshot
	err      error
}
type ternQueryRequestMsg struct {
	session   uint64
	ctx       context.Context
	statement string
	confirmed bool
	reply     chan ternQueryReply
}
type ternExplainRequestMsg struct {
	session   uint64
	ctx       context.Context
	statement string
	mode      string
	reply     chan ternQueryReply
}

type ternChatRequestMsg struct {
	session uint64
	ctx     context.Context
	request ternview.ChatRequest
}

// ternBrowseWriteMsg asks the model to execute one confirmed native browse
// write. The viewer blocks on reply; the model runs the write off the update
// goroutine and reports completion through ternBrowseWriteDoneMsg.
type ternBrowseWriteMsg struct {
	session uint64
	ctx     context.Context
	request ternview.BrowseWriteRequest
	reply   chan ternview.BrowseWriteResult
}

type ternBrowseWriteDoneMsg struct {
	session   uint64
	request   ternview.BrowseWriteRequest
	table     string
	statement string
	metadata  *sharedsql.StatementMetadata
	startedAt time.Time
	err       error
}

type ternDocumentWriteReply struct {
	result sharedsql.WriteResult
	err    error
}

// ternDocumentWriteMsg asks the model to execute one confirmed native
// document write. The viewer blocks on reply; the model runs the write off
// the update goroutine and reports completion through ternDocumentWriteDoneMsg.
type ternDocumentWriteMsg struct {
	session uint64
	ctx     context.Context
	request sharedsql.DocumentWriteRequest
	reply   chan ternDocumentWriteReply
}

type ternDocumentWriteDoneMsg struct {
	session   uint64
	request   sharedsql.DocumentWriteRequest
	statement string
	metadata  *sharedsql.StatementMetadata
	startedAt time.Time
	err       error
}

// ternSchemaChangeMsg asks the model to execute one confirmed native schema
// mutation. The viewer blocks on reply; the model runs the DDL off the update
// goroutine and reports completion through ternSchemaChangeDoneMsg.
type ternSchemaChangeMsg struct {
	session uint64
	ctx     context.Context
	request ternview.SchemaChangeRequest
	reply   chan ternview.SchemaChangeResult
}

type ternSchemaChangeDoneMsg struct {
	session   uint64
	request   ternview.SchemaChangeRequest
	target    string
	statement string
	metadata  *sharedsql.StatementMetadata
	startedAt time.Time
	err       error
}

type ternAISettingsSaveMsg struct {
	session  uint64
	settings ternview.AISettings
	reply    chan error
}

type ternChatDispatch struct {
	message ternChatRequestMsg
	barrier chan struct{}
}

type ternChatHistoryMsg struct {
	session       uint64
	seq           uint64
	conversations []ai.Conversation
	err           error
}

type ternChatMessagesMsg struct {
	session uint64
	message chat.MessagesLoadedMsg
}

type ternDisconnectMsg struct{}
type ternStartConnectionMsg struct{}

// ternQuitRequestMsg asks the model to quit on behalf of a native surface.
// The model owns the decision so a locked session can refuse.
type ternQuitRequestMsg struct{ session uint64 }

// ternDisconnectRequestMsg asks the model to disconnect while keeping the
// app running; the session reopens on its connection screen.
type ternDisconnectRequestMsg struct{ session uint64 }

type ternSessionFinishedMsg struct {
	session      uint64
	draft        string
	initialDraft string
	err          error
	automatic    bool
}

func (m *Model) ternPublish() ternview.Snapshot {
	s := m.ternActive
	s.revision++
	snapshot := m.ternViewerSnapshot()
	snapshot.Revision = s.revision
	snapshot.Browse = s.browse
	snapshot.Chat = m.ternChatSnapshot()
	snapshot.Connection = m.ternConnectionSnapshot()
	snapshot.Plugin = m.ternPluginSnapshot()
	runtime := m.ternRuntime
	snapshot.PluginRequest = func(ctx context.Context, request ternview.PluginRequest) {
		go runtimeSendPlugin(runtime, s, ctx, request)
	}
	if runtime != nil {
		snapshot.Native = runtime.Native()
		if program := runtime.program; program != nil {
			snapshot.Quit = func() { program.Send(ternQuitRequestMsg{session: s.id}) }
			snapshot.Disconnect = func() { program.Send(ternDisconnectRequestMsg{session: s.id}) }
			snapshot.DataAction = func(ctx context.Context, request ternview.DataActionRequest) (string, error) {
				reply := make(chan ternDataReply, 1)
				program.Send(ternDataActionMsg{session: s.id, ctx: ctx, request: request, reply: reply})
				select {
				case result := <-reply:
					return result.text, result.err
				case <-ctx.Done():
					return "", ctx.Err()
				case <-s.ctx.Done():
					return "", context.Canceled
				}
			}
		}
	}
	snapshot.ConnectionRequest = func(ctx context.Context, request ternview.ConnectionRequest) {
		go runtimeSendConnection(runtime, s, ctx, request)
	}
	snapshot.Database = m.connectedDatabase()
	if m.ternRuntime != nil && m.ternRuntime.program != nil && m.Database != nil {
		program := m.ternRuntime.program
		snapshot.SchemaChange = func(ctx context.Context, request ternview.SchemaChangeRequest) ternview.SchemaChangeResult {
			reply := make(chan ternview.SchemaChangeResult, 1)
			program.Send(ternSchemaChangeMsg{session: s.id, ctx: ctx, request: request, reply: reply})
			select {
			case result := <-reply:
				return result
			case <-ctx.Done():
				return ternview.SchemaChangeResult{Err: ctx.Err()}
			case <-s.ctx.Done():
				return ternview.SchemaChangeResult{Err: context.Canceled}
			}
		}
	}
	if capabilities := m.writeCapabilities(); capabilities.RowWriter && !m.ReadOnly && m.ternRuntime != nil && m.ternRuntime.program != nil {
		program := m.ternRuntime.program
		snapshot.BrowseWrite = func(ctx context.Context, request ternview.BrowseWriteRequest) ternview.BrowseWriteResult {
			reply := make(chan ternview.BrowseWriteResult, 1)
			program.Send(ternBrowseWriteMsg{session: s.id, ctx: ctx, request: request, reply: reply})
			select {
			case result := <-reply:
				return result
			case <-ctx.Done():
				return ternview.BrowseWriteResult{Err: ctx.Err()}
			case <-s.ctx.Done():
				return ternview.BrowseWriteResult{Err: context.Canceled}
			}
		}
	}
	snapshot.ChatRequest = func(ctx context.Context, request ternview.ChatRequest) {
		select {
		case s.chatRequests <- ternChatDispatch{message: ternChatRequestMsg{session: s.id, ctx: s.ctx, request: request}}:
		case <-ctx.Done():
		case <-s.ctx.Done():
		}
	}
	snapshot.LoadAISettings = func() (*ternview.AISettings, error) {
		path := m.userAIPath()
		if path == "" {
			return nil, errors.New("unable to determine user AI configuration path")
		}
		config, err := ai.LoadFile(path)
		if err != nil {
			return nil, err
		}
		settings := ternAISettingsFromConfig(config)
		return &settings, nil
	}
	if runtime != nil && runtime.program != nil {
		program := runtime.program
		snapshot.SaveAISettings = func(ctx context.Context, settings ternview.AISettings) error {
			reply := make(chan error, 1)
			program.Send(ternAISettingsSaveMsg{session: s.id, settings: settings, reply: reply})
			select {
			case err := <-reply:
				return err
			case <-ctx.Done():
				return ctx.Err()
			case <-s.ctx.Done():
				return context.Canceled
			}
		}
	}
	select {
	case <-s.updates:
	default:
	}
	select {
	case s.updates <- snapshot:
	default:
	}
	return snapshot
}

func (m *Model) startTernSession(automatic bool) tea.Cmd {
	if m.ternRuntime == nil || m.ternRuntime.program == nil || m.ternActive != nil || (m.State != stateReady && m.State != stateConnection) || m.Running() {
		return nil
	}
	m.ternSession++
	ctx, cancel := context.WithCancel(m.appContext)
	s := &ternSessionState{id: m.ternSession, openTag: m.openTag, connectionID: m.connectionID, cancel: cancel, ctx: ctx, updates: make(chan ternview.Snapshot, 1), chatRequests: make(chan ternChatDispatch, 64), browse: ternBrowser(m.Database, m.databaseInfo, m.ReadOnly, m.writeCapabilities()), service: m.Database, connectionOpen: m.Database == nil}
	runtime := m.ternRuntime
	if runtime.program != nil && m.writeCapabilities().Document != nil && !m.ReadOnly {
		program := runtime.program
		baseBrowse := s.browse
		s.browse = func(browseCtx context.Context, item ternview.SchemaItem, options sharedsql.BrowseOptions) (ternview.Snapshot, bool, error) {
			page, more, err := baseBrowse(browseCtx, item, options)
			if err == nil && page.DocumentWrite != nil {
				page.DocumentWrite = func(ctx context.Context, request sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error) {
					reply := make(chan ternDocumentWriteReply, 1)
					program.Send(ternDocumentWriteMsg{session: s.id, ctx: ctx, request: request, reply: reply})
					select {
					case result := <-reply:
						return result.result, result.err
					case <-ctx.Done():
						return sharedsql.WriteResult{}, ctx.Err()
					case <-s.ctx.Done():
						return sharedsql.WriteResult{}, context.Canceled
					}
				}
			}
			return page, more, err
		}
	}
	if s.connectionOpen {
		// The connection screen explains why it opened, such as a target that
		// failed to open, instead of only its neutral hint.
		s.connectionMessage = m.Status
	}
	m.ternActive = s
	m.ternRuntime.active = s
	go func() {
		for {
			select {
			case dispatch := <-s.chatRequests:
				if dispatch.barrier != nil {
					close(dispatch.barrier)
				} else {
					runtime.program.Send(dispatch.message)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	snapshot := m.ternPublish()
	inspect := ternSchemaInspector(m.Database, m.databaseInfo)
	viewer := func() tea.Msg {
		draft := snapshot.Statement
		var err error
		runViewer := func(terminalCtx context.Context, in io.Reader, out io.Writer) error {
			viewerCtx, stop := context.WithCancel(ctx)
			defer stop()
			go func() {
				select {
				case <-terminalCtx.Done():
					stop()
				case <-viewerCtx.Done():
				}
			}()
			query := func(queryCtx context.Context, statement string, confirmed bool) (ternview.Snapshot, error) {
				reply := make(chan ternQueryReply, 1)
				go runtime.program.Send(ternQueryRequestMsg{session: s.id, ctx: queryCtx, statement: statement, confirmed: confirmed, reply: reply})
				select {
				case result := <-reply:
					return result.snapshot, result.err
				case <-terminalCtx.Done():
					return ternview.Snapshot{}, terminalCtx.Err()
				}
			}
			var runErr error
			if runtime.native != nil {
				draft, runErr = runtime.native.Run(viewerCtx, snapshot, query, inspect, s.updates)
			} else {
				draft, runErr = ternview.RunWithUpdates(viewerCtx, snapshot, query, inspect, s.updates, in, out)
			}
			barrier := make(chan struct{})
			select {
			case s.chatRequests <- ternChatDispatch{barrier: barrier}:
				select {
				case <-barrier:
				case <-ctx.Done():
				}
			case <-ctx.Done():
			}
			return runErr
		}
		if runtime.native != nil {
			// The session already owns the terminal; run the surface directly
			// and keep the program's headless event loop available.
			runtime.nativeViews.Add(1)
			defer runtime.nativeViews.Done()
			err = runViewer(ctx, nil, nil)
		} else {
			err = runtime.program.WithTerminal(runViewer)
		}
		return ternSessionFinishedMsg{session: s.id, draft: draft, initialDraft: snapshot.Statement, err: err, automatic: automatic}
	}
	return tea.Batch(viewer, m.ternLoadChatHistory())
}

func (m *Model) ternLoadChatHistory() tea.Cmd {
	s := m.ternActive
	history := m.chat.component.History
	if s == nil || history == nil || s.connectionID == "" {
		return nil
	}
	s.historySeq++
	seq, session, scope, ctx := s.historySeq, s.id, s.connectionID, s.ctx
	return func() tea.Msg {
		conversations, err := history.Conversations(ctx, scope)
		return ternChatHistoryMsg{session: session, seq: seq, conversations: conversations, err: err}
	}
}

// ternAISettingsFromConfig converts the user-layer config for the native CRUD UI.
func ternAISettingsFromConfig(config ai.Config) ternview.AISettings {
	var settings ternview.AISettings
	for id, provider := range config.Providers {
		modelAPIs := make(map[string]string, len(provider.ModelAPIs))
		for model, api := range provider.ModelAPIs {
			modelAPIs[model] = string(api)
		}
		settings.Providers = append(settings.Providers, ternview.AIProviderConfig{
			ID: id, Name: provider.Name, API: string(provider.API), BaseURL: provider.BaseURL,
			APIKey: provider.APIKey, Models: append([]string(nil), provider.Models...), ModelAPIs: modelAPIs,
		})
	}
	sort.Slice(settings.Providers, func(i, j int) bool { return settings.Providers[i].ID < settings.Providers[j].ID })
	for _, id := range canonicalAIAgents {
		if role, ok := config.Agents[id]; ok {
			settings.Roles = append(settings.Roles, ternview.AIRoleConfig{
				ID: id, Name: role.Name, Provider: role.Provider, Model: role.Model, SystemPrompt: role.SystemPrompt,
			})
		}
	}
	return settings
}

// saveNativeAISettings replaces providers and canonical roles in the user AI
// configuration, preserving unmanaged agents, then activates the new client.
func (m *Model) saveNativeAISettings(settings *ternview.AISettings) error {
	if settings == nil {
		return errors.New("AI configuration is missing")
	}
	path := m.userAIPath()
	if path == "" {
		return errors.New("unable to determine user AI configuration path")
	}
	existing, err := ai.LoadFile(path)
	if err != nil {
		return err
	}
	config := ai.Config{Providers: map[string]ai.Provider{}, Agents: map[string]ai.Agent{}}
	for id, agent := range existing.Agents {
		config.Agents[id] = agent
	}
	for _, provider := range settings.Providers {
		id := strings.TrimSpace(provider.ID)
		if id == "" {
			return errors.New("provider ID is required")
		}
		if _, exists := config.Providers[id]; exists {
			return fmt.Errorf("provider %q appears more than once", id)
		}
		models := make([]string, 0, len(provider.Models))
		for _, model := range provider.Models {
			if model = strings.TrimSpace(model); model != "" {
				models = append(models, model)
			}
		}
		var modelAPIs map[string]ai.API
		if len(provider.ModelAPIs) > 0 {
			modelAPIs = make(map[string]ai.API, len(provider.ModelAPIs))
			for model, api := range provider.ModelAPIs {
				if api = strings.TrimSpace(api); api != "" {
					modelAPIs[model] = ai.API(api)
				}
			}
		}
		config.Providers[id] = ai.Provider{
			Name: strings.TrimSpace(provider.Name), API: ai.API(strings.TrimSpace(provider.API)),
			BaseURL: strings.TrimSpace(provider.BaseURL), APIKey: strings.TrimSpace(provider.APIKey),
			Models: models, ModelAPIs: modelAPIs,
		}
	}
	for _, id := range canonicalAIAgents {
		delete(config.Agents, id)
	}
	assistant := false
	for _, role := range settings.Roles {
		id := strings.TrimSpace(role.ID)
		if !slices.Contains(canonicalAIAgents, id) {
			continue
		}
		provider := strings.TrimSpace(role.Provider)
		model := strings.TrimSpace(role.Model)
		if provider == "" || model == "" {
			continue
		}
		name := strings.TrimSpace(role.Name)
		if name == "" {
			name = strings.ToUpper(id[:1]) + id[1:]
		}
		prompt := role.SystemPrompt
		if strings.TrimSpace(prompt) == "" {
			prompt = defaultAgentSystemPrompt
		}
		config.Agents[id] = ai.Agent{Name: name, Provider: provider, Model: model, SystemPrompt: prompt}
		if id == "assistant" {
			assistant = true
		}
	}
	if !assistant {
		return errors.New("assistant role is required")
	}
	if err := ai.Save(path, config); err != nil {
		return err
	}
	if m.aiConfigLoader != nil {
		client, err := m.aiConfigLoader()
		if err != nil {
			return fmt.Errorf("saved configuration but could not activate it: %w", err)
		}
		m.SetAI(client, m.chat.component.History)
	}
	return nil
}

// ternAISettingsSave applies one native CRUD save on the model goroutine.
func (m Model) ternAISettingsSave(message ternAISettingsSaveMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || message.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		message.reply <- context.Canceled
		return m, nil
	}
	if err := m.saveNativeAISettings(&message.settings); err != nil {
		message.reply <- err
		return m, nil
	}
	m.setStatus("AI configured")
	message.reply <- nil
	return m, nil
}

func (m Model) ternChatSnapshot() ternview.ChatSnapshot {
	component := m.chat.component
	snapshot := ternview.ChatSnapshot{
		Enabled:       component.Enabled,
		ActiveID:      component.ActiveID,
		PromptHistory: append([]string(nil), component.PromptHistory...),
	}
	if m.chat.nativeDrafts != nil {
		snapshot.Drafts = make(map[string]string, len(m.chat.nativeDrafts))
		for id, draft := range m.chat.nativeDrafts {
			snapshot.Drafts[id] = draft
		}
	}
	if m.ternActive != nil {
		snapshot.Error = m.ternActive.chatError
		snapshot.SendRequestID = m.ternActive.sendRequestID
		snapshot.SendAccepted = m.ternActive.sendAccepted
		snapshot.SendError = m.ternActive.sendError
		snapshot.SendConversationID = m.ternActive.draftTo
		snapshot.Selecting = m.ternActive.selecting
		snapshot.SwitchRequestID = m.ternActive.switchRequestID
		snapshot.SwitchError = m.ternActive.switchError
	}
	run := component.Runs[component.ActiveID]
	if run != nil {
		if run.Gen != 0 {
			snapshot.RunID = strconv.FormatInt(run.Gen, 10)
		}
		for _, message := range run.Messages {
			if message.Role == "user" || message.Role == "assistant" {
				if message.Content != "" {
					snapshot.Messages = append(snapshot.Messages, ternview.ChatMessage{Role: string(message.Role), Content: message.Content})
				}
			}
		}
		snapshot.Streaming, snapshot.Busy = run.StreamBuffer, run.Loading
		if run.RoundState != nil {
			snapshot.ToolActivity = "Using database tools"
		}
	}
	var conversations []ai.Conversation
	if m.ternActive != nil {
		conversations = m.ternActive.conversations
	}
	seen := make(map[string]bool, len(conversations))
	for _, conversation := range conversations {
		run := component.Runs[conversation.ID]
		snapshot.Conversations = append(snapshot.Conversations, ternview.ChatConversation{ID: conversation.ID, Title: conversation.Title, Busy: run != nil && run.Loading})
		seen[conversation.ID] = true
	}
	for id, conversation := range component.Runs {
		if seen[id] || len(conversation.Messages) == 0 {
			continue
		}
		title := "Conversation"
		for _, message := range conversation.Messages {
			if message.Role == "user" {
				title = chat.TruncateTitle(message.Content)
				break
			}
		}
		snapshot.Conversations = append(snapshot.Conversations, ternview.ChatConversation{ID: id, Title: title, Busy: conversation.Loading})
	}
	sort.Slice(snapshot.Conversations, func(i, j int) bool { return snapshot.Conversations[i].Title < snapshot.Conversations[j].Title })
	if run != nil && run.PendingWrite != nil {
		if pending := m.chatPendingWrite(run.Gen); pending != nil {
			target := m.ternChatTarget()
			snapshot.Approval = &ternview.ChatApproval{
				ID:        ternApprovalID(pending.Generation, run.PendingWrite.Call.ID, run.ConversationID, pending.Statement, target, m.openTag, m.serviceGeneration),
				Statement: pending.Statement, Target: target,
			}
		}
	}
	return snapshot
}

func ternApprovalID(gen int64, callID, conversationID, statement, target string, openTag, serviceGeneration uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%q:%q:%q:%q:%d:%d", gen, callID, conversationID, statement, target, openTag, serviceGeneration)))
	return fmt.Sprintf("%x", sum)
}

func (m Model) ternChatTarget() string {
	profileID := m.connectionProfileID()
	name := ""
	for _, profile := range m.connection.component.Profiles {
		if profile.ID == profileID {
			name = profile.Name
			break
		}
	}
	if name == "" {
		name = profileID
	}
	product := m.databaseInfo.Product
	database := m.connectedDatabase()
	if database == "" && strings.EqualFold(product, "SQLite") {
		target := m.Target
		if strings.HasPrefix(target, "file:") {
			parsed, err := url.Parse(target)
			if err == nil && parsed.User == nil && (parsed.Host == "" || parsed.Host == "localhost") {
				target = parsed.Path
				if target == "" {
					target = parsed.Opaque
				}
			} else {
				target = ""
			}
		} else if strings.Contains(target, "://") {
			target = ""
		} else {
			target, _, _ = strings.Cut(target, "?")
		}
		if target == ":memory:" {
			database = target
		} else if target != "" {
			database, _ = filepath.Abs(target)
		}
	}
	if name == "" {
		name = "Unknown connection"
	}
	if database != "" {
		if product != "" {
			product += " / "
		}
		product += database
	} else {
		if product != "" {
			product += " / "
		}
		product += "unknown database target"
	}
	return sharedsql.SanitizeDisplay(name+" ("+product+")", 4096)
}

func (m Model) ternChatRequest(message ternChatRequestMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || message.session != s.id {
		return m, nil
	}
	component := &m.chat.component
	request := message.request
	if s.openTag != m.openTag || s.connectionID != m.connectionID || message.ctx.Err() != nil {
		if request.Action == "send" {
			s.sendRequestID, s.sendAccepted, s.sendError = request.RequestID, false, "Connection or session changed"
		} else if request.Action == "new" || request.Action == "select" {
			s.switchRequestID, s.switchError = request.RequestID, "Connection or session changed"
		}
		return m, nil
	}
	runID := ""
	if run := component.Runs[component.ActiveID]; run != nil && run.Gen != 0 {
		runID = strconv.FormatInt(run.Gen, 10)
	}
	switch request.Action {
	case "draft":
		if m.chat.nativeDrafts == nil {
			m.chat.nativeDrafts = make(map[string]string)
		}
		id := request.ConversationID
		if request.RequestID != 0 && request.RequestID == s.draftSendID && id == s.draftFrom {
			id = s.draftTo
		}
		m.chat.nativeDrafts[id] = request.Text
	case "send":
		s.sendRequestID, s.sendAccepted, s.sendError = request.RequestID, false, ""
		switch {
		case request.ConversationID != component.ActiveID || request.RunID != runID || s.selecting:
			s.sendError = "Conversation changed; message was not sent"
		case !component.Enabled:
			s.sendError = "AI is not configured"
		case component.ActiveRun().Loading:
			s.sendError = "Assistant is already working"
		case strings.TrimSpace(request.Text) == "":
			s.sendError = "Message is empty"
		}
		if s.sendError != "" {
			return m, nil
		}
		s.chatError = ""
		previousGen := component.ActiveRun().Gen
		component.Input.SetValue(request.Text)
		updated, event, cmd := component.StartChat(m.chatLayout())
		m.chat.component = updated
		run := updated.ActiveRun()
		accepted := (run.Loading && run.Gen != previousGen) || updated.Input.Value() == ""
		if !accepted {
			if status, ok := event.(chat.StatusChanged); ok {
				s.sendError = status.Text
			} else {
				s.sendError = "Message could not be sent"
			}
			return m, nil
		}
		s.sendAccepted = true
		s.draftSendID, s.draftFrom, s.draftTo = request.RequestID, request.ConversationID, updated.ActiveID
		if draft, ok := m.chat.nativeDrafts[request.ConversationID]; ok {
			if draft == request.Text {
				delete(m.chat.nativeDrafts, request.ConversationID)
			} else if request.ConversationID != updated.ActiveID {
				delete(m.chat.nativeDrafts, request.ConversationID)
				m.chat.nativeDrafts[updated.ActiveID] = draft
			}
		}
		if run.Loading {
			if s.chatRuns == nil {
				s.chatRuns = make(map[int64]bool)
			}
			s.chatRuns[run.Gen] = true
		}
		model, command := m.applyChatEvent(event, cmd)
		return model, tea.Batch(command, m.ternLoadChatHistory())
	case "cancel":
		run := component.ActiveRun()
		if request.ConversationID != component.ActiveID || request.RunID != runID || !run.Loading || s.selecting {
			s.chatError = "Conversation or assistant run changed; cancellation was not applied"
			return m, nil
		}
		if run.RoundState != nil {
			run.RoundState.ReleaseContexts()
			run.RoundState = nil
		}
		if run.Cancel != nil {
			run.Cancel()
			run.Cancel = nil
		}
		run.Canceled = true
		run.PendingWrite = nil
		m.chatTakePendingWrite(run.Gen)
		return m.updateChat(chat.StreamMsg{ConversationID: run.ConversationID, Gen: run.Gen, Err: context.Canceled}, m.keybindings)
	case "apply-sql":
		s.chatError = ""
		return m, m.applyChatSQL()
	case "clear", "delete":
		s.chatError = ""
		return m, m.chat.component.DeleteHistory(m.chatLayout(), request.Action == "clear")
	case "new":
		s.switchRequestID, s.switchError = request.RequestID, ""
		if request.ConversationID != component.ActiveID || request.RunID != runID {
			s.switchError = "Conversation changed"
			return m, nil
		}
		component.LoadSeq++
		if component.ActiveID == "" {
			if run := component.Runs[""]; run != nil {
				m.chatTakePendingWrite(run.Gen)
			}
		}
		component.NewConversation()
		s.selecting = false
		s.chatError = ""
	case "select":
		s.switchError = ""
		if request.ConversationID != component.ActiveID || request.RunID != runID {
			s.switchRequestID, s.switchError = request.RequestID, "Conversation changed"
			return m, nil
		}
		if _, ok := component.Runs[request.ID]; ok {
			component.LoadSeq++
			s.switchRequestID = request.RequestID
			s.selecting = false
			component.ActiveID = request.ID
			component.RefreshView()
			s.chatError = ""
			return m, nil
		}
		for _, conversation := range s.conversations {
			if conversation.ID == request.ID && component.History != nil {
				component.LoadSeq++
				seq, session, scope, ctx, history := component.LoadSeq, s.id, s.connectionID, s.ctx, component.History
				s.selecting = true
				s.pendingSwitchID = request.RequestID
				s.chatError = ""
				return m, func() tea.Msg {
					messages, err := history.Messages(ctx, scope, request.ID)
					return ternChatMessagesMsg{session: session, message: chat.MessagesLoadedMsg{ConnectionID: scope, ConversationID: request.ID, Messages: messages, Seq: seq, Err: err}}
				}
			}
		}
		s.switchRequestID, s.switchError = request.RequestID, "Conversation is unavailable"
	case "approve", "reject":
		run := component.ActiveRun()
		pending := m.chatPendingWrite(run.Gen)
		if pending == nil || !run.Loading || run.Canceled || run.RoundState == nil || run.PendingWrite == nil ||
			request.ID != ternApprovalID(pending.Generation, run.PendingWrite.Call.ID, run.ConversationID, pending.Statement, m.ternChatTarget(), m.openTag, m.serviceGeneration) {
			s.chatError = "Write approval changed; review the current request"
			return m, nil
		}
		approved := *pending
		s.chatError = ""
		m.chatTakePendingWrite(run.Gen)
		if request.Action == "reject" {
			return m, func() tea.Msg {
				return chat.WriteResultMsg{Gen: approved.Generation, Err: "execution canceled by user", Declined: true}
			}
		}
		if component.ReadOnly || time.Now().After(approved.Deadline) {
			return m, func() tea.Msg {
				return chat.WriteResultMsg{Gen: approved.Generation, Err: "write unavailable or tool time budget ended"}
			}
		}
		db := m.Database
		ctx := run.RoundState.ChatContext
		workers := m.chat.workers
		return m, func() tea.Msg {
			result, err := workers.execute(ctx, func(ctx context.Context) (sharedsql.Result, error) {
				return db.Execute(ctx, approved.Statement)
			})
			if err != nil {
				return chat.WriteResultMsg{Gen: approved.Generation, Err: err.Error()}
			}
			return chat.WriteResultMsg{Gen: approved.Generation, Content: chat.FormatResult(result)}
		}
	}
	return m, nil
}

func (m Model) ternRequest(request ternQueryRequestMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || request.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		request.reply <- ternQueryReply{err: context.Canceled}
		return m, nil
	}
	var err error
	switch {
	case request.ctx.Err() != nil:
		err = request.ctx.Err()
	case m.Running():
		err = errors.New("a query is already running")
	case strings.TrimSpace(request.statement) == "":
		err = errors.New("query is empty")
	case !request.confirmed && m.queryRequiresConfirmation(request.statement):
		err = ternview.ErrConfirmationRequired
	}
	if err != nil {
		request.reply <- ternQueryReply{snapshot: m.ternPublish(), err: err}
		return m, nil
	}
	reloadSchema := false
	if fields := strings.Fields(request.statement); len(fields) > 0 {
		switch strings.ToUpper(fields[0]) {
		case "ALTER", "CREATE", "DROP", "RENAME":
			reloadSchema = true
		}
	}
	updated, cmd := m.startQueryStatementContext(request.ctx, request.statement, reloadSchema)
	m = updated.(Model)
	if cmd == nil {
		request.reply <- ternQueryReply{snapshot: m.ternPublish(), err: errors.New("query could not be started")}
		return m, nil
	}
	s.pending = &request
	// Start the tracked worker here, not when Bubble Tea later schedules a
	// command: shutdown may discard an unscheduled command entirely.
	m.ternRuntime.queries.Add(1)
	type queryOutcome struct {
		message    tea.Msg
		panicValue any
	}
	done := make(chan queryOutcome, 1)
	go func() {
		defer m.ternRuntime.queries.Done()
		defer func() {
			if value := recover(); value != nil {
				done <- queryOutcome{panicValue: value}
			}
		}()
		// The service outcome is authoritative even if cancellation raced
		// with its reply: a successful mutation may already be committed.
		done <- queryOutcome{message: cmd()}
	}()
	return m, func() tea.Msg {
		outcome := <-done
		if outcome.panicValue != nil {
			panic(outcome.panicValue)
		}
		return outcome.message
	}
}

// ternBrowseWrite validates and launches one native browse write. The
// viewer blocks on reply; the returned command executes the write and then
// delivers the completion message to the update loop.
func (m Model) ternBrowseWrite(request ternBrowseWriteMsg) (tea.Model, tea.Cmd) {
	fail := func(err error) (tea.Model, tea.Cmd) {
		request.reply <- ternview.BrowseWriteResult{Err: err}
		return m, nil
	}
	s := m.ternActive
	if s == nil || request.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return fail(context.Canceled)
	}
	if m.ReadOnly {
		return fail(errors.New("connection is read-only"))
	}
	writer := m.rowWriter()
	if writer == nil {
		return fail(m.rowWriteUnsupportedError())
	}
	naming := schema.Model{}
	table := naming.TableName(schema.Item{Name: request.request.Item.Name, Database: request.request.Item.Database}, schema.Snapshot{Database: m.databaseInfo})
	if strings.TrimSpace(table) == "" || request.request.Item.Name == "" {
		return fail(errors.New("write target is missing"))
	}
	write := request.request
	ctx := m.appContext
	m.ternRuntime.queries.Add(1)
	return m, func() tea.Msg {
		defer m.ternRuntime.queries.Done()
		startedAt := time.Now()
		var result sharedsql.Result
		var err error
		switch write.Action {
		case "insert":
			result, err = writer.InsertRow(ctx, table, write.Values)
			if err == nil && result.RowsAffected != 1 {
				err = fmt.Errorf("inserted %d rows, want 1", result.RowsAffected)
			}
		case "update":
			result, err = writer.UpdateRow(ctx, table, write.Key, write.Values)
			if err == nil && result.RowsAffected != 1 {
				err = fmt.Errorf("updated %d rows, want 1", result.RowsAffected)
			}
		case "delete":
			result, err = writer.DeleteRow(ctx, table, write.Key)
			if err == nil && result.RowsAffected != 1 {
				err = fmt.Errorf("deleted %d rows, want 1", result.RowsAffected)
			}
		default:
			err = fmt.Errorf("unknown write action %q", write.Action)
		}
		if err != nil {
			request.reply <- ternview.BrowseWriteResult{Err: err}
		} else {
			request.reply <- ternview.BrowseWriteResult{Status: "1 row written", Changed: result.RowsAffected}
		}
		return ternBrowseWriteDoneMsg{
			session:   request.session,
			request:   write,
			table:     table,
			statement: writeLogStatement(browseWritePreview(table, write), result),
			metadata:  result.StatementMetadata,
			startedAt: startedAt,
			err:       err,
		}
	}
}

// ternDocumentWrite validates and launches one native document write.
func (m Model) ternDocumentWrite(message ternDocumentWriteMsg) (tea.Model, tea.Cmd) {
	fail := func(err error) (tea.Model, tea.Cmd) {
		message.reply <- ternDocumentWriteReply{err: err}
		return m, nil
	}
	s := m.ternActive
	if s == nil || message.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return fail(context.Canceled)
	}
	if m.ReadOnly {
		return fail(errors.New("connection is read-only"))
	}
	writer := m.documentWriter()
	if writer == nil {
		return fail(m.rowWriteUnsupportedError())
	}
	request := message.request
	collection := strings.TrimSpace(request.Collection)
	if collection == "" {
		return fail(errors.New("document collection is missing"))
	}
	ctx := m.appContext
	preview := documentWritePreview(collection, request)
	m.ternRuntime.queries.Add(1)
	return m, func() tea.Msg {
		defer m.ternRuntime.queries.Done()
		startedAt := time.Now()
		var result sharedsql.Result
		var err error
		switch request.Operation {
		case sharedsql.DocumentWriteInsert:
			if request.Document == nil {
				err = errors.New("document payload is missing")
			} else {
				result, err = writer.InsertDocument(ctx, collection, *request.Document)
				if err == nil && result.RowsAffected != 1 {
					err = fmt.Errorf("inserted %d rows, want 1", result.RowsAffected)
				}
			}
		case sharedsql.DocumentWriteReplace:
			if request.ID == nil || request.Document == nil {
				err = errors.New("document identity or payload is missing")
			} else {
				result, err = writer.ReplaceDocument(ctx, collection, *request.ID, *request.Document)
				if err == nil && result.RowsAffected != 1 {
					err = fmt.Errorf("updated %d rows, want 1", result.RowsAffected)
				}
			}
		case sharedsql.DocumentWriteDelete:
			if request.ID == nil {
				err = errors.New("document identity is missing")
			} else {
				result, err = writer.DeleteDocument(ctx, collection, *request.ID)
				if err == nil && result.RowsAffected != 1 {
					err = fmt.Errorf("deleted %d rows, want 1", result.RowsAffected)
				}
			}
		default:
			err = fmt.Errorf("unsupported document write operation %q", request.Operation)
		}
		if err != nil {
			message.reply <- ternDocumentWriteReply{err: err}
		} else {
			message.reply <- ternDocumentWriteReply{result: sharedsql.WriteResult{
				RowsAffected:      result.RowsAffected,
				Statement:         result.Statement,
				StatementMetadata: result.StatementMetadata,
			}}
		}
		return ternDocumentWriteDoneMsg{
			session:   message.session,
			request:   request,
			statement: writeLogStatement(preview, result),
			metadata:  result.StatementMetadata,
			startedAt: startedAt,
			err:       err,
		}
	}
}

// documentWritePreview renders the structured preview for a native document
// write when the driver returns no native statement.
func documentWritePreview(collection string, request sharedsql.DocumentWriteRequest) string {
	switch request.Operation {
	case sharedsql.DocumentWriteInsert, sharedsql.DocumentWriteReplace:
		data := ""
		if request.Document != nil {
			data = string(request.Document.Data)
		}
		return fmt.Sprintf("Table: %s\nDocument:\n%s", collection, data)
	case sharedsql.DocumentWriteDelete:
		id := ""
		if request.ID != nil {
			id = string(request.ID.Data)
		}
		return fmt.Sprintf("Table: %s\nKey:\n  _id = %s", collection, id)
	default:
		return ""
	}
}

// ternDocumentWriteFinished records the document write in the query log and status.
func (m Model) ternDocumentWriteFinished(done ternDocumentWriteDoneMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || done.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return m, nil
	}
	text := map[sharedsql.DocumentWriteOperation]string{
		sharedsql.DocumentWriteInsert:  "inserted 1 row",
		sharedsql.DocumentWriteReplace: "updated 1 row",
		sharedsql.DocumentWriteDelete:  "deleted 1 row",
	}[done.request.Operation]
	var appendCmd tea.Cmd
	if done.statement != "" {
		appendCmd = m.appendQueryLog(actionLogEntry(done.statement, done.metadata, done.startedAt, done.err, text))
	}
	if done.err != nil {
		action := map[sharedsql.DocumentWriteOperation]string{
			sharedsql.DocumentWriteInsert:  "inserting document",
			sharedsql.DocumentWriteReplace: "saving document",
			sharedsql.DocumentWriteDelete:  "deleting document",
		}[done.request.Operation]
		m.setStatus(rowWriteFailureStatus(action, done.metadata, done.err))
	} else {
		m.setStatus(map[sharedsql.DocumentWriteOperation]string{
			sharedsql.DocumentWriteInsert:  "document inserted",
			sharedsql.DocumentWriteReplace: "document saved",
			sharedsql.DocumentWriteDelete:  "document deleted",
		}[done.request.Operation])
	}
	m.ternPublish()
	return m, appendCmd
}

// ternBrowseWriteFinished records the write in the query log and status.
func (m Model) ternBrowseWriteFinished(done ternBrowseWriteDoneMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || done.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return m, nil
	}
	text := map[string]string{"insert": "inserted 1 row", "update": "updated 1 row", "delete": "deleted 1 row"}[done.request.Action]
	var appendCmd tea.Cmd
	if done.statement != "" {
		appendCmd = m.appendQueryLog(actionLogEntry(done.statement, done.metadata, done.startedAt, done.err, text))
	}
	if done.err != nil {
		m.setStatus(rowWriteFailureStatus("writing row", done.metadata, done.err))
	} else {
		m.setStatus(text)
	}
	m.ternPublish()
	return m, appendCmd
}

// ternSchemaChange validates one native schema mutation and runs it off the
// update goroutine. Statement actions execute their DDL; the remaining
// actions call the driver's typed schema methods.
func (m Model) ternSchemaChange(message ternSchemaChangeMsg) (tea.Model, tea.Cmd) {
	fail := func(err error) (tea.Model, tea.Cmd) {
		message.reply <- ternview.SchemaChangeResult{Err: err}
		return m, nil
	}
	s := m.ternActive
	if s == nil || message.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return fail(context.Canceled)
	}
	if m.ReadOnly {
		return fail(errors.New("connection is read-only"))
	}
	service := m.Database
	if service == nil {
		return fail(errors.New("no database is open"))
	}
	request := message.request
	if strings.TrimSpace(request.Action) == "" {
		return fail(errors.New("schema action is missing"))
	}
	naming := schema.Model{}
	target := naming.TableName(schema.Item{Name: request.Item.Name, Database: request.Item.Database}, schema.Snapshot{Database: m.databaseInfo})
	if request.Statement == "" && target == "" {
		return fail(errors.New("schema target is missing"))
	}
	if request.Action != "create-database" && request.Action != "rename-database" && request.Action != "drop-database" &&
		request.Action != "create-schema" && request.Action != "rename-schema" && request.Action != "drop-schema" &&
		request.Action != "create-table" && target == "" {
		return fail(errors.New("schema target is missing"))
	}
	ctx := m.appContext
	m.ternRuntime.queries.Add(1)
	return m, func() tea.Msg {
		defer m.ternRuntime.queries.Done()
		startedAt := time.Now()
		var statement string
		var metadata *sharedsql.StatementMetadata
		var err error
		switch request.Action {
		case "create-table", "rename-table", "drop-table", "create-database", "rename-database", "drop-database", "create-schema", "rename-schema", "drop-schema":
			statement = request.Statement
			if strings.TrimSpace(statement) == "" {
				err = errors.New("schema statement is missing")
				break
			}
			var result sharedsql.Result
			result, err = service.Execute(ctx, statement)
			metadata = result.StatementMetadata
		case "add-column":
			if request.ColumnDef == nil {
				err = errors.New("column definition is missing")
				break
			}
			statement = m.columnAddStatement(target, *request.ColumnDef)
			err = service.AddColumn(ctx, target, *request.ColumnDef)
		case "alter-column":
			if request.Column == nil {
				err = errors.New("column change is missing")
				break
			}
			statement = nativeColumnChangeStatement(m.actionIdentifier(target), *request.Column)
			err = service.AlterColumn(ctx, target, *request.Column)
		case "drop-column":
			statement = m.dropColumnStatement(target, request.Previous)
			err = service.DropColumn(ctx, target, request.Previous)
		case "create-index", "replace-index":
			if request.Index == nil {
				err = errors.New("index definition is missing")
				break
			}
			statement = m.indexChangeStatement(target, request.Previous, *request.Index)
			if request.Action == "create-index" {
				err = service.CreateIndex(ctx, target, *request.Index)
			} else {
				err = service.ReplaceIndex(ctx, target, request.Previous, *request.Index)
			}
		case "drop-index":
			statement = m.dropIndexStatement(target, request.Previous)
			err = service.DropIndex(ctx, target, request.Previous)
		case "create-fk", "replace-fk":
			if request.ForeignKey == nil {
				err = errors.New("foreign-key definition is missing")
				break
			}
			statement = m.foreignKeyChangeStatement(target, request.Previous, *request.ForeignKey)
			if request.Action == "create-fk" {
				err = service.CreateForeignKey(ctx, target, *request.ForeignKey)
			} else {
				err = service.ReplaceForeignKey(ctx, target, request.Previous, *request.ForeignKey)
			}
		case "drop-fk":
			statement = m.dropForeignKeyStatement(target, request.Previous)
			err = service.DropForeignKey(ctx, target, request.Previous)
		default:
			err = fmt.Errorf("unknown schema action %q", request.Action)
		}
		status := schemaChangeStatus(request.Action)
		if err != nil {
			message.reply <- ternview.SchemaChangeResult{Err: err}
		} else {
			message.reply <- ternview.SchemaChangeResult{Statement: statement, Status: status}
		}
		return ternSchemaChangeDoneMsg{
			session:   message.session,
			request:   request,
			target:    target,
			statement: statement,
			metadata:  metadata,
			startedAt: startedAt,
			err:       err,
		}
	}
}

// ternSchemaChangeFinished records the mutation in the query log and
// refreshes the schema surfaces the native viewer and the TUI share.
func (m Model) ternSchemaChangeFinished(done ternSchemaChangeDoneMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || done.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return m, nil
	}
	status := schemaChangeStatus(done.request.Action)
	var appendCmd tea.Cmd
	if done.statement != "" {
		appendCmd = m.appendQueryLog(actionLogEntry(done.statement, done.metadata, done.startedAt, done.err, status))
	}
	if done.err != nil {
		m.setStatus(safeText(pluginFailureStatus(done.err, "schema change: "+done.err.Error())))
	} else {
		m.setStatus(status)
	}
	m.ternPublish()
	return m, tea.Batch(appendCmd, m.loadSchema(), m.loadSchemaForeignKeysAll(), m.loadSchemaIndexesAll())
}

func schemaChangeStatus(action string) string {
	switch action {
	case "create-table":
		return "table created"
	case "rename-table":
		return "table renamed"
	case "drop-table":
		return "table dropped"
	case "create-database":
		return "database created"
	case "rename-database":
		return "database renamed"
	case "drop-database":
		return "database dropped"
	case "create-schema":
		return "schema created"
	case "rename-schema":
		return "schema renamed"
	case "drop-schema":
		return "schema dropped"
	case "add-column":
		return "column added"
	case "alter-column":
		return "column updated"
	case "drop-column":
		return "column deleted"
	case "create-index":
		return "index created"
	case "replace-index":
		return "index updated"
	case "drop-index":
		return "index deleted"
	case "create-fk":
		return "foreign key created"
	case "replace-fk":
		return "foreign key updated"
	case "drop-fk":
		return "foreign key deleted"
	}
	return "schema updated"
}

// nativeColumnChangeStatement is the display-only preview for a native
// column change; the driver owns the real statement.
func nativeColumnChangeStatement(table string, change sharedsql.ColumnChange) string {
	statement := "ALTER TABLE " + table + " ALTER COLUMN " + change.PreviousName + " TYPE " + strings.TrimSpace(change.Type)
	if change.Nullable {
		statement += " NULL"
	} else {
		statement += " NOT NULL"
	}
	if change.DefaultValue != nil {
		statement += " DEFAULT " + *change.DefaultValue
	}
	return statement
}

// browseWritePreview is the display-only statement for a native row write;
// the driver's own statement wins in writeLogStatement.
func browseWritePreview(table string, request ternview.BrowseWriteRequest) string {
	switch request.Action {
	case "insert":
		var columns, values []string
		for _, value := range request.Values {
			columns = append(columns, value.Name)
			values = append(values, browseWritePreviewValue(value.Value))
		}
		return "INSERT INTO " + table + " (" + strings.Join(columns, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
	case "update":
		var sets []string
		for _, value := range request.Values {
			sets = append(sets, value.Name+" = "+browseWritePreviewValue(value.Value))
		}
		var where []string
		for _, key := range request.Key {
			where = append(where, key.Name+" = "+browseWritePreviewValue(key.Value))
		}
		return "UPDATE " + table + " SET " + strings.Join(sets, ", ") + " WHERE " + strings.Join(where, " AND ")
	case "delete":
		return browseDeletePreview(table, request.Key)
	default:
		return ""
	}
}

func (m Model) ternExplainRequest(request ternExplainRequestMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || request.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		request.reply <- ternQueryReply{err: context.Canceled}
		return m, nil
	}
	var err error
	switch {
	case request.ctx.Err() != nil:
		err = request.ctx.Err()
	case m.Running():
		err = errors.New("a query is already running")
	case strings.TrimSpace(request.statement) == "":
		err = errors.New("query is empty")
	}
	if err != nil {
		request.reply <- ternQueryReply{snapshot: m.ternPublish(), err: err}
		return m, nil
	}
	updated, cmd := m.startExplainStatementContext(request.ctx, request.statement, request.mode)
	m = updated.(Model)
	if cmd == nil {
		request.reply <- ternQueryReply{snapshot: m.ternPublish(), err: errors.New("explain could not be started")}
		return m, nil
	}
	s.pendingExplain = &request
	m.ternRuntime.queries.Add(1)
	type explainOutcome struct {
		message    tea.Msg
		panicValue any
	}
	done := make(chan explainOutcome, 1)
	go func() {
		defer m.ternRuntime.queries.Done()
		defer func() {
			if value := recover(); value != nil {
				done <- explainOutcome{panicValue: value}
			}
		}()
		done <- explainOutcome{message: cmd()}
	}()
	return m, func() tea.Msg {
		outcome := <-done
		if outcome.panicValue != nil {
			panic(outcome.panicValue)
		}
		return outcome.message
	}
}

func (m *Model) ternFinishExplain(message tea.Msg) {
	s := m.ternActive
	if s == nil || s.pendingExplain == nil {
		return
	}
	var err error
	switch result := message.(type) {
	case explainSucceededMsg:
	case explainFailedMsg:
		err = result.err
	case explainCanceledMsg:
		err = context.Canceled
	default:
		return
	}
	s.pendingExplain.reply <- ternQueryReply{snapshot: m.ternPublish(), err: err}
	s.pendingExplain = nil
}

func (m *Model) ternFinishQuery(message tea.Msg) {
	s := m.ternActive
	if s == nil || s.pending == nil {
		return
	}
	var err error
	switch result := message.(type) {
	case querySucceededMsg:
	case queryFailedMsg:
		err = result.err
	case queryCanceledMsg:
		err = context.Canceled
	default:
		return
	}
	// The caller invokes this after applying the query completion. Its
	// message is also the cancellation decision; checking the context again
	// could report a committed write as canceled.
	s.pending.reply <- ternQueryReply{snapshot: m.ternPublish(), err: err}
	s.pending = nil
}

// browseWritePreviewValue renders one tagged value for the display-only log
// statement. Numbers and timestamps travel as exact text, so quoting them is
// lossless for the preview.
func browseWritePreviewValue(value sharedsql.Value) string {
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
	default:
		return quoteLogString(value.String)
	}
}
