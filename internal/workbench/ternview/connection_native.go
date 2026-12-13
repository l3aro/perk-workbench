package ternview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// ConnectionSnapshot describes the authoritative connection manager state.
type ConnectionSnapshot struct {
	Profiles                                []ConnectionProfile
	Fields                                  []ConnectionField
	Selected                                int
	Busy, Open, Connected, Accepted, Locked bool
	Message, Confirm                        string
	RequestID                               uint64
}
type ConnectionProfile struct{ ID, Name, Driver string }
type ConnectionField struct {
	Key, Label, Value        string
	Options                  []string
	Secret, ReadOnly, Picker bool
}
type ConnectionRequest struct {
	Action, ProfileID string
	Values            map[string]string
	Confirmed         bool
	RequestID         uint64
}

type connectionUI struct {
	values                        map[string]string
	secretEdited                  map[string]bool
	cursor                        int
	control                       string
	generation                    uint64
	sequence, pending             uint64
	pendingAction, pendingProfile string
	pendingConfirmed              bool
	pendingVersion, version       uint64
	statusVersion                 uint64
	confirmAction, confirmProfile string
	picker                        bool
	directory                     string
	entries                       []os.DirEntry
	pickerError                   string
}

func (v *viewer) initConnection(s *ConnectionSnapshot) {
	v.connection.values = make(map[string]string)
	v.connection.secretEdited = make(map[string]bool)
	if s != nil {
		v.loadConnectionFields(s)
	}
}
func (v *viewer) loadConnectionFields(s *ConnectionSnapshot) {
	v.connection.values = make(map[string]string, len(s.Fields))
	v.connection.secretEdited = make(map[string]bool)
	for _, f := range s.Fields {
		if !f.Secret {
			v.connection.values[f.Key] = f.Value
		}
	}
	v.connection.cursor = 0
}
func (v *viewer) remapConnection(s *ConnectionSnapshot) {
	c := &v.connection
	if s == nil {
		return
	}
	old := v.snapshot.Connection
	if old == nil {
		v.loadConnectionFields(s)
		c.generation++
	}
	if old != nil && (old.Confirm == "") != (s.Confirm == "") {
		c.generation++
	}
	if c.pending != 0 && s.RequestID == c.pending && !s.Busy {
		c.statusVersion = c.pendingVersion
		if s.Confirm != "" && (c.pendingAction == "delete" || c.pendingAction == "connect" || c.pendingAction == "test") {
			// A subsequent confirmation may replace the previous one without an
			// intervening empty snapshot. Never reuse its activation IDs.
			if old != nil && old.Confirm != "" {
				c.generation++
			}
			c.confirmAction, c.confirmProfile = c.pendingAction, c.pendingProfile
			c.control = "confirm"
		}
		if s.Accepted {
			switch c.pendingAction {
			case "select", "new":
				if c.version == c.pendingVersion {
					v.loadConnectionFields(s)
				}
			case "delete":
				if c.pendingConfirmed && s.Confirm == "" {
					v.loadConnectionFields(s)
				}
			case "change":
				for _, f := range s.Fields {
					_, exists := c.values[f.Key]
					if !f.Secret && (c.version == c.pendingVersion || !exists) {
						c.values[f.Key] = f.Value
					}
				}
			}
		}
		if c.pendingAction == "select" || c.pendingAction == "new" || c.pendingAction == "change" || c.pendingAction == "delete" {
			c.generation++
		}
		c.pending = 0
	}
	if old != nil && !slices.Equal(old.Profiles, s.Profiles) {
		c.generation++
	}
}
func (v *viewer) connectionSend(ctx context.Context, action, id string, confirmed bool) {
	if v.snapshot.ConnectionRequest == nil {
		return
	}
	c := &v.connection
	values := make(map[string]string, len(c.values))
	if s := v.snapshot.Connection; s != nil {
		for _, f := range s.Fields {
			if !f.Secret || c.secretEdited[f.Key] {
				values[f.Key] = c.values[f.Key]
			}
		}
	}
	c.sequence++
	c.pending, c.pendingAction, c.pendingProfile, c.pendingVersion, c.pendingConfirmed = c.sequence, action, id, c.version, confirmed
	v.snapshot.ConnectionRequest(ctx, ConnectionRequest{Action: action, ProfileID: id, Values: values, Confirmed: confirmed, RequestID: c.sequence})
}
func (v *viewer) connectionControls() []string {
	s, c := v.snapshot.Connection, &v.connection
	if s.Busy {
		return []string{"cancel"}
	}
	if c.picker {
		controls := []string{"picker-parent"}
		for i := range c.entries {
			controls = append(controls, fmt.Sprintf("picker-%d", i))
		}
		return append(controls, "picker-cancel")
	}
	if c.confirmAction != "" || s.Confirm != "" {
		return []string{"confirm", "cancel-confirm"}
	}
	var controls []string
	for i := range s.Profiles {
		controls = append(controls, fmt.Sprintf("profile-%d", i))
	}
	controls = append(controls, "new")
	for i, f := range s.Fields {
		if !f.ReadOnly {
			controls = append(controls, fmt.Sprintf("field-%d", i))
		}
		if f.Secret && !f.ReadOnly {
			controls = append(controls, fmt.Sprintf("clear-secret-%d", i))
		}
		if f.Picker {
			controls = append(controls, "pick-file")
		}
	}
	controls = append(controls, "save", "delete", "test", "connect")
	if s.Connected {
		controls = append(controls, "close")
	}
	return controls
}

