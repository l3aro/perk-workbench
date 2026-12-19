package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

// nativePluginState is the native plugin manager's session-owned state:
// the open flag, the single in-flight operation, the preview shown for
// approval, and the confirmation gate for operations that execute or
// destroy something. The loader and config stay authoritative; this only
// tracks the view and the async operation identity.
type nativePluginState struct {
	open, busy, cancellable bool
	requestID, operation    uint64
	message                 string
	confirm                 string
	confirmHash             [32]byte
	preview                 *pluginAddPreview
	cancel                  context.CancelFunc
}

type ternPluginRequestMsg struct {
	session uint64
	ctx     context.Context
	request ternview.PluginRequest
}

// ternPluginResultMsg delivers one async plugin operation's outcome. The
// operation identity drops results that a newer request or a newer
// session superseded.
type ternPluginResultMsg struct {
	session, operation, requestID uint64
	result                        any
}

func runtimeSendPlugin(runtime *TernRuntime, s *ternSessionState, ctx context.Context, request ternview.PluginRequest) {
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return
	}
	runtime.deliver(ternPluginRequestMsg{session: s.id, ctx: ctx, request: request})
}

// ternPluginSnapshot renders the authoritative, redacted manager state.
func (m Model) ternPluginSnapshot() *ternview.PluginSnapshot {
	s := m.ternActive
	if s == nil {
		return nil
	}
	p := &s.plugins
	out := &ternview.PluginSnapshot{
		Open:        p.open,
		Busy:        p.busy,
		Cancellable: p.cancellable,
		Message:     m.nativePluginSafeText(p.message),
		Confirm:     m.nativePluginSafeText(p.confirm),
		RequestID:   p.requestID,
	}
	if p.preview != nil {
		out.Preview = &ternview.PluginPreview{
			Entry:   p.preview.Entry,
			Details: m.nativePluginSafeText(nativePluginPreviewDetails(p.preview)),
		}
	}
	for _, status := range m.pluginStatuses() {
		out.Entries = append(out.Entries, ternview.PluginEntry{
			ID:         status.Entry,
			Label:      m.nativePluginSafeText(pluginStatusLabel(status)),
			Details:    m.nativePluginSafeText(pluginStatusDetails(status)),
			CanRestart: m.pluginControl != nil,
			CanRemove:  true,
		})
	}
	return out
}

func nativePluginPreviewDetails(preview *pluginAddPreview) string {
	targets := "none"
	if len(preview.Targets) > 0 {
		targets = strings.Join(preview.Targets, ",")
	}
	return fmt.Sprintf("Path: %s\nName: %s\nDisplay: %s\nTargets: %s\nQuery language: %s\nWrites: %s\nSHA-256: %s",
		preview.Path, preview.Name, preview.Display, targets, preview.Language, preview.Writes, preview.SHA256)
}

func (m Model) nativePluginSafeText(text string) string {
	return safeText(scrubPluginTarget(redactCredentials(text, m.connectionSecrets(m.connectionTarget)), m.connectionTarget))
}

// ternPluginHash binds one confirmation to the exact action and target,
// so a queued or mutated request can never ride an earlier approval.
func ternPluginHash(action, id, value string) [32]byte {
	data, _ := json.Marshal(struct{ Action, ID, Value string }{action, id, value})
	return sha256.Sum256(data)
}

func (m Model) ternPluginRequest(message ternPluginRequestMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || s.id != message.session || message.ctx.Err() != nil || s.ctx.Err() != nil ||
		message.request.RequestID <= s.plugins.requestID {
		return m, nil
	}
	p, r := &s.plugins, message.request
	if p.busy && r.Action != "cancel" && r.Action != "close" {
		return m, nil
	}
	p.requestID = r.RequestID
	p.message = ""
	switch r.Action {
	case "open":
		p.confirm = ""
		p.open = true
	case "close":
		if p.cancel != nil {
			p.cancel()
			p.cancel = nil
		}
		p.open, p.busy, p.cancellable = false, false, false
		p.preview, p.confirm = nil, ""
	case "cancel":
		if p.cancel != nil {
			p.cancel()
		}
	case "refresh":
		p.confirm = ""
	case "cancel-confirm":
		p.confirm = ""
		p.confirmHash = [32]byte{}
	case "preview", "approve", "remove", "restart":
		hash := ternPluginHash(r.Action, r.ID, r.Value)
		confirmed := r.Confirmed && p.confirm != "" && p.confirmHash == hash
		p.confirm = ""
		if !confirmed {
			p.confirmHash = hash
			p.confirm = m.nativePluginConfirm(s, r)
			return m, nil
		}
		return m.nativePluginExecute(s, r)
	}
	return m, nil
}

