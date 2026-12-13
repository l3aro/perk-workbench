package ternview

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// PluginSnapshot is the authoritative, redacted plugin manager state.
// The loader and configuration stay in the workbench; this only carries
// what the native view renders.
type PluginSnapshot struct {
	Open, Busy, Cancellable bool
	Message, Confirm        string
	RequestID               uint64
	Preview                 *PluginPreview
	Entries                 []PluginEntry
}

// PluginEntry is one configured plugin with its live, redacted status.
type PluginEntry struct {
	ID, Label, Details    string
	CanRestart, CanRemove bool
}

// PluginPreview is the inspect result shown before enabling a plugin.
type PluginPreview struct {
	Entry, Details string
}

// PluginRequest is one native manager action. Confirmed must be true for
// the actions that execute the executable or destroy configuration; the
// workbench re-checks it against the exact request it warned about.
type PluginRequest struct {
	Action, ID, Value string
	Confirmed         bool
	RequestID         uint64
}

type pluginUI struct {
	generation    uint64
	value         []rune
	cursor        int
	control       string
	selected      string
	sequence      uint64
	pending       uint64
	pendingAction string
	confirmAction string
	confirmTarget string
	confirmValue  string
}

func (v *viewer) remapPlugin(s *PluginSnapshot) {
	p, old := &v.plugin, v.snapshot.Plugin
	if !reflect.DeepEqual(old, s) {
		p.generation++
	}
	if s == nil || !s.Open {
		p.selected, p.confirmAction, p.confirmTarget, p.confirmValue = "", "", "", ""
		p.pending, p.pendingAction = 0, ""
	}
	if p.pending != 0 && s != nil && s.RequestID == p.pending && !s.Busy {
		p.pending, p.pendingAction = 0, ""
	}
}

func (v *viewer) pluginSend(ctx context.Context, action, id, value string, confirmed bool) bool {
	if v.snapshot.PluginRequest == nil {
		return false
	}
	if v.plugin.pending != 0 && action != "cancel" && action != "cancel-confirm" {
		return false
	}
	p := &v.plugin
	p.sequence++
	p.pending, p.pendingAction = p.sequence, action
	p.generation++
	v.snapshot.PluginRequest(ctx, PluginRequest{Action: action, ID: id, Value: value, Confirmed: confirmed, RequestID: p.sequence})
	return true
}

func (v *viewer) pluginControls() []string {
	s, p := v.snapshot.Plugin, &v.plugin
	if s.Busy || p.pending != 0 {
		if s.Cancellable {
			return []string{"cancel"}
		}
		return nil
	}
	if p.confirmAction != "" || s.Confirm != "" {
		return []string{"confirm", "cancel-confirm"}
	}
	controls := []string{"input", "inspect"}
	if s.Preview != nil && s.Preview.Entry == strings.TrimSpace(string(p.value)) {
		controls = append(controls, "approve")
	}
	for i := range s.Entries {
		controls = append(controls, fmt.Sprintf("entry-%d", i))
	}
	for _, entry := range s.Entries {
		if entry.ID != p.selected {
			continue
		}
		if entry.CanRestart {
			controls = append(controls, "restart")
		}
		if entry.CanRemove {
			controls = append(controls, "remove")
		}
		break
	}
	return append(controls, "refresh", "close")
}

// pluginConfirmText is the local warning shown before a confirmed
// request; the workbench re-issues its own warning for unconfirmed
// requests, which then renders through the snapshot.
func (v *viewer) pluginConfirmText() string {
	p, s := &v.plugin, v.snapshot.Plugin
	switch p.confirmAction {
	case "preview":
		return "Inspect " + p.confirmValue + "? This runs the executable. Only continue for plugins you trust."
	case "approve":
		return "Enable plugin " + p.confirmTarget + "? The executable is inspected and pinned."
	case "remove":
		return "Remove plugin " + p.confirmTarget + "? The change takes effect on the next start."
	case "restart":
		return "Restart plugin " + p.confirmTarget + "? A connection it backs is reconnected."
	}
	if s != nil {
		return s.Confirm
	}
	return ""
}

