package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/database"
	"github.com/l3aro/perk-workbench/internal/workbench/connection"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type ternConnectionRequestMsg struct {
	session uint64
	ctx     context.Context
	request ternview.ConnectionRequest
}
type ternConnectionTestResult struct {
	session, requestID uint64
	target             string
	err                error
}

func runtimeSendConnection(runtime *TernRuntime, s *ternSessionState, ctx context.Context, request ternview.ConnectionRequest) {
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return
	}
	runtime.program.Send(ternConnectionRequestMsg{session: s.id, ctx: ctx, request: request})
}

func (m Model) ternConnectionSnapshot() *ternview.ConnectionSnapshot {
	s := m.ternActive
	if s == nil {
		return nil
	}
	out := &ternview.ConnectionSnapshot{Open: s.connectionOpen, Connected: m.Database != nil, Locked: m.noQuit, Busy: s.connectionBusy, Accepted: s.connectionAccepted, Message: s.connectionMessage, Confirm: s.connectionConfirm, RequestID: s.connectionRequestID, Selected: -1}
	if !s.connectionOpen && s.databaseSwitchRequestID != 0 {
		out.Busy = s.databaseSwitchPending
		out.Accepted = s.databaseSwitchAccepted
		out.Message = s.databaseSwitchMessage
		out.RequestID = s.databaseSwitchRequestID
	}
	v := m.connection.component.Form.Values
	for i, p := range m.connection.component.Profiles {
		secrets := append(targetPasswords(p.Target), p.Pass, profile.ResolveSecretRef(p.Pass))
		if spec, ok := database.ByPlugin(p.Plugin); ok && spec.Form != nil {
			for _, field := range spec.Form.Fields {
				if field.Kind == database.FormPassword {
					value := p.Extras[field.Key]
					secrets = append(secrets, value, profile.ResolveSecretRef(value))
				}
			}
		}
		out.Profiles = append(out.Profiles, ternview.ConnectionProfile{ID: p.ID, Name: safeText(redactCredentials(p.Name, secrets)), Driver: string(p.Driver)})
		if p.ID == v.ID {
			out.Selected = i
		}
	}
	plugins := database.FormPlugins()
	plugin := ternview.ConnectionField{Key: "plugin", Label: "Plugin", Value: v.Plugin}
	for _, spec := range plugins {
		plugin.Options = append(plugin.Options, spec.PluginID)
	}
	out.Fields = append(out.Fields, plugin, ternview.ConnectionField{Key: "name", Label: "Name", Value: v.Name})
	if spec, ok := database.ByPlugin(v.Plugin); ok && spec.Form != nil {
		for _, f := range spec.Form.Fields {
			placeholder := f.Placeholder
			if placeholder == "" && f.Default != "" {
				placeholder = f.Default
			}
			field := ternview.ConnectionField{Key: f.Key, Label: f.Title, Placeholder: placeholder, Secret: f.Kind == database.FormPassword, Picker: v.Driver == connection.DriverSQLite && f.Key == "target"}
			value := nativeConnectionValue(v, f.Key)
			if (f.Key == "target" || f.Key == "database") && (len(targetPasswords(value)) > 0 || v.Undecryptable["target"] != "") {
				field.Secret = true
			}
			if v.Undecryptable[f.Key] != "" {
				field.Secret = true
			}
			for _, option := range f.Options {
				field.Options = append(field.Options, option.Label)
				if option.Value == value {
					value = option.Label
				}
			}
			if !field.Secret {
				field.Value = value
			}
			out.Fields = append(out.Fields, field)
		}
	}
	readOnly := "No"
	if v.ReadOnly || m.readOnlyForced {
		readOnly = "Yes"
	}
	out.Fields = append(out.Fields, ternview.ConnectionField{Key: "read_only", Label: "Read only", Value: readOnly, Options: []string{"No", "Yes"}, ReadOnly: m.readOnlyForced})
	return out
}

func nativeConnectionValue(v *connection.FormValues, key string) string {
	switch key {
	case "host":
		return v.Host
	case "port":
		return v.Port
	case "username":
		return v.User
	case "password":
		return v.Pass
	case "target", "database":
		return v.Target
	case "tls":
		if v.Driver == connection.DriverMySQL {
			return string(v.MySQLTLS)
		}
		return string(v.PostgreSQLTLS)
	default:
		return v.Extras[key]
	}
}

