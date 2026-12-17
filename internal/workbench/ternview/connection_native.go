package ternview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/stencil-hq/tern-sdk/go/tern"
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
	Placeholder              string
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
	filter                        []rune
	filterCursor                  int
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
	toastKey                      uint64
	toastText                     string
	toastTone                     ui.Tone
	toastUntil                    time.Time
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
	v.connection.control = "new"
	if len(s.Profiles) > 0 {
		v.connection.control = "profile-0"
	} else if control := connectionDefaultControl(s.Fields); control != "" {
		v.connection.control = control
	}
}

// connectionDefaultControl picks the field the connection screen focuses
// first: the first required-looking driver field (host, target) rather than
// the optional profile name, so the caret is visible as soon as the screen
// opens.
func connectionDefaultControl(fields []ConnectionField) string {
	fallback := ""
	for i, f := range fields {
		if f.ReadOnly || len(f.Options) > 0 {
			continue
		}
		id := fmt.Sprintf("field-%d", i)
		if fallback == "" {
			fallback = id
		}
		if f.Key != "name" && !f.Secret {
			return id
		}
	}
	return fallback
}

// connectionFieldPair groups two adjacent fields on one row when they are
// naturally read together (driver/name, host/port, user/password, TLS/read
// only).
func connectionFieldPair(a, b string) bool {
	switch a {
	case "plugin":
		return b == "name"
	case "host":
		return b == "port"
	case "username":
		return b == "password"
	case "tls":
		return b == "read_only"
	}
	return false
}

// connectionFieldRows partitions the fields into rows, preserving order.
func connectionFieldRows(fields []ConnectionField) [][]int {
	rows := make([][]int, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		if i+1 < len(fields) && connectionFieldPair(fields[i].Key, fields[i+1].Key) {
			rows = append(rows, []int{i, i + 1})
			i++
			continue
		}
		rows = append(rows, []int{i})
	}
	return rows
}

// connectionFieldGrow weights a field inside its row so hosts stay wider
// than ports and names wider than the driver picker.
func connectionFieldGrow(row []int, key string) float64 {
	if len(row) < 2 {
		return 1
	}
	switch key {
	case "host", "name":
		return 2
	}
	return 1
}

// connectionFieldFocusID mirrors the rendered path of a field's input. The
// Tern surface focuses nodes by their full path, so layout wrapper keys are
// part of the id.
func connectionFieldFocusID(generation uint64, fields []ConnectionField, index int) string {
	rows := connectionFieldRows(fields)
	for _, row := range rows {
		for _, i := range row {
			if i == index {
				return fmt.Sprintf("main.connection-%d.form.fields.field-row-%d.wrap-%d.field-%d", generation, row[0], index, index)
			}
		}
	}
	return ""
}

// connectionFocusTarget returns the rendered input id that owns the caret
// for the connection screen, or "" when a button, select or modal has focus.
func (v *viewer) connectionFocusTarget() string {
	s, c := v.snapshot.Connection, &v.connection
	if s == nil || v.quitDialog || !s.Open || s.Busy || c.picker || c.confirmAction != "" || s.Confirm != "" {
		return ""
	}
	if c.control == "profile-filter" {
		return fmt.Sprintf("main.connection-%d.profiles.profile-filter", c.generation)
	}
	rest, ok := strings.CutPrefix(c.control, "field-")
	if !ok {
		return ""
	}
	i, err := strconv.Atoi(rest)
	if err != nil || i < 0 || i >= len(s.Fields) {
		return ""
	}
	f := s.Fields[i]
	if f.ReadOnly || len(f.Options) > 0 {
		return ""
	}
	return connectionFieldFocusID(c.generation, s.Fields, i)
}

func connectionFieldIcon(key string) ui.IconName {
	switch key {
	case "host":
		return ui.IconServer
	case "port":
		return ui.IconHash
	case "username":
		return ui.IconUser
	case "password":
		return ui.IconKey
	case "database":
		return ui.IconDatabase
	case "target":
		return ui.IconFile
	case "name":
		return ui.IconTag
	}
	return ""
}

func connectionFieldMono(key string) bool {
	switch key {
	case "host", "port", "username", "password", "database", "target":
		return true
	}
	return false
}