func (v *viewer) pluginView() tern.View {
	s, p := v.snapshot.Plugin, &v.plugin
	box := el.Div{Common: ui.Common{Key: fmt.Sprintf("plugins-%d", p.generation)}}
	button := func(id, label string) {
		if p.control == id {
			label = "▶ " + label
		}
		box.Children = append(box.Children, ui.Button{Common: ui.Common{Key: id}, Text: label})
	}
	box.Children = append(box.Children, ui.Text{Text: "Plugins"})
	if s.Busy || p.pending != 0 {
		box.Children = append(box.Children, ui.Text{Text: "Working…"})
		if s.Message != "" {
			box.Children = append(box.Children, ui.Text{Text: s.Message})
		}
		if s.Cancellable {
			button("cancel", "Cancel inspection")
		}
	} else {
		box.Children = append(box.Children, ui.Text{Text: "Plugin executable"})
		cursor := min(p.cursor, len(p.value))
		offset := len(utf16.Encode(p.value[:cursor]))
		box.Children = append(box.Children, ui.Input{Common: ui.Common{Key: "input", Aria: "Plugin executable"}, Field: ui.Field{Text: string(p.value), Cursor: &offset}})
		button("inspect", "Inspect plugin…")
		if s.Preview != nil && s.Preview.Entry == strings.TrimSpace(string(p.value)) {
			box.Children = append(box.Children, ui.Text{Text: s.Preview.Details})
			button("approve", "Enable plugin…")
		}
		box.Children = append(box.Children, ui.Text{Text: "Configured plugins"})
		for i, entry := range s.Entries {
			label := entry.Label
			if entry.ID == p.selected {
				label += " (selected)"
			}
			button(fmt.Sprintf("entry-%d", i), label)
		}
		for _, entry := range s.Entries {
			if entry.ID != p.selected {
				continue
			}
			box.Children = append(box.Children, ui.Text{Text: entry.Details})
			if entry.CanRestart {
				button("restart", "Restart plugin…")
			}
			if entry.CanRemove {
				button("remove", "Remove plugin…")
			}
			break
		}
		button("refresh", "Refresh status")
		button("close", "Return to workspace")
		if s.Message != "" {
			box.Children = append(box.Children, ui.Text{Text: s.Message})
		}
	}
	box.Children = append(box.Children, ui.Text{Text: "Tab / Shift+Tab: move · Enter: activate · Esc: cancel or return"})
	return tern.View{Main: tern.Nodes{box}, Layer: v.pluginLayer()}
}

// pluginLayer draws the pending plugin confirmation as a modal.
func (v *viewer) pluginLayer() tern.Element {
	s, p := v.snapshot.Plugin, &v.plugin
	if p.confirmAction == "" && s.Confirm == "" {
		return nil
	}
	title, icon, accept, danger := "Confirm plugin action?", ui.IconWarn, "Confirm", false
	switch p.confirmAction {
	case "preview":
		title, accept = "Inspect plugin?", "Inspect"
	case "approve":
		title, accept = "Enable plugin?", "Enable"
	case "remove":
		title, icon, accept, danger = "Remove plugin?", ui.IconTrash, "Remove", true
	case "restart":
		title, icon, accept = "Restart plugin?", ui.IconRepeat, "Restart"
	}
	return ui.Col{Children: tern.Nodes{confirmSpec{
		Key:         fmt.Sprintf("plugin-confirm-%d", p.generation),
		Title:       title,
		Icon:        icon,
		Body:        []tern.Element{ui.Text{Text: v.pluginConfirmText()}},
		AcceptLabel: accept,
		Danger:      danger,
		AcceptKey:   "enter",
	}.overlay()}}
}

// pluginConfirmActionID maps a layer confirmation button to the inline
// action ids. The generation in the key rejects a stale dialog's buttons.
func (v *viewer) pluginConfirmActionID(id string) string {
	prefix := fmt.Sprintf("layer.plugin-confirm-%d.foot.", v.plugin.generation)
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok {
		return ""
	}
	switch rest {
	case "accept":
		return "confirm"
	case "cancel":
		return "cancel-confirm"
	}
	return ""
}

func (v *viewer) pluginAction(ctx context.Context, id string) bool {
	s, p := v.snapshot.Plugin, &v.plugin
	if p.confirmAction != "" || s.Confirm != "" {
		switch id {
		case "cancel-confirm":
			hadConfirm := p.confirmAction != "" || s.Confirm != ""
			p.confirmAction, p.confirmTarget, p.confirmValue = "", "", ""
			p.control = "inspect"
			p.generation++
			if hadConfirm {
				return v.pluginSend(ctx, "cancel-confirm", "", "", false)
			}
			return true
		case "confirm":
			action, target, value := p.confirmAction, p.confirmTarget, p.confirmValue
			if action == "" {
				action = "preview"
				value = strings.TrimSpace(string(p.value))
			}
			if !v.pluginSend(ctx, action, target, value, true) {
				return false
			}
			p.confirmAction, p.confirmTarget, p.confirmValue = "", "", ""
			return true
		}
		return false
	}
	if s.Busy || p.pending != 0 {
		if id == "cancel" && s.Cancellable {
			return v.pluginSend(ctx, "cancel", "", "", false)
		}
		return false
	}
	if index, ok := strings.CutPrefix(id, "entry-"); ok {
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(s.Entries) {
			return false
		}
		p.selected, p.control = s.Entries[i].ID, id
		p.generation++
		return true
	}
	switch id {
	case "input":
		p.control = id
		p.cursor = len(p.value)
		return true
	case "inspect":
		value := strings.TrimSpace(string(p.value))
		if value == "" {
			return false
		}
		p.confirmAction, p.confirmTarget, p.confirmValue = "preview", "", value
		p.control = "confirm"
		p.generation++
		return v.pluginSend(ctx, "preview", "", value, false)
	case "approve":
		if s.Preview == nil || s.Preview.Entry != strings.TrimSpace(string(p.value)) {
			return false
		}
		p.confirmAction, p.confirmTarget = "approve", s.Preview.Entry
		p.control = "confirm"
		p.generation++
		return v.pluginSend(ctx, "approve", s.Preview.Entry, "", false)
	case "restart", "remove":
		if p.selected == "" {
			return false
		}
		p.confirmAction, p.confirmTarget = id, p.selected
		p.control = "confirm"
		p.generation++
		return v.pluginSend(ctx, id, p.selected, "", false)
	case "refresh", "close":
		return v.pluginSend(ctx, id, "", "", false)
	}
	return false
}