func (m *Model) ternApplyConnectionValues(values map[string]string) {
	v := m.connection.component.Form.Values
	plugin := ""
	if id, ok := values["plugin"]; ok && id != v.Plugin {
		if spec, found := database.ByPlugin(id); found && spec.Form != nil {
			plugin = id
		}
	}
	if value, ok := values["name"]; ok {
		v.Name = value
	}
	if value, ok := values["read_only"]; ok {
		v.ReadOnly = value == "Yes" || m.readOnlyForced
	}
	spec, ok := database.ByPlugin(v.Plugin)
	if !ok || spec.Form == nil {
		if plugin != "" {
			m.connection.component.Form.SelectPlugin(plugin)
		}
		return
	}
	for _, field := range spec.Form.Fields {
		value, present := values[field.Key]
		if !present {
			continue
		}
		for _, option := range field.Options {
			if option.Label == value {
				value = option.Value
				break
			}
		}
		switch field.Key {
		case "host":
			v.Host = value
		case "port":
			v.Port = value
		case "username":
			v.User = value
		case "password":
			v.Pass = value
		case "target", "database":
			v.Target = value
		case "tls":
			if v.Driver == connection.DriverMySQL {
				v.MySQLTLS = connection.MySQLTLS(value)
			} else {
				v.PostgreSQLTLS = connection.PostgreSQLTLS(value)
			}
		default:
			if v.Extras == nil {
				v.Extras = make(map[string]string)
			}
			v.Extras[field.Key] = value
		}
	}
	if plugin != "" {
		m.connection.component.Form.SelectPlugin(plugin)
	}
}

func (m Model) nativeConnectionConflict() bool {
	form := m.connection.component.Form
	candidate := form.Profile()
	for _, saved := range m.connection.component.Profiles {
		if saved.ID != form.Values.ID && connection.Same(saved, candidate) {
			return true
		}
	}
	return false
}

