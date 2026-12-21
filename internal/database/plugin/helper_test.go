package plugin

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/l3aro/perk-workbench/internal/database"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

// spawnArgs (declared in loader.go) is the argv appended to every plugin
// spawn. TestMain sets it once so Load re-executes the current test
// binary as the plugin child; production code leaves it nil.
func TestMain(m *testing.M) {
	spawnArgs = []string{"-test.run=TestPluginHelperChild"}
	os.Exit(m.Run())
}

func testEntries(paths ...string) []Entry {
	entries := make([]Entry, len(paths))
	for i, path := range paths {
		entries[i] = Entry{Config: path, Display: path, Executable: path}
	}
	return entries
}

// TestPluginHelperChild is the re-executed plugin child. It serves the
// perk/v1 protocol on stdio, driven by PERK_PLUGIN_* env vars, and always
// ends with os.Exit — never returning to the testing framework, so no
// PASS/ok output corrupts the protocol stream.
func TestPluginHelperChild(t *testing.T) {
	if os.Getenv("PERK_PLUGIN_HELPER") != "1" {
		return
	}
	helper := &pluginHelper{
		name:            os.Getenv("PERK_PLUGIN_NAME"),
		display:         os.Getenv("PERK_PLUGIN_DISPLAY"),
		targets:         strings.Split(os.Getenv("PERK_PLUGIN_TARGETS"), ","),
		protocolVersion: envInt("PERK_PLUGIN_PROTOCOL_VERSION", 1),
		behavior:        os.Getenv("PERK_PLUGIN_BEHAVIOR"),
		marker:          os.Getenv("PERK_PLUGIN_MARKER"),
		rowWriter:       os.Getenv("PERK_PLUGIN_ROW_WRITER") == "1",
		document:        os.Getenv("PERK_PLUGIN_DOCUMENT") == "1",
		writeStatement:  os.Getenv("PERK_PLUGIN_WRITE_STATEMENT"),
		writeMetadata:   os.Getenv("PERK_PLUGIN_WRITE_METADATA"),
		executeMetadata: os.Getenv("PERK_PLUGIN_EXECUTE_METADATA"),
		queryLanguage:   os.Getenv("PERK_PLUGIN_QUERY_LANGUAGE"),
		workspace:       os.Getenv("PERK_PLUGIN_WORKSPACE"),
		explain:         os.Getenv("PERK_PLUGIN_EXPLAIN") == "1",
		workspaceDelay:  time.Duration(envInt("PERK_PLUGIN_WORKSPACE_DELAY_MS", 0)) * time.Millisecond,
		rpcErrorCode:    envInt("PERK_PLUGIN_RPC_ERROR_CODE", -32000),
		rpcErrorMessage: os.Getenv("PERK_PLUGIN_RPC_ERROR_MESSAGE"),
		rpcErrorData:    os.Getenv("PERK_PLUGIN_RPC_ERROR_DATA"),
		initDelay:       time.Duration(envInt("PERK_PLUGIN_INIT_DELAY_MS", 0)) * time.Millisecond,
	}
	if raw := os.Getenv("PERK_PLUGIN_SCHEMA"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &helper.schemaObjects); err != nil {
			os.Exit(2)
		}
		helper.schemaSet = true
	}
	if helper.name == "" {
		helper.name = "pluginkv"
	}
	if helper.display == "" {
		helper.display = "PluginKV"
	}
	if len(helper.targets) == 1 && helper.targets[0] == "" {
		helper.targets = []string{"pluginkv:"}
	}
	helper.serve()
}

type pluginHelper struct {
	reader          *bufio.Reader
	name            string
	display         string
	targets         []string
	protocolVersion int
	behavior        string
	marker          string
	rowWriter       bool
	document        bool
	writeStatement  string
	writeMetadata   string
	executeMetadata string
	queryLanguage   string
	workspace       string
	explain         bool
	workspaceDelay  time.Duration
	rpcErrorCode    int
	rpcErrorMessage string
	rpcErrorData    string
	schemaObjects   []sharedsql.SchemaObject
	schemaSet       bool
	initDelay       time.Duration
}