func (v *viewer) pluginInput(ctx context.Context, input tern.Input) (bool, bool) {
	s, p := v.snapshot.Plugin, &v.plugin
	prefix := fmt.Sprintf("main.plugins-%d.", p.generation)
	switch e := input.(type) {
	case *tern.Action:
		if id := v.pluginConfirmActionID(e.ID); id != "" {
			return v.pluginAction(ctx, id), false
		}
		if id, ok := strings.CutPrefix(e.ID, prefix); ok {
			return v.pluginAction(ctx, id), false
		}
	case *tern.Focus:
		if id, ok := strings.CutPrefix(e.ID, prefix); ok && slices.Contains(v.pluginControls(), id) {
			p.control = id
			if id == "input" {
				p.cursor = len(p.value)
			}
			return true, false
		}
	case *tern.Edit:
		if s.Busy || p.pending != 0 || p.confirmAction != "" || s.Confirm != "" {
			return false, false
		}
		if e.ID != prefix+"input" {
			return false, false
		}
		if e.Len != len(utf16.Encode(p.value)) {
			return false, false
		}
		from, ok := runeOffset(p.value, e.From)
		if !ok {
			return false, false
		}
		to, ok := runeOffset(p.value, e.To)
		if !ok || to < from {
			return false, false
		}
		next := append(append(append([]rune(nil), p.value[:from]...), []rune(e.Text)...), p.value[to:]...)
		cursor, ok := runeOffset(next, e.Cursor)
		if !ok {
			return false, false
		}
		p.value, p.cursor, p.control = next, cursor, "input"
		p.generation++
		return true, false
	case tern.Key:
		controls := v.pluginControls()
		if len(controls) == 0 {
			return false, false
		}
		index := slices.Index(controls, p.control)
		switch {
		case e.Is("tab"), e.Is("shift+tab"):
			if e.Is("shift+tab") {
				index--
				if index < 0 {
					index = len(controls) - 1
				}
			} else {
				index = (index + 1) % len(controls)
			}
			p.control = controls[index]
			if p.control == "input" {
				p.cursor = len(p.value)
			}
			return true, false
		case e.Is("escape"):
			if s.Busy {
				return v.pluginAction(ctx, "cancel"), false
			}
			if p.confirmAction != "" || s.Confirm != "" {
				return v.pluginAction(ctx, "cancel-confirm"), false
			}
			return v.pluginAction(ctx, "close"), false
		case e.Is("enter"):
			return v.pluginAction(ctx, p.control), false
		}
		if s.Busy || p.pending != 0 || p.confirmAction != "" || s.Confirm != "" || p.control != "input" {
			return false, false
		}
		p.cursor = min(p.cursor, len(p.value))
		changed := false
		switch {
		case e.Is("left"):
			p.cursor = chatBoundary(p.value, p.cursor, false)
		case e.Is("right"):
			p.cursor = chatBoundary(p.value, p.cursor, true)
		case e.Is("home"):
			p.cursor = 0
		case e.Is("end"):
			p.cursor = len(p.value)
		case e.Is("backspace") && p.cursor > 0:
			start := chatBoundary(p.value, p.cursor, false)
			p.value = append(p.value[:start], p.value[p.cursor:]...)
			p.cursor = start
			changed = true
		case e.Is("delete") && p.cursor < len(p.value):
			end := chatBoundary(p.value, p.cursor, true)
			p.value = append(p.value[:p.cursor], p.value[end:]...)
			changed = true
		case e.Name == "paste" || e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
			insert := []rune(strings.ReplaceAll(strings.ReplaceAll(e.Text, "\n", ""), "\r", ""))
			p.value = append(append(append([]rune(nil), p.value[:p.cursor]...), insert...), p.value[p.cursor:]...)
			p.cursor += len(insert)
			changed = true
		default:
			return false, false
		}
		if changed {
			p.generation++
		}
		return true, false
	}
	return false, false
}