// URL-bearing fields can contain credentials before the backend has seen
// the edited value, so never render them as plain text.
func connectionMasked(f ConnectionField) bool {
	return f.Secret || f.Key == "database" || f.Key == "target" && !f.Picker
}

func (v *viewer) connectionView() tern.View {
	s, c := v.snapshot.Connection, &v.connection
	box := el.Div{Common: ui.Common{Key: fmt.Sprintf("connection-%d", c.generation)}}
	addButton := func(id, label string) {
		if c.control == id {
			label = "▶ " + label
		}
		box.Children = append(box.Children, ui.Button{Common: ui.Common{Key: id}, Text: label})
	}
	box.Children = append(box.Children, ui.Text{Text: "Connections"})
	if s.Busy {
		box.Children = append(box.Children, ui.Text{Text: "Working…"})
		if s.Message != "" {
			box.Children = append(box.Children, ui.Text{Text: s.Message})
		}
		addButton("cancel", "Cancel")
	} else if c.picker {
		box.Children = append(box.Children, ui.Text{Text: "Choose SQLite file: " + c.directory})
		if c.pickerError != "" {
			box.Children = append(box.Children, ui.Text{Text: c.pickerError})
		}
		addButton("picker-parent", "Parent directory")
		for i, entry := range c.entries {
			label := entry.Name()
			if entry.IsDir() {
				label += "/"
			}
			addButton(fmt.Sprintf("picker-%d", i), label)
		}
		addButton("picker-cancel", "Cancel")
	} else {
		box.Children = append(box.Children, ui.Text{Text: "Saved profiles"})
		for i, p := range s.Profiles {
			label := p.Name
			if p.Driver != "" {
				label += " · " + p.Driver
			}
			if i == s.Selected {
				label += " (selected)"
			}
			addButton(fmt.Sprintf("profile-%d", i), label)
		}
		addButton("new", "New profile")
		for i, f := range s.Fields {
			id := fmt.Sprintf("field-%d", i)
			value := c.values[f.Key]
			if len(f.Options) > 0 {
				addButton(id, f.Label+": "+value+" (change)")
			} else {
				display := value
				cursor := c.cursor
				if c.control != id {
					cursor = len([]rune(value))
				}
				cursor = min(cursor, len([]rune(value)))
				if connectionMasked(f) {
					display = strings.Repeat("•", len([]rune(value)))
				}
				offset := len(utf16.Encode([]rune(display)[:cursor]))
				box.Children = append(box.Children, ui.Text{Text: f.Label}, ui.Input{Common: ui.Common{Key: id, Aria: f.Label}, Field: ui.Field{Text: display, Cursor: &offset, Readonly: f.ReadOnly}})
			}
			if f.Secret && !f.ReadOnly {
				addButton(fmt.Sprintf("clear-secret-%d", i), "Clear saved "+f.Label)
			}
			if f.Picker {
				addButton("pick-file", "Choose SQLite file")
			}
		}
		for _, button := range []struct{ id, label string }{{"save", "Save profile"}, {"delete", "Delete profile"}, {"test", "Test connection"}, {"connect", "Connect"}} {
			addButton(button.id, button.label)
		}
		if s.Connected {
			addButton("close", "Return to workspace")
		}
		if s.Busy {
			box.Children = append(box.Children, ui.Text{Text: "Working…"})
		}
		if s.Message != "" && c.version == c.statusVersion {
			box.Children = append(box.Children, ui.Text{Text: s.Message})
		}
	}
	box.Children = append(box.Children, ui.Text{Text: "Tab / Shift+Tab: move · Enter: activate · Esc: cancel or return"})
	return tern.View{Main: tern.Nodes{box}, Layer: v.connectionLayer()}
}

