// Package server implements the perk/v1 stdio JSON-RPC server.
// Based on github.com/l3aro/perk-workbench-plugin-sdk-go/server v0.1.1.
package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

const (
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
	Cancelled      = -32800
)

const (
	methodInitialize  = "perk/v1/initialize"
	methodBuildTarget = "perk/v1/build_target"
	methodOpen        = "perk/v1/open"
	methodClose       = "perk/v1/close"
	methodCancel      = "perk/v1/cancel"
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type cancelParams struct {
	ID uint64 `json:"id"`
}
type initializeParams struct {
	ProtocolVersion  int    `json:"protocol_version"`
	WorkbenchVersion string `json:"workbench_version"`
}
type openParams struct {
	Target string `json:"target"`
}
type sessionParams struct {
	SessionID uint64 `json:"session_id"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *errorObject    `json:"error,omitempty"`
}
type errorObject struct {
	Code    int               `json:"code"`
	Message string            `json:"message"`
	Data    map[string]string `json:"data,omitempty"`
}

type sink struct {
	mu   sync.Mutex
	out  io.Writer
	open bool
}

func (s *sink) send(value response) error {
	frame, err := json.Marshal(value)
	if err != nil {
		return err
	}
	frame = append(frame, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		return nil
	}
	if err := writeAll(s.out, frame); err != nil {
		s.open = false
		return err
	}
	return nil
}
func (s *sink) close() { s.mu.Lock(); s.open = false; s.mu.Unlock() }
func writeAll(out io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := out.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// Run serves one plugin over newline-delimited JSON-RPC on stdin/stdout.
// It returns nil on clean EOF and a terminal protocol or I/O error otherwise.
func Run(stdin io.Reader, stdout io.Writer, factory driver.Factory) error {
	if stdin == nil || stdout == nil || factory == nil {
		return errors.New("server: nil input, output, or factory")
	}
	caps := factory.Capabilities()
	if err := driver.ValidateCapabilities(caps); err != nil {
		return fmt.Errorf("invalid capabilities: %w", err)
	}
	state := &state{factory: factory, plugin: caps.Name, sessions: map[uint64]driver.SessionService{}, requests: map[uint64]context.CancelFunc{}, nextSession: 1}
	sink := &sink{out: stdout, open: true}
	reader := bufio.NewReaderSize(stdin, driver.MaxFrameBytes)
	var handlers sync.WaitGroup
	terminal := func() { state.cancelAll(); sink.close(); handlers.Wait(); state.closeSessions() }
	for {
		frame, err := readFrame(reader)
		if err != nil {
			terminal()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := state.dispatch(frame, sink, &handlers); err != nil {
			terminal()
			return err
		}
	}
}

func readFrame(reader *bufio.Reader) ([]byte, error) {
	frame, err := reader.ReadBytes('\n')
	if len(frame) > driver.MaxFrameBytes {
		return nil, fmt.Errorf("frame exceeds %d bytes", driver.MaxFrameBytes)
	}
	if err != nil {
		if errors.Is(err, io.EOF) && len(frame) == 0 {
			return nil, io.EOF
		}
		if errors.Is(err, io.EOF) {
			return nil, errors.New("terminal protocol error: unterminated frame")
		}
		return nil, err
	}
	if len(frame) == 0 || len(frame) > driver.MaxFrameBytes {
		return nil, fmt.Errorf("invalid frame size")
	}
	frame = frame[:len(frame)-1]
	if !utf8.Valid(frame) {
		return nil, errors.New("terminal protocol error: invalid UTF-8")
	}
	return frame, nil
}

type state struct {
	mu          sync.Mutex
	factory     driver.Factory
	plugin      string
	initialized bool
	sessions    map[uint64]driver.SessionService
	nextSession uint64
	requests    map[uint64]context.CancelFunc
}

func (s *state) dispatch(frame []byte, sink *sink, handlers *sync.WaitGroup) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(frame, &raw); err != nil {
		return fmt.Errorf("terminal protocol error: invalid JSON: %w", err)
	}
	if raw == nil || len(raw) == 0 {
		return errors.New("terminal protocol error: frame is not an object")
	}
	var msg request
	if err := json.Unmarshal(frame, &msg); err != nil {
		return errors.New("terminal protocol error: invalid JSON-RPC frame")
	}
	_, hasID := raw["id"]
	if !hasID {
		if msg.Method == methodCancel {
			s.cancel(raw["params"])
		}
		return nil
	}
	id, validID := parseID(raw["id"])
	if !validID {
		return s.respond(sink, nil, InvalidRequest, "invalid request: id must be an integer", msg.Method)
	}
	if msg.JSONRPC != "2.0" || msg.Method == "" {
		return s.respond(sink, &id, InvalidRequest, invalidRequestMessage(msg), msg.Method)
	}
	if msg.Method == methodCancel {
		return s.respond(sink, &id, InvalidRequest, "perk/v1/cancel is a notification", msg.Method)
	}
	s.mu.Lock()
	initialized := s.initialized
	s.mu.Unlock()
	if !initialized && msg.Method != methodInitialize {
		return s.respond(sink, &id, InvalidRequest, "request before initialization", msg.Method)
	}
	if msg.Method == methodInitialize {
		return s.initialize(msg.Params, id, sink)
	}
	if !s.supported(msg.Method) {
		return s.respond(sink, &id, MethodNotFound, "method not found: "+msg.Method, msg.Method)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.requests[id] = cancel
	s.mu.Unlock()
	handlers.Add(1)
	go func() { defer handlers.Done(); s.handle(ctx, id, msg.Method, msg.Params, sink) }()
	return nil
}
func invalidRequestMessage(msg request) string {
	if msg.JSONRPC != "2.0" {
		return "invalid request: jsonrpc must be \"2.0\""
	}
	return "invalid request: missing method"
}
func parseID(raw json.RawMessage) (uint64, bool) {
	var id uint64
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &id) != nil {
		return 0, false
	}
	var check any
	if json.Unmarshal(raw, &check) != nil {
		return 0, false
	}
	if _, ok := check.(float64); !ok {
		return 0, false
	}
	if id > 0 || string(raw) == "0" {
		return id, true
	}
	return 0, false
}
func (s *state) supported(method string) bool {
	switch method {
	case methodBuildTarget, methodOpen, methodClose, "perk/v1/execute", "perk/v1/execute_read_only", "perk/v1/validate", "perk/v1/list_schema", "perk/v1/table_info", "perk/v1/list_indexes", "perk/v1/create_index", "perk/v1/replace_index", "perk/v1/drop_index", "perk/v1/list_foreign_keys", "perk/v1/list_referencing_foreign_keys", "perk/v1/list_foreign_keys_all", "perk/v1/list_indexes_all", "perk/v1/create_foreign_key", "perk/v1/replace_foreign_key", "perk/v1/drop_foreign_key", "perk/v1/alter_column", "perk/v1/drop_column", "perk/v1/add_column", "perk/v1/browse_table":
		return true
	case "perk/v1/row_write":
		return s.hasCapability(func(c driver.Capabilities) bool { return c.WriteCapabilities.RowWriter })
	case "perk/v1/document_write":
		return s.hasCapability(func(c driver.Capabilities) bool { return c.WriteCapabilities.Document != nil })
	case "perk/v1/workspace_view":
		return s.hasCapability(func(c driver.Capabilities) bool { return c.Workspace != nil && len(c.Workspace.CustomViews) > 0 })
	case "perk/v1/explain_options", "perk/v1/explain_plan":
		return s.hasCapability(func(c driver.Capabilities) bool { return c.Explain != nil })
	case "perk/v1/requires_query_confirmation":
		return s.hasCapability(func(c driver.Capabilities) bool { return c.QueryConfirmation })
	default:
		return false
	}
}
func (s *state) hasCapability(test func(driver.Capabilities) bool) bool {
	return test(s.factory.Capabilities())
}
func (s *state) initialize(raw json.RawMessage, id uint64, sink *sink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.initialized {
		return s.respond(sink, &id, InvalidRequest, "initialize already called", methodInitialize)
	}
	var params initializeParams
	if err := decodeObject(raw, &params); err != nil {
		return s.respond(sink, &id, InvalidParams, "invalid params: initialize requires protocol_version and workbench_version", methodInitialize)
	}
	if params.ProtocolVersion != driver.ProtocolVersion {
		return s.respond(sink, &id, InvalidRequest, "unsupported protocol_version", methodInitialize)
	}
	s.initialized = true
	return sendResult(sink, id, map[string]any{"protocol_version": driver.ProtocolVersion, "capabilities": s.factory.Capabilities()})
}
func decodeObject(raw json.RawMessage, target any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return errors.New("missing params")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return errors.New("params must be an object")
	}
	return json.Unmarshal(raw, target)
}
func sendResult(sink *sink, id uint64, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return sink.send(response{JSONRPC: "2.0", ID: id, Result: raw})
}
func (s *state) respond(sink *sink, id *uint64, code int, message, method string) error {
	var wireID any
	if id != nil {
		wireID = *id
	}
	return sink.send(response{JSONRPC: "2.0", ID: wireID, Error: &errorObject{Code: code, Message: message, Data: s.errorData(driver.KindValidation, method, "", "")}})
}
func (s *state) errorData(kind driver.ErrorKind, method, hint, suggestion string) map[string]string {
	data := map[string]string{"kind": string(kind), "plugin": s.plugin, "method": method}
	if hint != "" {
		data["hint"] = hint
	}
	if suggestion != "" {
		data["suggested_statement"] = suggestion
	}
	return data
}

func (s *state) handle(ctx context.Context, id uint64, method string, raw json.RawMessage, sink *sink) {
	defer func() {
		s.mu.Lock()
		delete(s.requests, id)
		s.mu.Unlock()
	}()
	value, err := s.invoke(ctx, method, raw)
	if err != nil && ctx.Err() != nil {
		_ = sink.send(response{JSONRPC: "2.0", ID: id, Error: &errorObject{Code: Cancelled, Message: "request canceled", Data: s.errorData(driver.KindCancelled, method, "", "")}})
		return
	}
	if err != nil {
		op := driver.Normalize(err)
		if op.Kind == "" {
			op.Kind = driver.KindOperation
		}
		if op.Code == 0 {
			op.Code = InternalError
		}
		if op.Plugin == "" {
			op.Plugin = s.plugin
		}
		if op.Method == "" {
			op.Method = method
		}
		_ = sink.send(response{JSONRPC: "2.0", ID: id, Error: &errorObject{Code: op.Code, Message: op.Message, Data: s.errorData(op.Kind, op.Method, op.Hint, op.SuggestedStatement)}})
		return
	}
	_ = sendResult(sink, id, value)
}
func (s *state) invoke(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case methodBuildTarget:
		var p driver.FormValues
		if err := decodeObject(raw, &p); err != nil {
			return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: form values must be an object"}
		}
		return s.factory.BuildTarget(ctx, p)
	case methodOpen:
		var p openParams
		if err := decodeObject(raw, &p); err != nil {
			return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: target must be a string"}
		}
		opened, err := s.factory.Open(ctx, p.Target)
		if err != nil {
			return nil, err
		}
		if opened.Service == nil {
			return nil, errors.New("open returned nil service")
		}
		caps := s.factory.Capabilities()
		if err := validateService(caps, opened.Service); err != nil {
			return nil, err
		}
		s.mu.Lock()
		id := s.nextSession
		s.nextSession++
		s.sessions[id] = opened.Service
		s.mu.Unlock()
		return map[string]any{"session_id": id, "info": opened.Info}, nil
	case methodClose:
		var p sessionParams
		if err := decodeObject(raw, &p); err != nil {
			return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: session_id must be an integer"}
		}
		service, ok := s.removeSession(p.SessionID)
		if !ok {
			return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: unknown session_id"}
		}
		if err := service.Close(); err != nil {
			return nil, err
		}
		return nil, nil
	default:
		return s.invokeSession(ctx, method, raw)
	}
}
func validateService(c driver.Capabilities, service driver.SessionService) error {
	if c.WriteCapabilities.RowWriter {
		if _, ok := service.(driver.RowWriter); !ok {
			return errors.New("service must implement RowWrite when row_writer is true")
		}
	} else if _, ok := service.(driver.RowWriter); ok {
		return errors.New("service must not implement RowWrite without row_writer")
	}
	if c.WriteCapabilities.Document != nil {
		if _, ok := service.(driver.DocumentWriter); !ok {
			return errors.New("service must implement DocumentWrite when document is advertised")
		}
	} else if _, ok := service.(driver.DocumentWriter); ok {
		return errors.New("service must not implement DocumentWrite without document capability")
	}
	custom := c.Workspace != nil && len(c.Workspace.CustomViews) > 0
	_, hasView := service.(driver.WorkspaceViewProvider)
	if custom != hasView {
		return errors.New("service workspace view handler does not match capabilities")
	}
	_, hasExplain := service.(driver.ExplainProvider)
	if (c.Explain != nil) != hasExplain {
		return errors.New("service explain handler does not match capabilities")
	}
	_, hasConfirmation := service.(driver.QueryConfirmationProvider)
	if c.QueryConfirmation != hasConfirmation {
		return errors.New("service query confirmation handler does not match capabilities")
	}
	return nil
}
func (s *state) invokeSession(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p sessionParams
	if err := decodeObject(raw, &p); err != nil {
		return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: missing session_id"}
	}
	service, ok := s.session(p.SessionID)
	if !ok {
		return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: unknown session_id"}
	}
	rest, err := withoutSession(raw)
	if err != nil {
		return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: err.Error()}
	}
	switch method {
	case "perk/v1/execute":
		var v driver.StatementRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out driver.Result
			out, err = service.Execute(ctx, v)
			return out, err
		}
	case "perk/v1/execute_read_only":
		var v driver.StatementRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out driver.Result
			out, err = service.ExecuteReadOnly(ctx, v)
			return out, err
		}
	case "perk/v1/validate":
		var v driver.StatementRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			err = service.Validate(ctx, v)
			return nil, err
		}
	case "perk/v1/list_schema":
		var v driver.EmptyRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out []driver.SchemaObject
			out, err = service.ListSchema(ctx, v)
			return out, err
		}
	case "perk/v1/table_info":
		var v driver.TableRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out []driver.ColumnInfo
			out, err = service.TableInfo(ctx, v)
			return out, err
		}
	case "perk/v1/list_indexes":
		var v driver.TableRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out []driver.IndexInfo
			out, err = service.ListIndexes(ctx, v)
			return out, err
		}
	case "perk/v1/create_index":
		var v driver.IndexChangeRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			if err := validateIndexColumns(v.Change.Columns); err != nil {
				return nil, err
			}
			err = service.CreateIndex(ctx, v)
			return nil, err
		}
	case "perk/v1/replace_index":
		var v driver.ReplaceIndexRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			if err := validateIndexColumns(v.Change.Columns); err != nil {
				return nil, err
			}
			err = service.ReplaceIndex(ctx, v)
			return nil, err
		}
	case "perk/v1/drop_index":
		var v driver.DropRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			err = service.DropIndex(ctx, v)
			return nil, err
		}
	case "perk/v1/list_foreign_keys":
		var v driver.TableRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out []driver.ForeignKeyInfo
			out, err = service.ListForeignKeys(ctx, v)
			return out, err
		}
	case "perk/v1/list_referencing_foreign_keys":
		var v driver.TableRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out []driver.ReferencingForeignKeyInfo
			out, err = service.ListReferencingForeignKeys(ctx, v)
			return out, err
		}
	case "perk/v1/list_foreign_keys_all":
		var v driver.EmptyRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out map[string][]driver.ForeignKeyInfo
			out, err = service.ListForeignKeysAll(ctx, v)
			return out, err
		}
	case "perk/v1/list_indexes_all":
		var v driver.EmptyRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out map[string][]driver.IndexInfo
			out, err = service.ListIndexesAll(ctx, v)
			return out, err
		}
	case "perk/v1/create_foreign_key":
		var v driver.ForeignKeyChangeRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			if err := validateForeignKeyColumns(v.Change); err != nil {
				return nil, err
			}
			err = service.CreateForeignKey(ctx, v)
			return nil, err
		}
	case "perk/v1/replace_foreign_key":
		var v driver.ReplaceForeignKeyRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			if err := validateForeignKeyColumns(v.Change); err != nil {
				return nil, err
			}
			err = service.ReplaceForeignKey(ctx, v)
			return nil, err
		}
	case "perk/v1/drop_foreign_key":
		var v driver.DropRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			err = service.DropForeignKey(ctx, v)
			return nil, err
		}
	case "perk/v1/alter_column":
		var v driver.ColumnChangeRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			err = service.AlterColumn(ctx, v)
			return nil, err
		}
	case "perk/v1/drop_column":
		var v driver.DropRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			err = service.DropColumn(ctx, v)
			return nil, err
		}
	case "perk/v1/add_column":
		var v driver.AddColumnRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			err = service.AddColumn(ctx, v)
			return nil, err
		}
	case "perk/v1/browse_table":
		var v driver.BrowseTableRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			var out driver.Result
			out, err = service.BrowseTable(ctx, v)
			return out, err
		}
	case "perk/v1/row_write":
		var envelope struct {
			Request driver.RowWriteRequest `json:"request"`
		}
		err = json.Unmarshal(raw, &envelope)
		if err == nil {
			out, ok := service.(driver.RowWriter)
			if !ok {
				return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: not advertised by write_capabilities"}
			}
			return out.RowWrite(ctx, envelope.Request)
		}
	case "perk/v1/document_write":
		var envelope struct {
			Request driver.DocumentWriteRequest `json:"request"`
		}
		err = json.Unmarshal(raw, &envelope)
		if err == nil {
			out, ok := service.(driver.DocumentWriter)
			if !ok {
				return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: not advertised by write_capabilities"}
			}
			return out.DocumentWrite(ctx, envelope.Request)
		}
	case "perk/v1/workspace_view":
		var v driver.WorkspaceViewRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			out, ok := service.(driver.WorkspaceViewProvider)
			if !ok {
				return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: workspace view not advertised"}
			}
			return out.WorkspaceView(ctx, v)
		}
	case "perk/v1/explain_options":
		var v struct {
			Statement string `json:"statement"`
		}
		err = json.Unmarshal(rest, &v)
		if err == nil {
			out, ok := service.(driver.ExplainProvider)
			if !ok {
				return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: explain not advertised"}
			}
			return out.ExplainOptions(ctx, v.Statement)
		}
	case "perk/v1/explain_plan":
		var v driver.ExplainRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			out, ok := service.(driver.ExplainProvider)
			if !ok {
				return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: explain not advertised"}
			}
			return out.Explain(ctx, v)
		}
	case "perk/v1/requires_query_confirmation":
		var v driver.StatementRequest
		err = json.Unmarshal(rest, &v)
		if err == nil {
			out, ok := service.(driver.QueryConfirmationProvider)
			if !ok {
				return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: query confirmation not advertised"}
			}
			return out.RequiresQueryConfirmation(ctx, v)
		}
	default:
		return nil, &driver.OperationError{Code: MethodNotFound, Kind: driver.KindUnsupported, Message: "method not found: " + method}
	}
	return nil, &driver.OperationError{Code: InvalidParams, Kind: driver.KindValidation, Message: "invalid params: " + err.Error()}
}
func validateIndexColumns(columns []string) error {
	seen := make(map[string]bool, len(columns))
	for _, column := range columns {
		if seen[column] {
			return &driver.OperationError{
				Code:    InvalidParams,
				Kind:    driver.KindValidation,
				Message: fmt.Sprintf("index column %q is repeated", column),
			}
		}
		seen[column] = true
	}
	return nil
}

func validateForeignKeyColumns(change driver.ForeignKeyChange) error {
	if len(change.Columns) != len(change.ReferenceColumns) {
		return &driver.OperationError{
			Code:    InvalidParams,
			Kind:    driver.KindValidation,
			Message: "foreign-key and referenced column counts must match",
		}
	}
	return nil
}

func withoutSession(raw json.RawMessage) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, errors.New("params must be an object")
	}
	delete(object, "session_id")
	return json.Marshal(object)
}
func (s *state) session(id uint64) (driver.SessionService, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	service, ok := s.sessions[id]
	return service, ok
}
func (s *state) removeSession(id uint64) (driver.SessionService, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	service, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	return service, ok
}
func (s *state) cancel(raw json.RawMessage) {
	var p cancelParams
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	s.mu.Lock()
	cancel := s.requests[p.ID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
func (s *state) cancelAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cancel := range s.requests {
		cancel()
	}
}
func (s *state) closeSessions() {
	s.mu.Lock()
	sessions := make([]driver.SessionService, 0, len(s.sessions))
	for _, service := range s.sessions {
		sessions = append(sessions, service)
	}
	s.sessions = map[uint64]driver.SessionService{}
	s.mu.Unlock()
	for _, service := range sessions {
		_ = service.Close()
	}
}

var _ = strings.TrimSpace