// serve reads request frames and answers until stdin closes.
func (h *pluginHelper) serve() {
	if flood := envInt("PERK_PLUGIN_STDERR_FLOOD", 0); flood > 0 {
		noise := []byte(strings.Repeat("stderr noise\n", 64)) // 1536 bytes
		for written := 0; written < flood; written += len(noise) {
			_, _ = os.Stderr.Write(noise)
		}
	}
	h.reader = bufio.NewReaderSize(os.Stdin, MaxFrameBytes)
	for {
		frame, err := readFrame(h.reader)
		if err != nil {
			os.Exit(0) // stdin closed: normal end of service
		}
		var incoming struct {
			ID     *uint64         `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(frame, &incoming); err != nil {
			os.Exit(1)
		}
		if incoming.ID == nil {
			h.handleNotification(incoming.Method, incoming.Params)
			continue
		}
		if !h.handleRequest(*incoming.ID, incoming.Method, incoming.Params) {
			return
		}
	}
}

// handleNotification processes a host notification (perk/v1/cancel);
// notifications never get a response.
func (h *pluginHelper) handleNotification(method string, params json.RawMessage) {
	if method != methodCancel {
		return
	}
	var canceled cancelParams
	_ = json.Unmarshal(params, &canceled)
	h.markerLine(fmt.Sprintf("cancel %d", canceled.ID))
}

// handleRequest answers one request. false stops the serve loop.
func (h *pluginHelper) handleRequest(id uint64, method string, params json.RawMessage) bool {
	if method == methodInitialize && h.initDelay > 0 {
		// The race tests hold the child mid-handshake so they can prove
		// Close wins over an in-flight Restart; the marker line
		// publishes that the handshake has started.
		h.markerLine(fmt.Sprintf("init %d", id))
		time.Sleep(h.initDelay)
	}
	switch h.behavior {
	case "wrong_version":
		if method == methodInitialize {
			h.respond(id, initializeResult{ProtocolVersion: 2, Capabilities: h.capabilities()}, nil)
			return true
		}
	case "wrong_jsonrpc":
		fmt.Fprintf(os.Stdout, `{"jsonrpc":"1.0","id":%d,"result":{}}`+"\n", id)
		return true
	case "malformed":
		fmt.Fprint(os.Stdout, "not json\n")
		return true
	case "nonutf8":
		// A frame whose string content is not valid UTF-8: json.Unmarshal
		// would substitute replacement characters, so the host must gate
		// on UTF-8 validity explicitly.
		_, _ = os.Stdout.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":\"\xff\xfe\"}\n"))
		return true
	case "nonnumeric_id":
		fmt.Fprint(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":\"nope\",\"result\":{}}\n")
		return true
	case "oversized":
		fmt.Fprint(os.Stdout, strings.Repeat(" ", 17<<20)+"\n")
		return true
	case "wrong_id":
		h.respond(999999, struct{}{}, nil)
		return true
	case "duplicate":
		// Respond twice to the first request, in one write: the first
		// response completes it, the second is the duplicate that must
		// terminate the host. A single write keeps both frames
		// observable back-to-back, so the host's reader processes the
		// duplicate before any caller can observe the first response.
		result := h.resultFor(method, params)
		frame1 := h.responseFrame(id, result, nil)
		frame2 := h.responseFrame(id, result, nil)
		_, _ = os.Stdout.Write(append(frame1, frame2...))
		return true
	case "exit_on_execute":
		if method == methodExecute || method == methodExecuteReadOnly {
			os.Exit(3)
		}
	case "ignore_cancel":
		if method == methodExecute {
			h.markerLine(fmt.Sprintf("execute %d", id))
			for {
				frame, err := readFrame(h.reader)
				if err != nil {
					time.Sleep(time.Hour)
					continue
				}
				var incoming notification
				if json.Unmarshal(frame, &incoming) == nil && incoming.Method == methodCancel {
					h.markerLine("cancel")
					time.Sleep(time.Hour)
				}
			}
		}
	case "block_execute":
		if method == methodExecute || method == methodExecuteReadOnly {
			h.markerLine(fmt.Sprintf("execute %d", id))
			for {
				frame, err := readFrame(h.reader)
				if err != nil {
					os.Exit(0) // stdin closed before the cancel arrived
				}
				var incoming struct {
					ID     *uint64         `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if err := json.Unmarshal(frame, &incoming); err != nil {
					os.Exit(1)
				}
				if incoming.ID == nil && incoming.Method == methodCancel {
					var canceled cancelParams
					_ = json.Unmarshal(incoming.Params, &canceled)
					if canceled.ID == id {
						h.markerLine(fmt.Sprintf("cancel %d", id))
						h.respond(id, nil, &rpcError{
							Code:    RPCErrorCanceled,
							Message: "canceled",
							Data:    json.RawMessage(`{"kind":"cancelled"}`),
						})
						return true
					}
				}
			}
		}
	case "schema_error":
		if method == methodListSchema {
			h.respond(id, nil, &rpcError{Code: -32000, Message: "schema exploded"})
			return true
		}
	case "rpc_error":
		// Structured operation error on execute (initialize succeeds so
		// the host retains the identity; open still works).
		if method == methodExecute || method == methodExecuteReadOnly {
			h.respond(id, nil, h.rpcError())
			return true
		}
	case "rpc_error_initialize":
		// Structured operation error on initialize itself: the host
		// cannot know the plugin identity yet.
		if method == methodInitialize {
			h.respond(id, nil, h.rpcError())
			return true
		}
	case "out_of_order":
		if method == methodExecute || method == methodExecuteReadOnly {
			// Respond late, from another goroutine, so the immediate
			// responses for other requests overtake this one.
			go func() {
				time.Sleep(300 * time.Millisecond)
				h.respond(id, sharedsql.Result{
					Columns:      []string{"EXECUTED"},
					Rows:         [][]*string{{strPtr("late")}},
					RowsAffected: 1,
					Duration:     time.Millisecond,
				}, nil)
			}()
			return true
		}
		if method == methodListSchema {
			h.respond(id, []sharedsql.SchemaObject{{Database: "pluginkv", Type: "collection", Name: "LISTS"}}, nil)
			return true
		}
	case "block_workspace_view":
		if method == methodWorkspaceView {
			h.markerLine(fmt.Sprintf("workspace-view %d", id))
			if h.workspaceDelay > 0 {
				<-time.After(h.workspaceDelay)
			}
			for {
				frame, err := readFrame(h.reader)
				if err != nil {
					os.Exit(0) // stdin closed before the cancel arrived
				}
				var incoming struct {
					ID     *uint64         `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if err := json.Unmarshal(frame, &incoming); err != nil {
					os.Exit(1)
				}
				if incoming.ID == nil && incoming.Method == methodCancel {
					var canceled cancelParams
					_ = json.Unmarshal(incoming.Params, &canceled)
					if canceled.ID == id {
						h.markerLine(fmt.Sprintf("cancel %d", id))
						h.respond(id, nil, &rpcError{
							Code:    RPCErrorCanceled,
							Message: "canceled",
							Data:    json.RawMessage(`{"kind":"cancelled"}`),
						})
						return true
					}
				}
			}
		}
	}
	h.respond(id, h.resultFor(method, params), nil)
	return true
}

// resultFor builds the canned response for one method.
func (h *pluginHelper) resultFor(method string, params json.RawMessage) any {
	switch method {
	case methodInitialize:
		return initializeResult{ProtocolVersion: h.protocolVersion, Capabilities: h.capabilities()}
	case methodBuildTarget:
		var values database.FormValues
		_ = json.Unmarshal(params, &values)
		return buildTargetResult{Target: "pluginkv:" + values.Host, OK: true}
	case methodOpen:
		return openResult{SessionID: 7, Info: sharedsql.DatabaseInfo{Product: "PluginKV", Version: "helper"}}
	case methodClose, methodValidate, methodCreateIndex, methodReplaceIndex, methodDropIndex,
		methodCreateForeignKey, methodReplaceForeignKey, methodDropForeignKey,
		methodAlterColumn, methodDropColumn, methodAddColumn:
		return struct{}{}
	case methodBrowseTable:
		if raw := os.Getenv("PERK_PLUGIN_BROWSE_TYPED_ROWS"); raw != "" {
			var typed [][]sharedsql.Value
			if err := json.Unmarshal([]byte(raw), &typed); err != nil {
				panic(err)
			}
			return sharedsql.Result{
				Columns:   []string{"unsafe", "exact"},
				Rows:      [][]*string{{strPtr("unsafe"), strPtr("exact")}},
				TypedRows: typed,
			}
		}
		fallthrough
	case methodExecute, methodExecuteReadOnly:
		return sharedsql.Result{
			Columns:           []string{"name"},
			Rows:              [][]*string{{strPtr("widgets")}},
			RowsAffected:      1,
			Duration:          time.Millisecond,
			StatementMetadata: h.metadata(h.executeMetadata),
		}
	case methodWorkspaceView:
		var request workspaceViewParams
		_ = json.Unmarshal(params, &request)
		return sharedsql.Result{
			Columns:      []string{"view", "target"},
			ColumnTypes:  []string{"string", "string"},
			Rows:         [][]*string{{strPtr(request.ViewID), strPtr(string(request.Target.Kind))}},
			RowsAffected: 0,
			Duration:     time.Millisecond,
		}
	case methodExplainOptions:
		return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}, {ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true}}
	case methodExplainPlan:
		var request explainPlanParams
		_ = json.Unmarshal(params, &request)
		return sharedsql.ExplainPlan{
			Statement: "EXPLAIN " + request.Statement,
			Mode:      request.Mode,
			Raw:       "raw plan",
			RawFormat: "text",
			Nodes: []sharedsql.ExplainNode{{
				NodeType: "Seq Scan", Relation: "widgets", Category: sharedsql.ExplainCategoryTableScan,
			}},
		}
	case methodListSchema:
		if h.schemaSet {
			return h.schemaObjects
		}
		return []sharedsql.SchemaObject{{Database: "pluginkv", Type: "collection", Name: "widgets"}}
	case methodTableInfo:
		return []sharedsql.ColumnInfo{{Name: "name", Type: "string", Nullable: true}}
	case methodListIndexes:
		return []sharedsql.IndexInfo{}
	case methodListForeignKeys:
		if raw := os.Getenv("PERK_PLUGIN_FOREIGN_KEYS"); raw != "" {
			return json.RawMessage(raw)
		}
		return []sharedsql.ForeignKeyInfo{}
	case methodListReferencingForeignKeys:
		return []sharedsql.ReferencingForeignKeyInfo{}
	case methodListForeignKeysAll:
		return map[string][]sharedsql.ForeignKeyInfo{}
	case methodListIndexesAll:
		return map[string][]sharedsql.IndexInfo{}
	case methodRowWrite:
		return sharedsql.RowWriteResponse{Result: sharedsql.WriteResult{RowsAffected: 1, Statement: h.writeStatement, StatementMetadata: h.metadata(h.writeMetadata)}}
	case methodDocumentWrite:
		var request documentWriteParams
		_ = json.Unmarshal(params, &request)
		response := sharedsql.DocumentWriteResponse{Result: sharedsql.WriteResult{RowsAffected: 1, Statement: h.writeStatement, StatementMetadata: h.metadata(h.writeMetadata)}}
		if request.Request.Operation == sharedsql.DocumentWriteRead {
			response.Document = request.Request.ID
		}
		return response
	}
	return struct{}{}
}

// rpcError builds the canned structured operation error from env.
func (h *pluginHelper) rpcError() *rpcError {
	rpcErr := &rpcError{Code: h.rpcErrorCode, Message: h.rpcErrorMessage}
	if rpcErr.Message == "" {
		rpcErr.Message = "boom"
	}
	if h.rpcErrorData != "" {
		rpcErr.Data = json.RawMessage(h.rpcErrorData)
	}
	return rpcErr
}

// metadata decodes one PERK_PLUGIN_*_METADATA env payload; an empty value
// means the field is omitted from the response.
func (h *pluginHelper) metadata(raw string) *sharedsql.StatementMetadata {
	if raw == "" {
		return nil
	}
	var metadata sharedsql.StatementMetadata
	if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
		os.Exit(2)
	}
	return &metadata
}

// capabilities builds the advertised driver capabilities from env.
func (h *pluginHelper) capabilities() database.Capabilities {
	caps := database.Capabilities{Name: h.name, Display: h.display}
	for _, prefix := range h.targets {
		if strings.TrimSpace(prefix) == "" {
			continue
		}
		caps.Targets = append(caps.Targets, database.TargetPattern{Prefix: prefix})
	}
	if h.rowWriter {
		caps.WriteCapabilities.RowWriter = true
	}
	if h.document {
		caps.WriteCapabilities.Document = &sharedsql.DocumentWriteCapability{
			Format: sharedsql.DocumentFormatMongoExtendedJSON,
			Text:   true,
		}
	}
	if h.queryLanguage != "" {
		var ql database.QueryLanguage
		if err := json.Unmarshal([]byte(h.queryLanguage), &ql); err != nil {
			os.Exit(2)
		}
		caps.QueryLanguage = &ql
	}
	if h.workspace != "" {
		var ws sharedsql.WorkspaceCapability
		if err := json.Unmarshal([]byte(h.workspace), &ws); err != nil {
			os.Exit(2)
		}
		caps.Workspace = &ws
	}
	if h.explain {
		caps.Explain = &sharedsql.ExplainCapability{Modes: []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}, {ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true}}}
	}
	return caps
}

// responseFrame builds one complete response frame.
func (h *pluginHelper) responseFrame(id uint64, result any, rpcErr *rpcError) []byte {
	frame := response{JSONRPC: "2.0", ID: id, Error: rpcErr}
	if rpcErr == nil {
		payload, err := json.Marshal(result)
		if err != nil {
			os.Exit(1)
		}
		frame.Result = payload
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		os.Exit(1)
	}
	return append(payload, '\n')
}

// respond writes one response frame.
func (h *pluginHelper) respond(id uint64, result any, rpcErr *rpcError) {
	_, _ = os.Stdout.Write(h.responseFrame(id, result, rpcErr))
}

// markerLine appends one event line to the marker file, flushing each
// write.
func (h *pluginHelper) markerLine(line string) {
	if h.marker == "" {
		return
	}
	file, err := os.OpenFile(h.marker, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString(line + "\n")
	_ = file.Close()
}

func envInt(name string, fallback int) int {
	value, err := strconv.Atoi(os.Getenv(name))
	if err != nil {
		return fallback
	}
	return value
}

func strPtr(value string) *string { return &value }