// nativePluginConfirm is the explicit warning shown before an operation
// that executes the untrusted executable or destroys configuration.
func (m Model) nativePluginConfirm(s *ternSessionState, r ternview.PluginRequest) string {
	switch r.Action {
	case "preview":
		return "Inspect " + strings.TrimSpace(r.Value) + "? This runs the executable. Only continue for plugins you trust."
	case "approve":
		if p := s.plugins.preview; p != nil {
			return "Enable " + p.Entry + "? The executable is inspected again before the plugin is pinned and saved."
		}
		return "Enable this plugin?"
	case "remove":
		return "Remove plugin " + r.ID + "? The change takes effect on the next start."
	case "restart":
		return "Restart plugin " + r.ID + "? A connection it backs is reconnected."
	}
	return ""
}

func (m Model) nativePluginExecute(s *ternSessionState, r ternview.PluginRequest) (tea.Model, tea.Cmd) {
	p := &s.plugins
	switch r.Action {
	case "preview":
		entry := strings.TrimSpace(r.Value)
		if entry == "" {
			p.message = "Enter a plugin executable"
			return m, nil
		}
		ctx, cancel := context.WithCancel(m.appContext)
		p.cancel, p.busy, p.cancellable = cancel, true, true
		p.preview = nil
		p.operation++
		op, requestID := p.operation, r.RequestID
		run := m.pluginPreviewCmdContext(ctx, entry)
		runtime := m.ternRuntime
		go func() {
			runtime.deliver(ternPluginResultMsg{session: s.id, operation: op, requestID: requestID, result: run()})
		}()
	case "approve":
		preview := p.preview
		if preview == nil || preview.Entry != r.ID {
			p.message = "Preview changed; inspect the executable again"
			return m, nil
		}
		ctx, cancel := context.WithCancel(m.appContext)
		p.cancel, p.busy, p.cancellable = cancel, true, true
		p.operation++
		op, requestID := p.operation, r.RequestID
		run := m.pluginApproveCmdContext(ctx, preview.Entry, preview.SHA256)
		runtime := m.ternRuntime
		go func() {
			runtime.deliver(ternPluginResultMsg{session: s.id, operation: op, requestID: requestID, result: run()})
		}()
	case "remove":
		if _, _, _, err := RemovePlugin(m.configPath, r.ID); err != nil {
			p.message = err.Error()
			return m, nil
		}
		p.open, p.preview = false, nil
		m.setStatus("plugin removed; restart required")
	case "restart":
		if m.pluginControl == nil {
			p.message = "plugin live control unavailable"
			return m, nil
		}
		reconnect, target := false, ""
		if m.Database != nil && m.connectionTarget != "" {
			if entry, ok := m.pluginControl.EntryForService(m.Database); ok && entry == r.ID {
				reconnect, target = true, m.connectionTarget
			}
		}
		p.busy = true
		p.operation++
		op, requestID := p.operation, r.RequestID
		run := m.pluginRestartCmd(r.ID, m.connectionPlugin, m.Database, target, reconnect)
		runtime := m.ternRuntime
		go func() {
			runtime.deliver(ternPluginResultMsg{session: s.id, operation: op, requestID: requestID, result: run()})
		}()
	}
	return m, nil
}

func (m Model) ternPluginFinished(msg ternPluginResultMsg) (tea.Model, tea.Cmd) {
	if result, ok := msg.result.(pluginApproveMsg); ok && result.err == nil {
		// An approved save changes configuration even if the native session
		// ended while the inspect ran.
		appConfig.Plugins = result.plugins
		if raw, err := readConfigRaw(m.configPath); err == nil && raw != nil {
			if plugins, err := pluginDescriptors(raw, m.configPath); err == nil {
				appConfig.Plugins = plugins
			}
		}
	}
	s := m.ternActive
	if s == nil || s.id != msg.session || s.plugins.operation != msg.operation {
		return m, nil
	}
	p := &s.plugins
	p.busy, p.cancellable = false, false
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	switch result := msg.result.(type) {
	case pluginPreviewMsg:
		if result.err != nil {
			if errors.Is(result.err, context.Canceled) {
				p.message = "inspection canceled"
			} else {
				p.message = result.err.Error()
			}
			p.preview = nil
			return m, nil
		}
		p.preview = result.preview
		p.message = ""
	case pluginApproveMsg:
		if result.err != nil {
			p.message = result.err.Error()
			return m, nil
		}
		p.preview = nil
		p.message = "plugin enabled; restart required"
		m.setStatus("plugin enabled; restart required")
	case pluginRestartMsg:
		if result.err != nil {
			p.message = safeText(scrubPluginTarget(redactCredentials(result.err.Error(), m.connectionSecrets(result.target)), result.target))
			return m, nil
		}
		if result.reconnect {
			p.open = false
			m.connectionPlugin = result.pluginID
			m.setStatus("plugin restarted; reconnecting")
			return m, m.reopenTarget(result.target)
		}
		p.message = "plugin restarted"
		m.setStatus("plugin restarted")
	}
	return m, nil
}