// connectionFieldLabel renders a muted label, accenting a required star.
func connectionFieldLabel(label string) ui.Text {
	if base, ok := strings.CutSuffix(label, "*"); ok && base != "" {
		return ui.Text{Spans: []ui.Span{{T: base, S: "muted"}, {T: " *", S: "accent"}}}
	}
	return ui.Text{Spans: []ui.Span{{T: label, S: "muted"}}}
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
				if c.pendingAction == "new" {
					if control := connectionDefaultControl(s.Fields); control != "" {
						c.control = control
					}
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
				if c.control == "field-0" {
					c.control = connectionDefaultControl(s.Fields)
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
	v.captureConnectionToast(s)
}

// captureConnectionToast turns a fresh connection status message into a
// transient toast. The request id distinguishes repeated identical messages
// (two successful tests in a row each show again).
func (v *viewer) captureConnectionToast(s *ConnectionSnapshot) {
	c := &v.connection
	if s == nil || !s.Open {
		c.toastText = ""
		c.toastUntil = time.Time{}
		return
	}
	if s.Busy || s.Message == "" || c.version != c.statusVersion {
		if s.Busy || s.Message == "" {
			c.toastText = ""
			c.toastUntil = time.Time{}
		}
		return
	}
	if c.toastKey == s.RequestID && c.toastText == s.Message {
		return
	}
	c.toastKey, c.toastText = s.RequestID, s.Message
	ttl := 2200 * time.Millisecond
	c.toastTone = ui.ToneSuccess
	if !s.Accepted {
		c.toastTone = ui.ToneError
		ttl = 5200 * time.Millisecond
	}
	c.toastUntil = time.Now().Add(ttl)
}

// connectionToastDeadline is when the current connection toast expires, or
// the zero time when none is showing.
func (v *viewer) connectionToastDeadline() time.Time {
	s, c := v.snapshot.Connection, &v.connection
	if s == nil || !s.Open || c.toastText == "" || !c.toastUntil.After(time.Now()) {
		return time.Time{}
	}
	return c.toastUntil
}

// connectionToastNode renders the connection screen's top-right toast using
// Tern's glass variables; Tern's built-in toast is fixed bottom-center.
func connectionToastNode(c *connectionUI) tern.Element {
	if c.toastText == "" || !time.Now().Before(c.toastUntil) {
		return nil
	}
	icon := ui.IconCheck
	if c.toastTone == ui.ToneError {
		icon = ui.IconXCircle
	}
	return ui.Row{
		Common: ui.Common{Key: fmt.Sprintf("toast-%d", c.toastKey), Role: "connection-toast", Tone: c.toastTone, Aria: c.toastText},
		Gap:    ui.GapSM,
		Align:  ui.AlignCenter,
		Children: tern.Nodes{
			ui.Icon{Common: ui.Common{Key: "icon", Tone: c.toastTone}, Name: icon},
			ui.Text{Common: ui.Common{Key: "message"}, Text: c.toastText},
		},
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
	controls := []string{"profile-filter"}
	for i := range s.Profiles {
		if v.connectionProfileMatches(i) {
			controls = append(controls, fmt.Sprintf("profile-%d", i))
		}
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

// connectionProfileFocused reports whether the keys are on the profiles
// pane: a profile row or the New profile action.
func connectionProfileFocused(c *connectionUI) bool {
	return c.control == "new" || c.control == "profile-filter" || strings.HasPrefix(c.control, "profile-")
}

// connectionProfileMatches filters saved profiles by name or driver.
func (v *viewer) connectionProfileMatches(i int) bool {
	s, c := v.snapshot.Connection, &v.connection
	if i < 0 || i >= len(s.Profiles) {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(string(c.filter)))
	if query == "" {
		return true
	}
	p := s.Profiles[i]
	return strings.Contains(strings.ToLower(p.Name), query) || strings.Contains(strings.ToLower(p.Driver), query)
}

// connectionFirstProfile returns the first visible profile index, or -1.
func (v *viewer) connectionFirstProfile() int {
	if v.snapshot.Connection == nil {
		return -1
	}
	for i := range v.snapshot.Connection.Profiles {
		if v.connectionProfileMatches(i) {
			return i
		}
	}
	return -1
}

// normalizeConnectionControl moves the cursor off a profile hidden by the
// filter, matching the TUI's filtered list behavior.
func (v *viewer) normalizeConnectionControl() {
	c := &v.connection
	i, ok := strings.CutPrefix(c.control, "profile-")
	if !ok {
		return
	}
	index, err := strconv.Atoi(i)
	if err == nil && index >= 0 && index < len(v.snapshot.Connection.Profiles) && v.connectionProfileMatches(index) {
		return
	}
	if first := v.connectionFirstProfile(); first >= 0 {
		c.control = fmt.Sprintf("profile-%d", first)
		return
	}
	c.control = "new"
}

// connectionFieldView renders one field with its label row, inline actions and
// input or select, sized for its row.
func connectionFieldView(i int, f ConnectionField, row []int, c *connectionUI) ui.Col {
	id := fmt.Sprintf("field-%d", i)
	wrap := ui.Col{
		Common: ui.Common{Key: fmt.Sprintf("wrap-%d", i), Role: "connection-field", Grow: connectionFieldGrow(row, f.Key), Min: &ui.Bounds{W: ui.Ch(18)}},
		Gap:    ui.GapXS,
	}
	header := ui.Row{
		Common:   ui.Common{Key: "label"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Gap:      ui.GapXS,
		Wrap:     true,
		Children: tern.Nodes{connectionFieldLabel(f.Label)},
	}
	if f.Secret && !f.ReadOnly {
		header.Children = append(header.Children, compactButton(ui.Button{
			Common: ui.Common{Key: fmt.Sprintf("clear-secret-%d", i), Title: "Clear saved " + f.Label},
			Text:   "Clear saved",
		}))
	}
	if f.Picker {
		header.Children = append(header.Children, compactButton(ui.Button{
			Common: ui.Common{Key: "pick-file"},
			Text:   "Choose file…",
			Icon:   ui.IconFolder,
		}))
	}
	wrap.Children = append(wrap.Children, header)
	if len(f.Options) > 0 {
		options := make([]ui.SelectOption, len(f.Options))
		for j, option := range f.Options {
			options[j] = ui.SelectOption{Value: option, Label: option}
		}
		wrap.Children = append(wrap.Children, ui.Select{
			Common:   ui.Common{Key: id, Aria: f.Label, Grow: 1},
			Value:    c.values[f.Key],
			Options:  options,
			Disabled: disabledUnless(!f.ReadOnly),
		})
		return wrap
	}
	value := c.values[f.Key]
	cursor := len([]rune(value))
	if connectionMasked(f) {
		value = strings.Repeat("•", len([]rune(value)))
	}
	if c.control != id {
		cursor = len([]rune(value))
	}
	cursor = min(cursor, len([]rune(value)))
	offset := len(utf16.Encode([]rune(value)[:cursor]))
	field := ui.Field{Text: value, Cursor: &offset, Readonly: f.ReadOnly, Variant: ui.InputField}
	if f.Placeholder != "" {
		field.Placeholder = ui.T(f.Placeholder)
	}
	wrap.Children = append(wrap.Children, ui.Input{
		Common: ui.Common{Key: id, Aria: f.Label},
		Field:  field,
		Icon:   connectionFieldIcon(f.Key),
		Mono:   connectionFieldMono(f.Key),
	})
	return wrap
}

func (v *viewer) connectionView() tern.View {
	s, c := v.snapshot.Connection, &v.connection
	profiles := ui.Col{Common: ui.Common{Key: "profiles", Grow: 1}, Gap: ui.GapSM}
	profiles.Children = append(profiles.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: tern.Nodes{paneTitle("Profiles", 1, connectionProfileFocused(c)), paneCount(len(s.Profiles), "profile", "profiles")},
	})
	cursor := len(utf16.Encode(c.filter))
	profiles.Children = append(profiles.Children, ui.Input{
		Common: ui.Common{Key: "profile-filter", Aria: "Filter saved connections"},
		Field:  ui.Field{Text: string(c.filter), Cursor: &cursor, Placeholder: ui.T("Filter profiles"), Variant: ui.InputWell},
		Icon:   ui.IconSearch,
		Clear:  true,
		Mono:   true,
	})
	visible := 0
	for i, p := range s.Profiles {
		if !v.connectionProfileMatches(i) {
			continue
		}
		visible++
		variant := ui.ButtonQuiet
		if i == s.Selected {
			variant = ui.ButtonPrimary
		}
		profiles.Children = append(profiles.Children, ui.Button{
			Common:  ui.Common{Key: fmt.Sprintf("profile-%d", i)},
			Text:    p.Name,
			Variant: variant,
			Size:    ui.SizeSM,
			Keys:    driverKey(p.Driver),
		})
	}
	if len(s.Profiles) == 0 {
		profiles.Children = append(profiles.Children, ui.Text{Spans: []ui.Span{{T: "No saved connections", S: "muted"}}})
	} else if visible == 0 {
		profiles.Children = append(profiles.Children, ui.Text{Spans: []ui.Span{{T: "No matching profiles", S: "muted"}}})
	}
	profiles.Children = append(profiles.Children, compactButton(ui.Button{Common: ui.Common{Key: "new"}, Text: "New profile", Icon: ui.IconPlus}))

	form := ui.Col{Common: ui.Common{Key: "form", Grow: 1}, Gap: ui.GapSM}
	formHead := tern.Nodes{paneTitle("Connection", 2, !connectionProfileFocused(c))}
	if !v.narrow {
		formHead = append(formHead, ui.Text{Spans: []ui.Span{{T: "Tab moves controls", S: "muted"}}})
	}
	form.Children = append(form.Children, ui.Row{
		Common:   ui.Common{Key: "head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: formHead,
	})
	switch {
	case s.Busy:
		form.Children = append(form.Children, ui.Text{Spans: []ui.Span{{T: "Working…", S: "muted"}}})
		if s.Message != "" {
			form.Children = append(form.Children, ui.Text{Text: s.Message})
		}
		form.Children = append(form.Children, ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonDanger})
	case c.picker:
		form.Children = append(form.Children, ui.Text{Text: "Choose SQLite file"}, ui.Text{Spans: []ui.Span{{T: c.directory, S: "muted"}}})
		if c.pickerError != "" {
			form.Children = append(form.Children, ui.Text{Spans: []ui.Span{{T: c.pickerError, S: "error"}}})
		}
		files := ui.Col{Common: ui.Common{Key: "picker", Grow: 1}, Gap: ui.GapXS}
		files.Children = append(files.Children, compactButton(ui.Button{Common: ui.Common{Key: "picker-parent"}, Text: "Parent directory", Icon: ui.IconArrowUp}))
		for i, entry := range c.entries {
			label := entry.Name()
			icon := ui.IconFile
			if entry.IsDir() {
				label += "/"
				icon = ui.IconFolder
			}
			files.Children = append(files.Children, compactButton(ui.Button{Common: ui.Common{Key: fmt.Sprintf("picker-%d", i)}, Text: label, Icon: icon}))
		}
		form.Children = append(form.Children, files)
		form.Children = append(form.Children, ui.Button{Common: ui.Common{Key: "picker-cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet})
	default:
		fields := ui.Card{Common: ui.Common{Key: "fields", Max: &ui.Bounds{W: ui.Ch(86)}}}
		for _, row := range connectionFieldRows(s.Fields) {
			rowEl := ui.Row{Common: ui.Common{Key: fmt.Sprintf("field-row-%d", row[0])}, Gap: ui.GapMD, Align: ui.AlignStart, Wrap: true}
			for _, i := range row {
				rowEl.Children = append(rowEl.Children, connectionFieldView(i, s.Fields[i], row, c))
			}
			fields.Children = append(fields.Children, rowEl)
		}
		form.Children = append(form.Children, fields)

		left := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Wrap: true}
		left.Children = append(left.Children,
			compactButton(ui.Button{Common: ui.Common{Key: "save"}, Text: "Save profile", Icon: ui.IconSave}),
			compactButton(ui.Button{Common: ui.Common{Key: "test"}, Text: "Test connection", Icon: ui.IconStethoscope}))
		if s.Selected >= 0 {
			left.Children = append(left.Children, compactButton(ui.Button{Common: ui.Common{Key: "delete"}, Text: "Delete profile", Icon: ui.IconTrash}))
		}
		right := ui.Row{Gap: ui.GapSM, Align: ui.AlignCenter, Wrap: true}
		if s.Connected {
			right.Children = append(right.Children, compactButton(ui.Button{Common: ui.Common{Key: "close"}, Text: "Return to workspace"}))
		}
		right.Children = append(right.Children, ui.Button{Common: ui.Common{Key: "connect"}, Text: "Connect", Icon: ui.IconLogIn, Variant: ui.ButtonPrimary})
		actions := ui.Row{
			Common:   ui.Common{Key: "actions", Max: &ui.Bounds{W: ui.Ch(86)}},
			Justify:  ui.JustifyBetween,
			Align:    ui.AlignCenter,
			Gap:      ui.GapSM,
			Wrap:     true,
			Children: tern.Nodes{left, right},
		}
		form.Children = append(form.Children, actions)
	}

	var panes tern.Element
	if v.narrow {
		profiles.Grow, form.Grow = 0, 0
		panes = ui.Col{
			Common:   ui.Common{Key: fmt.Sprintf("connection-%d", c.generation), Grow: 1},
			Gap:      ui.GapLG,
			Children: tern.Nodes{profiles, form},
		}
	} else {
		panes = ui.Split{
			Common:   ui.Common{Key: fmt.Sprintf("connection-%d", c.generation), Grow: 1},
			Dir:      ui.SplitRow,
			Variant:  ui.SplitGutter,
			H:        ui.Frac(1),
			Sizes:    []float64{0.28, 0.72},
			Min:      []ui.Extent{ui.Ch(28), ui.Ch(40)},
			Children: tern.Nodes{profiles, form},
		}
	}
	layer := v.connectionLayer()
	if v.quitDialog {
		layer = ui.Col{Children: tern.Nodes{v.quitDialogOverlay()}}
	}
	main := tern.Nodes{v.connectionHeader(), panes}
	if toast := connectionToastNode(c); toast != nil {
		main = append(main, toast)
	}
	return tern.View{Main: main, Dock: v.connectionDock(), Layer: layer}
}

// connectionHeader is the connection screen's header: the product mark on
// the left and the mode on the right. The workspace controls belong to the
// workspace, not this screen.
func (v *viewer) connectionHeader() ui.Row {
	return ui.Row{
		Common:  ui.Common{Key: "header"},
		Justify: ui.JustifyBetween,
		Align:   ui.AlignCenter,
		Wrap:    true,
		Children: tern.Nodes{
			ui.Badge{Common: ui.Common{Tone: ui.ToneAccent}, Text: "PERK WORKBENCH"},
			ui.Text{Spans: []ui.Span{{T: "Connections", S: "muted"}}},
		},
	}
}

// driverKey renders the profile driver as a quiet keycap.
func driverKey(driver string) []string {
	if driver == "" {
		return nil
	}
	return []string{strings.ToLower(driver)}
}

// connectionDock is the connection screen's footer, mirroring the TUI's
// key legend.
func (v *viewer) connectionDock() tern.Nodes {
	s, c := v.snapshot.Connection, &v.connection
	status := ""
	if c.picker {
		status = "Choose a SQLite database file"
	} else if s.Busy {
		status = "Working…"
	}
	if status == "" {
		status = "Select a saved connection or enter a new one"
	}
	children := tern.Nodes{ui.Text{Spans: []ui.Span{{T: status, S: "muted"}}}}
	if !v.narrow {
		legend := []ui.Span{
			{T: "Tab", S: "key"}, {T: " controls  ", S: "muted"},
			{T: "Enter", S: "key"}, {T: " activate  ", S: "muted"},
			{T: "Esc", S: "key"}, {T: " back", S: "muted"},
		}
		if v.snapshot.Quit != nil {
			legend = append(legend, ui.Span{T: "  Ctrl+Q", S: "key"}, ui.Span{T: " quit", S: "muted"})
		}
		children = append(children, ui.Text{Spans: legend})
	}
	return tern.Nodes{ui.Row{
		Common:   ui.Common{Key: "status"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Wrap:     true,
		Children: children,
	}}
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

// connectionRest reduces a rendered connection control id to the flat
// control key the handlers use, dropping the layout paths the native cards
// add around the pane.
func connectionRest(id, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, ".")
	for i := len(parts) - 1; i >= 0; i-- {
		if _, err := strconv.Atoi(parts[i]); err == nil {
			continue
		}
		return strings.Join(parts[i:], "."), true
	}
	return rest, true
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
		if id, ok := connectionRest(e.ID, prefix); ok {
			if id == "profile-filter" && e.Act == "clear" {
				c.filter, c.filterCursor = nil, 0
				v.normalizeConnectionControl()
				return true, false
			}
			return v.connectionAction(ctx, id), false
		}
	case *tern.Change:
		id, ok := connectionRest(e.ID, prefix)
		if !ok || !strings.HasPrefix(id, "field-") || s.Busy || c.picker || c.confirmAction != "" || s.Confirm != "" {
			return false, false
		}
		i, err := strconv.Atoi(strings.TrimPrefix(id, "field-"))
		if err != nil || i < 0 || i >= len(s.Fields) || s.Fields[i].ReadOnly {
			return false, false
		}
		value, ok := e.Value.(string)
		if !ok || !slices.Contains(s.Fields[i].Options, value) {
			return false, false
		}
		c.values[s.Fields[i].Key], c.control = value, id
		c.version++
		v.connectionSend(ctx, "change", "", false)
		return true, false
	case *tern.Focus:
		if id, ok := connectionRest(e.ID, prefix); ok && slices.Contains(v.connectionControls(), id) {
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
		rest, ok := connectionRest(e.ID, prefix)
		if !ok {
			return false, false
		}
		if rest == "profile-filter" {
			if e.Len != len(utf16.Encode(c.filter)) {
				return false, false
			}
			from, ok := runeOffset(c.filter, e.From)
			if !ok {
				return false, false
			}
			to, ok := runeOffset(c.filter, e.To)
			if !ok || to < from {
				return false, false
			}
			next := append(append(append([]rune(nil), c.filter[:from]...), []rune(e.Text)...), c.filter[to:]...)
			cursor, ok := runeOffset(next, e.Cursor)
			if !ok {
				return false, false
			}
			c.filter, c.filterCursor, c.control = next, cursor, "profile-filter"
			v.normalizeConnectionControl()
			return true, false
		}
		id, ok := strings.CutPrefix(rest, "field-")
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
		if c.control == "profile-filter" && !s.Busy && !c.picker && c.confirmAction == "" && s.Confirm == "" {
			switch {
			case e.Is("tab"), e.Is("shift+tab"):
				// Fall through to the control cycle below.
			case e.Is("escape"):
				c.filter, c.filterCursor = nil, 0
				v.normalizeConnectionControl()
				return true, false
			case e.Is("enter"):
				if first := v.connectionFirstProfile(); first >= 0 {
					c.control = fmt.Sprintf("profile-%d", first)
				}
				return true, false
			case e.Is("left"):
				c.filterCursor = max(0, c.filterCursor-1)
				return true, false
			case e.Is("right"):
				c.filterCursor = min(len(c.filter), c.filterCursor+1)
				return true, false
			case e.Is("home"):
				c.filterCursor = 0
				return true, false
			case e.Is("end"):
				c.filterCursor = len(c.filter)
				return true, false
			case e.Is("backspace") && c.filterCursor > 0:
				c.filter = append(c.filter[:c.filterCursor-1], c.filter[c.filterCursor:]...)
				c.filterCursor--
				v.normalizeConnectionControl()
				return true, false
			case e.Is("delete") && c.filterCursor < len(c.filter):
				c.filter = append(c.filter[:c.filterCursor], c.filter[c.filterCursor+1:]...)
				v.normalizeConnectionControl()
				return true, false
			case e.Name == "paste" || e.Text != "" && !e.Ctrl && !e.Alt && !e.Meta:
				insert := []rune(strings.ReplaceAll(strings.ReplaceAll(e.Text, "\n", ""), "\r", ""))
				c.filter = append(append(append([]rune(nil), c.filter[:c.filterCursor]...), insert...), c.filter[c.filterCursor:]...)
				c.filterCursor += len(insert)
				v.normalizeConnectionControl()
				return true, false
			default:
				return false, false
			}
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
			if v.snapshot.Native {
				return false, false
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