// connectionLayer draws the pending connection confirmation as a modal.
func (v *viewer) connectionLayer() tern.Element {
	s, c := v.snapshot.Connection, &v.connection
	if c.confirmAction == "" && s.Confirm == "" {
		return nil
	}
	title, icon, accept, danger := "Confirm connection change?", ui.IconWarn, "Confirm", false
	switch c.confirmAction {
	case "delete":
		title, icon, accept, danger = "Delete connection?", ui.IconTrash, "Delete", true
	case "connect":
		title = "Connect to database?"
	case "test":
		title = "Test connection?"
	}
	text := s.Confirm
	if text == "" {
		text = "This action needs confirmation."
	}
	return ui.Col{Children: tern.Nodes{confirmSpec{
		Key:         fmt.Sprintf("connection-confirm-%d", c.generation),
		Title:       title,
		Icon:        icon,
		Body:        []tern.Element{ui.Text{Text: text}},
		AcceptLabel: accept,
		Danger:      danger,
		AcceptKey:   "enter",
	}.overlay()}}
}

// connectionConfirmActionID maps a layer confirmation button to the same
// action id the inline controls used. The generation in the key rejects a
// stale dialog's buttons.
func (v *viewer) connectionConfirmActionID(id string) string {
	prefix := fmt.Sprintf("layer.connection-confirm-%d.foot.", v.connection.generation)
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
func (v *viewer) connectionPicker(dir string) {
	c := &v.connection
	entries, err := os.ReadDir(dir)
	c.directory, c.entries, c.pickerError, c.picker = dir, entries, "", true
	if err != nil {
		c.pickerError = err.Error()
	}
	c.generation++
	c.control = "picker-parent"
}
func (v *viewer) connectionAction(ctx context.Context, id string) bool {
	s, c := v.snapshot.Connection, &v.connection
	if s.Busy {
		if id == "cancel" {
			v.connectionSend(ctx, "cancel", "", false)
			return true
		}
		return false
	}
	if c.pending != 0 {
		return false
	}
	if c.picker {
		switch id {
		case "picker-cancel":
			c.picker = false
			c.control = "pick-file"
			return true
		case "picker-parent":
			v.connectionPicker(filepath.Dir(c.directory))
			return true
		}
		if p, ok := strings.CutPrefix(id, "picker-"); ok {
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(c.entries) {
				return false
			}
			entry := c.entries[i]
			path := filepath.Join(c.directory, entry.Name())
			isDir := entry.IsDir()
			if entry.Type()&os.ModeSymlink != 0 {
				info, err := os.Stat(path)
				if err != nil {
					c.pickerError = err.Error()
					return true
				}
				isDir = info.IsDir()
			}
			if isDir {
				v.connectionPicker(path)
			} else {
				c.values["target"] = path
				c.secretEdited["target"] = true
				c.version++
				c.picker = false
				c.control = "pick-file"
			}
			return true
		}
		return false
	}
	if c.confirmAction != "" || s.Confirm != "" {
		switch id {
		case "confirm":
			action, profile := c.confirmAction, c.confirmProfile
			if action == "" {
				action = "connect"
			}
			c.confirmAction, c.confirmProfile = "", ""
			v.connectionSend(ctx, action, profile, true)
			return true
		case "cancel-confirm":
			c.confirmAction, c.confirmProfile = "", ""
			if s.Confirm != "" {
				v.connectionSend(ctx, "cancel-confirm", "", false)
			}
			return true
		}
		return false
	}
	if p, ok := strings.CutPrefix(id, "clear-secret-"); ok {
		i, err := strconv.Atoi(p)
		if err != nil || i < 0 || i >= len(s.Fields) || !s.Fields[i].Secret || s.Fields[i].ReadOnly {
			return false
		}
		key := s.Fields[i].Key
		c.values[key], c.secretEdited[key] = "", true
		c.version++
		return true
	}
	if p, ok := strings.CutPrefix(id, "profile-"); ok {
		i, err := strconv.Atoi(p)
		if err != nil || i < 0 || i >= len(s.Profiles) {
			return false
		}
		v.connectionSend(ctx, "select", s.Profiles[i].ID, false)
		return true
	}
	if p, ok := strings.CutPrefix(id, "field-"); ok {
		i, err := strconv.Atoi(p)
		if err != nil || i < 0 || i >= len(s.Fields) {
			return false
		}
		f := s.Fields[i]
		if f.ReadOnly {
			return false
		}
		c.control = id
		c.cursor = len([]rune(c.values[f.Key]))
		if len(f.Options) > 0 {
			n := slices.Index(f.Options, c.values[f.Key])
			c.values[f.Key] = f.Options[(n+1)%len(f.Options)]
			c.version++
			v.connectionSend(ctx, "change", "", false)
		}
		return true
	}
	switch id {
	case "pick-file":
		dir := filepath.Dir(c.values["target"])
		if dir == "." {
			dir, _ = os.Getwd()
		}
		v.connectionPicker(dir)
		return true
	case "delete":
		if s.Selected < 0 || s.Selected >= len(s.Profiles) {
			return false
		}
		v.connectionSend(ctx, "delete", s.Profiles[s.Selected].ID, false)
		return true
	case "new", "save", "test", "connect", "close":
		v.connectionSend(ctx, id, "", false)
		return true
	}
	return false
}
func (v *viewer) connectionInput(ctx context.Context, input tern.Input) (bool, bool) {
	s, c := v.snapshot.Connection, &v.connection
	prefix := fmt.Sprintf("main.connection-%d.", c.generation)
	transition := c.pending != 0 && (c.pendingAction == "select" || c.pendingAction == "new" || c.pendingAction == "change")
	switch e := input.(type) {
	case *tern.Action:
		if id := v.connectionConfirmActionID(e.ID); id != "" {
			return v.connectionAction(ctx, id), false
		}
		if id, ok := strings.CutPrefix(e.ID, prefix); ok {
			return v.connectionAction(ctx, id), false
		}
	case *tern.Focus:
		if id, ok := strings.CutPrefix(e.ID, prefix); ok && slices.Contains(v.connectionControls(), id) {
			c.control = id
			if p, ok := strings.CutPrefix(id, "field-"); ok {
				i, err := strconv.Atoi(p)
				if err == nil && i >= 0 && i < len(s.Fields) {
					c.cursor = len([]rune(c.values[s.Fields[i].Key]))
				}
			}
			return true, false
		}
	case *tern.Edit:
		if transition || s.Busy || c.picker || c.confirmAction != "" || s.Confirm != "" {
			return false, false
		}
		id, ok := strings.CutPrefix(e.ID, prefix+"field-")
		if !ok {
			return false, false
		}
		i, err := strconv.Atoi(id)
		if err != nil || i < 0 || i >= len(s.Fields) {
			return false, false
		}
		f := s.Fields[i]
		if f.ReadOnly || len(f.Options) > 0 {
			return false, false
		}
		value := []rune(c.values[f.Key])
		display := value
		if connectionMasked(f) {
			display = []rune(strings.Repeat("•", len(value)))
		}
		if e.Len != len(utf16.Encode(display)) {
			return false, false
		}
		from, ok := runeOffset(display, e.From)
		if !ok {
			return false, false
		}
		to, ok := runeOffset(display, e.To)
		if !ok || to < from {
			return false, false
		}
		next := append(append(append([]rune(nil), value[:from]...), []rune(e.Text)...), value[to:]...)
		editedDisplay := append(append(append([]rune(nil), display[:from]...), []rune(e.Text)...), display[to:]...)
		cursor, ok := runeOffset(editedDisplay, e.Cursor)
		if !ok {
			return false, false
		}
		c.values[f.Key], c.cursor, c.control = string(next), cursor, "field-"+id
		if f.Secret || f.Key == "target" || f.Key == "database" {
			c.secretEdited[f.Key] = true
		}
		c.version++
		return true, false
	case tern.Key:
		if transition && !s.Busy {
			return false, false
		}
		controls := v.connectionControls()
		if len(controls) == 0 {
			return false, false
		}
		index := slices.Index(controls, c.control)
		if index < 0 {
			index, c.control = 0, controls[0]
		}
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
			c.control = controls[index]
			if p, ok := strings.CutPrefix(c.control, "field-"); ok {
				i, _ := strconv.Atoi(p)
				c.cursor = len([]rune(c.values[s.Fields[i].Key]))
			}
			return true, false
		case e.Is("escape"):
			if s.Busy {
				return v.connectionAction(ctx, "cancel"), false
			}
			if c.picker {
				return v.connectionAction(ctx, "picker-cancel"), false
			}
			if c.confirmAction != "" || s.Confirm != "" {
				return v.connectionAction(ctx, "cancel-confirm"), false
			}
			if s.Connected {
				return v.connectionAction(ctx, "close"), false
			}
			return false, !s.Locked
		case e.Is("enter"):
			return v.connectionAction(ctx, c.control), false
		}
		if s.Busy || c.picker || c.confirmAction != "" || s.Confirm != "" {
			return false, false
		}
		if p, ok := strings.CutPrefix(c.control, "field-"); ok {
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(s.Fields) {
				return false, false
			}
			f := s.Fields[i]
			if f.ReadOnly || len(f.Options) > 0 {
				return false, false
			}
			value := []rune(c.values[f.Key])
			c.cursor = min(c.cursor, len(value))
			changed := false
			switch {
			case e.Is("left"):
				c.cursor = chatBoundary(value, c.cursor, false)
			case e.Is("right"):
				c.cursor = chatBoundary(value, c.cursor, true)
			case e.Is("home"):
				c.cursor = 0
			case e.Is("end"):
				c.cursor = len(value)
			case e.Is("backspace") && c.cursor > 0:
				start := chatBoundary(value, c.cursor, false)
				value = append(value[:start], value[c.cursor:]...)
				c.cursor = start
				changed = true
			case e.Is("delete") && c.cursor < len(value):
				end := chatBoundary(value, c.cursor, true)
				value = append(value[:c.cursor], value[end:]...)
				changed = true
			case e.Name == "paste" || e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
				insert := []rune(strings.ReplaceAll(strings.ReplaceAll(e.Text, "\n", ""), "\r", ""))
				value = append(append(append([]rune(nil), value[:c.cursor]...), insert...), value[c.cursor:]...)
				c.cursor += len(insert)
				changed = true
			default:
				return false, false
			}
			if changed {
				c.values[f.Key] = string(value)
				if f.Secret || f.Key == "target" || f.Key == "database" {
					c.secretEdited[f.Key] = true
				}
				c.version++
			}
			return true, false
		}
	}
	return false, false
}