func (m Model) nativeConnectionInsecureRemote() bool {
	v := m.connection.component.Form.Values
	if strings.TrimSpace(v.Extras[connection.FieldSSHHost]) != "" {
		// The SSH tunnel already encrypts the transport to the server.
		return false
	}
	switch v.Driver {
	case connection.DriverMySQL:
		if v.MySQLTLS == connection.MySQLTLSVerify || v.MySQLTLS == connection.MySQLTLSSkipVerify {
			return false
		}
	case connection.DriverPostgreSQL:
		if v.PostgreSQLTLS == connection.PostgreSQLTLSVerifyFull || v.PostgreSQLTLS == connection.PostgreSQLTLSEncrypt {
			return false
		}
	default:
		return false
	}
	host := strings.TrimSpace(m.connection.component.Form.HostValue())
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

func ternConnectionHash(request ternview.ConnectionRequest) [32]byte {
	if request.Action == "connect-profile" {
		request.Values = nil
	}
	data, _ := json.Marshal(struct {
		Action, ProfileID string
		Values            map[string]string
	}{request.Action, request.ProfileID, request.Values})
	return sha256.Sum256(data)
}

func (m Model) ternConnectionRequest(message ternConnectionRequestMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || s.id != message.session || message.ctx.Err() != nil || message.request.RequestID <= s.connectionRequestID {
		return m, nil
	}
	r := message.request
	if r.Action == "switch-database" {
		if s.connectionBusy || s.databaseSwitchPending {
			return m, nil
		}
		s.connectionRequestID = r.RequestID
		return m.ternDatabaseSwitchRequest(message, r)
	}
	if s.databaseSwitchPending {
		return m, nil
	}
	if s.connectionBusy && r.Action != "close" && r.Action != "cancel" {
		return m, nil
	}
	s.connectionRequestID = r.RequestID
	if r.Action != "connect" && r.Action != "connect-profile" && r.Action != "delete" && r.Action != "test" {
		s.connectionConfirm = ""
	}
	s.connectionMessage = ""
	s.connectionAccepted = true
	switch r.Action {
	case "open":
		s.connectionOpen = true
		s.databaseSwitchRequestID = 0
		s.databaseSwitchPending = false
		s.databaseSwitchAccepted = false
		s.databaseSwitchMessage = ""
	case "close", "cancel":
		if s.connectionCancel != nil {
			s.connectionCancel()
			s.connectionCancel = nil
			s.connectionBusy = false
			if m.reconnectPending || m.State == stateOpening {
				m.openTag++
				m.ReadOnly = s.connectionPreviousReadOnly
				m.connectionPlugin = s.connectionPreviousPlugin
				m.reconnectPending = false
				if m.Database == nil {
					m.State = stateConnection
				}
			}
		}
		if m.Database != nil {
			s.connectionOpen = false
		}
	case "new":
		m.connection.component.Form = connection.NewForm()
		m.connection.component.Form.Values.ReadOnly = m.readOnlyForced || appConfig.ReadOnly
	case "select":
		for _, p := range m.connection.component.Profiles {
			if p.ID == r.ProfileID {
				m.connection.component.LoadValues(p)
				break
			}
		}
	case "change":
		m.ternApplyConnectionValues(r.Values)
	case "delete", "connect", "connect-profile":
		if r.Action == "connect-profile" {
			found := false
			for _, p := range m.connection.component.Profiles {
				if p.ID == r.ProfileID {
					m.connection.component.LoadValues(p)
					found = true
					break
				}
			}
			if !found {
				s.connectionAccepted = false
				s.connectionMessage = "Connection profile not found"
				s.connectionConfirm = ""
				return m, nil
			}
		}
		if r.Action == "connect" {
			m.ternApplyConnectionValues(r.Values)
		}
		if r.Action == "connect" || r.Action == "connect-profile" {
			if err := m.connection.component.Form.Validate(); err != nil {
				s.connectionAccepted = false
				s.connectionMessage = safeText(err.Error())
				if r.Action == "connect-profile" {
					s.connectionConfirm = ""
				}
				return m, nil
			}
			if m.nativeConnectionConflict() {
				s.connectionAccepted = false
				s.connectionMessage = "Another connection profile already uses this name or target"
				if r.Action == "connect-profile" {
					s.connectionConfirm = ""
				}
				return m, nil
			}
		}
		hash := ternConnectionHash(r)
		if !r.Confirmed || s.connectionConfirm == "" || s.connectionConfirmHash != hash {
			s.connectionConfirmHash = hash
			if r.Action == "delete" {
				s.connectionConfirm = "Delete this connection profile?"
			} else if m.nativeConnectionInsecureRemote() {
				s.connectionConfirm = "This remote connection does not use TLS. Credentials and data may be exposed. Connect anyway?"
			} else {
				s.connectionConfirm = "Connect using these settings?"
			}
			return m, nil
		}
		s.connectionConfirm = ""
		if r.Action == "delete" {
			previous := m.connection.component.Profiles
			profiles := make([]profile.Profile, 0, len(previous))
			found := false
			for _, p := range previous {
				if p.ID == r.ProfileID {
					found = true
				} else {
					profiles = append(profiles, p)
				}
			}
			if !found {
				s.connectionAccepted = false
				s.connectionMessage = "Connection profile not found"
				return m, nil
			}
			m.connection.component.SetProfiles(profiles)
			if err := m.connection.component.Save(); err != nil {
				m.connection.component.SetProfiles(previous)
				s.connectionAccepted = false
				s.connectionMessage = safeText(err.Error())
			} else if m.connection.component.Form.Values.ID == r.ProfileID {
				m.connection.component.Form = connection.NewForm()
			}
			return m, nil
		}
		s.connectionPreviousReadOnly = m.ReadOnly
		s.connectionPreviousPlugin = m.connectionPlugin
		s.connectionNextReadOnly = m.readOnlyForced || m.connection.component.Form.Values.ReadOnly
		m.connectionPlugin = m.connection.component.Form.Values.Plugin
		target := m.connection.component.ConnectionTarget()
		plan, planErr := m.tunnelPlanForForm()
		if planErr != nil {
			s.connectionAccepted = false
			s.connectionMessage = safeText(planErr.Error())
			return m, nil
		}
		m.openTag++
		if m.Database != nil {
			m.reconnectPending = true
		} else {
			m.BeginOpening(target, "opening connection")
			m.connection.component.Form.Focus = connectionFocusForm
		}
		s.connectionBusy = true
		ctx, cancel := context.WithCancel(message.ctx)
		s.connectionCancel = cancel
		tag, pluginID, reconnect := m.openTag, m.connectionPlugin, m.Database != nil
		runtime := m.ternRuntime
		openDatabase := m.openDatabase
		return m, func() tea.Msg {
			if !runtime.beginConnectionOpen() {
				return databaseOpenedMsg{pluginID: pluginID, requested: target, err: context.Canceled, reconnect: reconnect, openTag: tag}
			}
			defer runtime.openWorkers.Done()
			opened, tunnel, err := openWithTunnelPlan(ctx, openDatabase, pluginID, target, plan)
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			var pending *ternPendingOpen
			if err == nil && opened.Service != nil {
				pending = runtime.retainConnectionOpen(opened.Service)
				if pending == nil {
					err = context.Canceled
				}
			}
			if err != nil {
				if opened.Service != nil {
					_ = opened.Service.Close()
					opened.Service = nil
				}
				if tunnel != nil {
					tunnel.Close()
					tunnel = nil
				}
			}
			return databaseOpenedMsg{pluginID: pluginID, requested: target, target: opened.Target, service: opened.Service, info: opened.Info, objects: opened.Objects, queryLanguage: opened.QueryLanguage, workspace: opened.Workspace, err: err, reconnect: reconnect, openTag: tag, nativeOpen: pending, tunnel: tunnel}
		}
	case "save", "test":
		m.ternApplyConnectionValues(r.Values)
		if err := m.connection.component.Form.Validate(); err != nil {
			s.connectionAccepted = false
			s.connectionMessage = safeText(err.Error())
			return m, nil
		}
		if m.nativeConnectionConflict() {
			s.connectionAccepted = false
			s.connectionMessage = "Another connection profile already uses this name or target"
			return m, nil
		}
		if r.Action == "test" && m.nativeConnectionInsecureRemote() {
			hash := ternConnectionHash(r)
			if !r.Confirmed || s.connectionConfirm == "" || s.connectionConfirmHash != hash {
				s.connectionConfirmHash = hash
				s.connectionConfirm = "This remote connection does not use TLS. Credentials and data may be exposed. Test anyway?"
				return m, nil
			}
		}
		s.connectionConfirm = ""
		target := m.connection.component.ConnectionTarget()
		if r.Action == "save" {
			if _, err := m.connection.component.RecordDistinct(target, m.readOnlyForced || m.connection.component.Form.Values.ReadOnly); err != nil {
				s.connectionAccepted = false
				s.connectionMessage = safeText(err.Error())
			} else {
				s.connectionMessage = "Connection profile saved"
			}
			return m, nil
		}
		plan, planErr := m.tunnelPlanForForm()
		if planErr != nil {
			s.connectionAccepted = false
			s.connectionMessage = safeText(planErr.Error())
			return m, nil
		}
		ctx, cancel := context.WithTimeout(message.ctx, 5*time.Second)
		s.connectionCancel = cancel
		s.connectionBusy = true
		session, id, plugin := s.id, r.RequestID, m.connection.component.Form.Values.Plugin
		runtime := m.ternRuntime
		openDatabase := m.openDatabase
		return m, func() tea.Msg {
			defer cancel()
			if !runtime.beginConnectionOpen() {
				return ternConnectionTestResult{session: session, requestID: id, target: target, err: context.Canceled}
			}
			defer runtime.openWorkers.Done()
			opened, tunnel, err := openWithTunnelPlan(ctx, openDatabase, plugin, target, plan)
			if tunnel != nil {
				tunnel.Close()
			}
			if opened.Service != nil {
				err = errors.Join(err, opened.Service.Close())
			}
			if ctx.Err() != nil {
				err = errors.Join(err, ctx.Err())
			}
			return ternConnectionTestResult{session: session, requestID: id, target: target, err: err}
		}
	}
	return m, nil
}

func (m Model) postgresDatabaseListed(name string) bool {
	if name == "" || !strings.EqualFold(m.databaseInfo.Product, "PostgreSQL") {
		return false
	}
	for _, object := range m.schema.component.Objects {
		if strings.EqualFold(object.Type, "database") && object.Name == name && (object.Database == "" || object.Database == name) {
			return true
		}
	}
	return false
}

func (m Model) ternDatabaseSwitchBlocked() string {
	if m.Running() {
		return "Cannot switch databases while a query is running"
	}
	if m.formActive() {
		return "Finish or cancel the open form before switching databases"
	}
	if m.browse.component.Loading || m.browse.component.Pending {
		return "Wait for the current browse operation before switching databases"
	}
	if m.browse.component.CellEditor != nil || m.browse.component.DocumentEditor != nil {
		return "Finish or cancel the open editor before switching databases"
	}
	if m.chat.writeConfirmation != nil || m.chat.writePending != nil {
		return "Resolve the assistant write before switching databases"
	}
	if m.workspace.loading {
		return "Wait for the current workspace operation before switching databases"
	}
	if run := m.chat.component.Runs[m.chat.component.ActiveID]; run != nil && run.Loading {
		return "Wait for the assistant before switching databases"
	}
	return ""
}

func (m Model) ternDatabaseSwitchRequest(message ternConnectionRequestMsg, r ternview.ConnectionRequest) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil {
		return m, nil
	}
	requestID := r.RequestID
	fail := func(reason string) (tea.Model, tea.Cmd) {
		s.databaseSwitchRequestID = requestID
		s.databaseSwitchPending = false
		s.databaseSwitchAccepted = false
		s.databaseSwitchMessage = safeText(reason)
		s.databaseSwitchCancel = nil
		return m, nil
	}
	if s.connectionOpen {
		return m, nil
	}
	if s.connectionBusy || m.reconnectPending {
		return fail("A connection change is already in progress")
	}
	if m.Database == nil || m.State != stateReady {
		return fail("Database session is not ready")
	}
	if !strings.EqualFold(m.databaseInfo.Product, "PostgreSQL") {
		return fail("Only PostgreSQL supports database switching")
	}
	name := r.Values["database"]
	if name == "" {
		return fail("Database name is required")
	}
	if !m.postgresDatabaseListed(name) {
		return fail("Database is not available: " + name)
	}
	if m.databaseRootConnected(name) {
		return fail("Already connected to database " + name)
	}
	if reason := m.ternDatabaseSwitchBlocked(); reason != "" {
		return fail(reason)
	}
	if s.pending != nil {
		return fail("Wait for the current database operation before switching databases")
	}
	target := m.postgresTargetFor(name)
	if target == "" || m.openDatabase == nil || m.ternRuntime == nil {
		return fail("Cannot switch databases for this connection")
	}
	s.databaseSwitchRequestID = requestID
	s.databaseSwitchPending = true
	s.databaseSwitchAccepted = true
	s.databaseSwitchMessage = ""
	s.databaseSwitchSucceeded = false
	m.openTag++
	tag := m.openTag
	pluginID := m.connectionPlugin
	ctx, cancel := context.WithCancel(message.ctx)
	s.databaseSwitchCancel = cancel
	runtime := m.ternRuntime
	openDatabase := m.openDatabase
	return m, func() tea.Msg {
		if !runtime.beginConnectionOpen() {
			cancel()
			return databaseOpenedMsg{pluginID: pluginID, requested: target, err: context.Canceled, reconnect: true, openTag: tag}
		}
		defer runtime.openWorkers.Done()
		opened, err := openDatabase(ctx, pluginID, target)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		var pending *ternPendingOpen
		if err == nil && opened.Service != nil {
			pending = runtime.retainConnectionOpen(opened.Service)
			if pending == nil {
				err = context.Canceled
			}
		}
		if err != nil && opened.Service != nil {
			_ = opened.Service.Close()
			opened.Service = nil
		}
		cancel()
		return databaseOpenedMsg{
			pluginID:      pluginID,
			requested:     target,
			target:        opened.Target,
			service:       opened.Service,
			info:          opened.Info,
			objects:       opened.Objects,
			queryLanguage: opened.QueryLanguage,
			workspace:     opened.Workspace,
			reconnect:     true,
			openTag:       tag,
			err:           err,
			nativeOpen:    pending,
		}
	}
}

func (m Model) ternConnectionTestFinished(result ternConnectionTestResult) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || s.id != result.session || s.connectionRequestID != result.requestID || !s.connectionBusy {
		return m, nil
	}
	s.connectionBusy = false
	s.connectionCancel = nil
	if result.err != nil {
		s.connectionAccepted = false
		s.connectionMessage = safeText(redactCredentials(result.err.Error(), m.connectionSecrets(result.target)))
		return m, nil
	}
	if _, err := m.connection.component.RecordDistinct(result.target, m.readOnlyForced || m.connection.component.Form.Values.ReadOnly); err != nil {
		s.connectionAccepted = false
		s.connectionMessage = safeText(err.Error())
	} else {
		s.connectionMessage = "Connection test succeeded"
	}
	return m, nil
}
