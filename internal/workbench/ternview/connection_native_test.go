package ternview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestConnectionSecretsAndFailedRequests(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { requests = append(requests, r) }
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "name", Label: "Name", Value: "old"}, {Key: "password", Label: "Password", Secret: true}, {Key: "tls", Label: "TLS", Value: "off", Options: []string{"off", "on"}}}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connectionAction(ctx, "test")
	if _, ok := requests[0].Values["password"]; ok {
		t.Fatal("untouched password sent")
	}
	next := *state
	next.RequestID = requests[0].RequestID
	next.Message = "test failed"
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	v.connectionAction(ctx, "field-1")
	v.connectionInput(ctx, tern.Key{Name: "paste", Text: "PW42-🐉-VALUE"})
	v.connection.control = "field-2"
	v.connectionInput(ctx, tern.Key{Name: "enter"})
	v.connectionInput(ctx, tern.Key{Name: "down"})
	v.connectionInput(ctx, tern.Key{Name: "enter"})
	change := requests[len(requests)-1]
	if change.Values["password"] != "PW42-🐉-VALUE" || change.Values["tls"] != "on" {
		t.Fatalf("change lost edits: %#v", change.Values)
	}
	next.RequestID, next.Accepted, next.Message = change.RequestID, true, ""
	next.Fields = []ConnectionField{{Key: "name", Label: "Name", Value: "old"}, {Key: "password", Label: "Password", Secret: true}, {Key: "tls", Label: "TLS", Value: "on", Options: []string{"off", "on"}}}
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if v.connection.values["password"] != "PW42-🐉-VALUE" {
		t.Fatal("changing TLS lost password")
	}
	rendered := fmt.Sprintf("%#v", v.connectionView())
	if strings.Contains(rendered, "PW42") {
		t.Fatal("password exposed in native view")
	}
	v.connectionAction(ctx, "save")
	save := requests[len(requests)-1]
	next.RequestID, next.Accepted, next.Message = save.RequestID, false, "save failed"
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if v.connection.values["password"] != "PW42-🐉-VALUE" || v.connection.values["tls"] != "on" {
		t.Fatal("failed save discarded form")
	}
	v.connectionAction(ctx, "clear-secret-1")
	v.connectionAction(ctx, "save")
	cleared := requests[len(requests)-1].Values
	if value, ok := cleared["password"]; !ok || value != "" {
		t.Fatal("clearing saved password was not explicit")
	}
}

func TestConnectionDeleteConfirmationAndStaleProfile(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { requests = append(requests, r) }
	state := &ConnectionSnapshot{Open: true, Selected: 0, Profiles: []ConnectionProfile{{ID: "one", Name: "One"}}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connectionAction(ctx, "delete")
	if len(requests) != 1 || requests[0].Confirmed {
		t.Fatal("delete was not requested for confirmation")
	}
	next := *state
	next.RequestID, next.Accepted, next.Confirm = requests[0].RequestID, true, "Delete One?"
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	confirmID := fmt.Sprintf("layer.connection-confirm-%d.foot.accept", v.connection.generation)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: confirmID}); !changed {
		t.Fatal("modal confirmation button was ignored")
	}
	if len(requests) != 2 || requests[1].Action != "delete" || requests[1].ProfileID != "one" || !requests[1].Confirmed {
		t.Fatalf("delete: %#v", requests)
	}
	oldID := fmt.Sprintf("main.connection-%d.profile-0", v.connection.generation)
	next.RequestID, next.Accepted, next.Confirm = requests[1].RequestID, true, ""
	next.Profiles = []ConnectionProfile{{ID: "two", Name: "Two"}}
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	v.input(ctx, nil, &tern.Action{ID: oldID})
	if len(requests) != 2 {
		t.Fatal("stale profile click selected a different profile")
	}
}

func TestConnectionBusyCancellationAndPin(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { requests = append(requests, r) }
	state := &ConnectionSnapshot{Open: true, Busy: true, Locked: true}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	if _, stop := v.input(ctx, nil, tern.Key{Name: "escape"}); stop {
		t.Fatal("busy escape quit")
	}
	if len(requests) != 1 || requests[0].Action != "cancel" {
		t.Fatal("busy operation was not cancelled")
	}
	next := *state
	next.Busy, next.RequestID = false, requests[0].RequestID
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if _, stop := v.input(ctx, nil, tern.Key{Name: "escape"}); stop {
		t.Fatal("pinned connection screen quit")
	}
	next.Open = false
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if _, stop := v.input(ctx, nil, tern.Key{Name: "escape"}); stop {
		t.Fatal("pinned workspace quit")
	}
}

func TestNativeConnectionEscapeKeepsAppOpen(t *testing.T) {
	ctx := context.Background()
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "name", Label: "Name", Value: "x"}}}
	native := newViewer(Snapshot{Native: true, Connection: state})
	if changed, stop := native.input(ctx, nil, tern.Key{Name: "escape"}); changed || stop {
		t.Fatalf("native connection escape: changed=%t stop=%t", changed, stop)
	}
	handoff := newViewer(Snapshot{Connection: state})
	if _, stop := handoff.input(ctx, nil, tern.Key{Name: "escape"}); !stop {
		t.Fatal("handoff connection escape did not close the surface")
	}
}

func TestConnectionQuitDialog(t *testing.T) {
	ctx := context.Background()
	quits, disconnects := 0, 0
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{
		{Key: "plugin", Label: "Plugin", Value: "sqlite", Options: []string{"sqlite"}},
		{Key: "name", Label: "Name"},
		{Key: "target", Label: "Target*"},
	}}
	v := newViewer(Snapshot{
		Native:            true,
		Connection:        state,
		ConnectionRequest: func(context.Context, ConnectionRequest) {},
		Quit:              func() { quits++ },
		Disconnect:        func() { disconnects++ },
	})
	if v.focusTarget() == "" {
		t.Fatal("connection input was not focused")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "q", Ctrl: true}); !changed || !v.quitDialog {
		t.Fatal("ctrl+q did not open the quit dialog on the connection screen")
	}
	layer, ok := v.connectionView().Layer.(ui.Col)
	if !ok || len(layer.Children) != 1 {
		t.Fatalf("connection quit layer = %#v", v.connectionView().Layer)
	}
	overlay, ok := layer.Children[0].(ui.Overlay)
	if !ok || overlay.Common.Key != "quit-dialog" || !overlay.Modal {
		t.Fatalf("connection quit overlay = %#v", layer.Children[0])
	}
	foot, ok := overlay.Foot.(ui.Row)
	if !ok || len(foot.Children) != 2 {
		t.Fatalf("connection quit foot = %#v", overlay.Foot)
	}
	if quit, ok := foot.Children[0].(ui.Button); !ok || quit.Common.Key != "quit" {
		t.Fatalf("connection quit first button = %#v", foot.Children[0])
	}
	if cancel, ok := foot.Children[1].(ui.Button); !ok || cancel.Common.Key != "cancel" {
		t.Fatalf("connection quit second button = %#v", foot.Children[1])
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "d", Text: "d"}); changed || !v.quitDialog || disconnects != 0 {
		t.Fatalf("d on connection quit dialog: changed=%t dialog=%t disconnects=%d", changed, v.quitDialog, disconnects)
	}
	if got := v.focusTarget(); got != "" {
		t.Fatalf("focus target while quit dialog is open = %q, want empty", got)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.quitDialog {
		t.Fatal("escape did not cancel the quit dialog")
	}
	if v.focusTarget() == "" {
		t.Fatal("connection input focus was not restored after cancel")
	}
	v.input(ctx, nil, tern.Key{Name: "q", Ctrl: true})
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "layer.quit-dialog.foot.quit"}); !changed || v.quitDialog || quits != 1 || disconnects != 0 {
		t.Fatalf("quit: changed=%t dialog=%t quits=%d disconnects=%d", changed, v.quitDialog, quits, disconnects)
	}
}

func TestConnectionToastTracksTestResult(t *testing.T) {
	ctx := context.Background()
	callback := func(context.Context, ConnectionRequest) {}
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{
		{Key: "plugin", Label: "Plugin", Value: "sqlite", Options: []string{"sqlite"}},
		{Key: "target", Label: "Target*", Value: ":memory:"},
	}}
	v := newViewer(Snapshot{Native: true, Connection: state, ConnectionRequest: callback})
	connectionToastRow := func() ui.Row {
		t.Helper()
		nodes, ok := v.connectionView().Main.(tern.Nodes)
		if !ok {
			t.Fatalf("connection main = %#v", v.connectionView().Main)
		}
		for _, el := range nodes {
			row, ok := el.(ui.Row)
			if ok && row.Role == "connection-toast" {
				return row
			}
		}
		t.Fatal("connection toast not rendered")
		return ui.Row{}
	}

	v.connectionSend(ctx, "test", "", false)
	success := *state
	success.RequestID, success.Accepted, success.Message = 1, true, "Connection test succeeded"
	v.updateSnapshot(Snapshot{Native: true, Connection: &success, ConnectionRequest: callback})
	row := connectionToastRow()
	if row.Tone != ui.ToneSuccess || row.Aria != "Connection test succeeded" {
		t.Fatalf("success toast = %#v", row)
	}
	if len(row.Children) != 2 || row.Children[0].(ui.Icon).Name != ui.IconCheck || row.Children[1].(ui.Text).Text != "Connection test succeeded" {
		t.Fatalf("success toast children = %#v", row.Children)
	}
	if v.connectionToastDeadline().IsZero() {
		t.Fatal("success toast has no expiry deadline")
	}

	v.connection.toastUntil = time.Now().Add(-time.Second)
	if deadline := v.connectionToastDeadline(); !deadline.IsZero() {
		t.Fatalf("expired toast deadline = %v", deadline)
	}
	nodes := v.connectionView().Main.(tern.Nodes)
	for _, el := range nodes {
		if row, ok := el.(ui.Row); ok && row.Role == "connection-toast" {
			t.Fatal("expired connection toast still rendered")
		}
	}

	v.connectionSend(ctx, "test", "", false)
	failure := *state
	failure.RequestID, failure.Accepted, failure.Message = 2, false, "Connection test failed"
	v.updateSnapshot(Snapshot{Native: true, Connection: &failure, ConnectionRequest: callback})
	row = connectionToastRow()
	if row.Tone != ui.ToneError || row.Aria != "Connection test failed" {
		t.Fatalf("failure toast = %#v", row)
	}
	if len(row.Children) != 2 || row.Children[0].(ui.Icon).Name != ui.IconXCircle {
		t.Fatalf("failure toast children = %#v", row.Children)
	}
}

func TestConnectionFocusTargetTracksCaret(t *testing.T) {
	ctx := context.Background()
	var req ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { req = r }
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{
		{Key: "plugin", Label: "Plugin", Value: "sqlite", Options: []string{"sqlite", "postgres"}},
		{Key: "name", Label: "Name"},
		{Key: "target", Label: "Target*"},
		{Key: "tls", Label: "TLS", Value: "off", Options: []string{"off", "on"}},
	}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	if v.connection.control != "field-2" {
		t.Fatalf("initial control = %q, want first editable driver field", v.connection.control)
	}
	want := "main.connection-0.form.fields.field-row-2.wrap-2.field-2"
	if got := v.focusTarget(); got != want {
		t.Fatalf("initial focus target = %q, want %q", got, want)
	}
	v.connectionInput(ctx, &tern.Focus{ID: "main.connection-0.profiles.profile-filter"})
	if got := v.focusTarget(); got != "main.connection-0.profiles.profile-filter" {
		t.Fatalf("filter focus target = %q", got)
	}
	v.connectionInput(ctx, &tern.Focus{ID: "main.connection-0.form.fields.field-row-0.wrap-0.field-0"})
	if changed, _ := v.connectionInput(ctx, &tern.Change{ID: "main.connection-0.form.fields.field-row-0.wrap-0.field-0", Value: "postgres"}); !changed {
		t.Fatal("plugin change was ignored")
	}
	next := *state
	next.RequestID, next.Accepted = req.RequestID, true
	next.Fields = []ConnectionField{
		{Key: "plugin", Label: "Plugin", Value: "postgres", Options: []string{"sqlite", "postgres"}},
		{Key: "name", Label: "Name"},
		{Key: "host", Label: "Host"},
		{Key: "port", Label: "Port"},
		{Key: "tls", Label: "TLS", Value: "off", Options: []string{"off", "on"}},
	}
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if v.connection.control != "field-0" {
		t.Fatalf("control after plugin change = %q, want plugin field kept", v.connection.control)
	}
	if got := v.focusTarget(); got != "" {
		t.Fatalf("focus target after plugin change = %q, want no caret on a select", got)
	}
	if rendered := fmt.Sprintf("%#v", v.connectionView()); !strings.Contains(rendered, `Role:"connection-field-focused"`) {
		t.Fatal("select lost its visible keyboard focus after plugin change")
	}
}

func connectionKeyboardSnapshot() *ConnectionSnapshot {
	return &ConnectionSnapshot{
		Open:     true,
		Selected: 0,
		Profiles: []ConnectionProfile{
			{ID: "profile-sqlite", Name: "Local SQLite", Driver: "sqlite"},
			{ID: "profile-postgres", Name: "Local Postgres", Driver: "postgres"},
			{ID: "profile-mysql", Name: "Office MySQL", Driver: "mysql"},
		},
		Fields: []ConnectionField{
			{Key: "plugin", Label: "Plugin", Value: "sqlite", Options: []string{"sqlite", "postgres"}},
			{Key: "name", Label: "Name"},
			{Key: "target", Label: "Target"},
			{Key: "tls", Label: "TLS", Value: "off", Options: []string{"off", "on"}},
		},
	}
}

func TestConnectionFilterKeepsFocusAcrossEdits(t *testing.T) {
	ctx := context.Background()
	state := connectionKeyboardSnapshot()
	v := newViewer(Snapshot{Connection: state})
	v.connectionInput(ctx, &tern.Focus{ID: "main.connection-0.profiles.profile-filter"})
	id := "main.connection-0.profiles.profile-filter"
	if changed, _ := v.connectionInput(ctx, &tern.Edit{ID: id, From: 0, To: 0, Text: "o", Cursor: 1}); !changed {
		t.Fatal("first filter edit ignored")
	}
	if changed, _ := v.connectionInput(ctx, &tern.Edit{ID: id, Len: 1, From: 1, To: 1, Text: "ff", Cursor: 3}); !changed {
		t.Fatal("second filter edit ignored")
	}
	if got := v.connection.control; got != "profile-filter" {
		t.Fatalf("filter control after edits = %q, want profile-filter", got)
	}
	if got := string(v.connection.filter); got != "off" {
		t.Fatalf("filter = %q, want off", got)
	}
	for i := range state.Profiles {
		want := i == 2
		if got := v.connectionProfileMatches(i); got != want {
			t.Fatalf("profile %d match = %t, want %t", i, got, want)
		}
	}
	if got := v.focusTarget(); got != id {
		t.Fatalf("filter focus target = %q, want %q", got, id)
	}
}

func TestConnectionKeyboardFocusRolesAndProfileNavigation(t *testing.T) {
	ctx := context.Background()
	state := connectionKeyboardSnapshot()
	callback := func(context.Context, ConnectionRequest) {}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	if v.connection.control != "profile-0" {
		t.Fatalf("initial control = %q, want selected profile", v.connection.control)
	}
	view := fmt.Sprintf("%#v", v.connectionView())
	if !strings.Contains(view, "connection-control-focused") {
		t.Fatal("focused profile has no visible focus role")
	}
	if !strings.Contains(view, "● Local SQLite") {
		t.Fatal("selected profile has no marker distinct from keyboard focus")
	}
	v.connection.control = "field-0"
	if view := fmt.Sprintf("%#v", v.connectionView()); !strings.Contains(view, "connection-field-focused") {
		t.Fatal("focused select has no visible focus role")
	}

	v.connectionInput(ctx, tern.Key{Name: "/"})
	if v.connection.control != "profile-filter" {
		t.Fatalf("slash focus control = %q, want profile-filter", v.connection.control)
	}
	v.connection.control = "profile-0"
	v.connectionInput(ctx, tern.Key{Name: "down"})
	v.connectionInput(ctx, tern.Key{Name: "down"})
	if v.connection.control != "profile-2" {
		t.Fatalf("down navigation = %q, want profile-2", v.connection.control)
	}
	v.connectionInput(ctx, tern.Key{Name: "down"})
	if v.connection.control != "new" {
		t.Fatalf("down at last profile = %q, want new", v.connection.control)
	}
	v.connectionInput(ctx, tern.Key{Name: "up"})
	if v.connection.control != "profile-2" {
		t.Fatalf("up navigation = %q, want profile-2", v.connection.control)
	}
	v.connectionInput(ctx, tern.Key{Name: "tab"})
	tabs := v.connectionTabControls()
	if len(tabs) < 2 || v.connection.control != tabs[1] {
		t.Fatalf("tab left profiles at %q, want first form control %q", v.connection.control, tabs)
	}
	v.connectionInput(ctx, tern.Key{Name: "tab", Shift: true})
	if got := v.connection.control; got != "profile-filter" {
		t.Fatalf("shift+tab from first form control = %q, want profile-filter", got)
	}
	v.connectionInput(ctx, tern.Key{Name: "tab", Shift: true})
	if got := v.connection.control; got != tabs[len(tabs)-1] {
		t.Fatalf("shift+tab from profile filter = %q, want last form control %q", got, tabs[len(tabs)-1])
	}
}

func TestConnectionQuickConnectAndShortcuts(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	state := connectionKeyboardSnapshot()
	callback := func(_ context.Context, request ConnectionRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connection.control = "profile-1"
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter", Ctrl: true}); !changed {
		t.Fatal("ctrl+enter on profile was ignored")
	}
	if len(requests) != 1 || requests[0].Action != "connect-profile" || requests[0].ProfileID != "profile-postgres" {
		t.Fatalf("quick connect request = %#v", requests)
	}

	requests = nil
	state.Accepted, state.RequestID = true, 1
	v.connection.pending, v.connection.pendingAction, v.connection.pendingProfile = 0, "", ""
	v.connection.control = "field-3"
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.selectControl != "field-3" {
		t.Fatalf("down on select did not open the menu: changed=%t control=%q open=%q", changed, v.connection.control, v.connection.selectControl)
	}
	if len(requests) != 0 {
		t.Fatalf("opening select sent change: %#v", requests)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.selectActive != "on" {
		t.Fatalf("down in open select: changed=%t active=%q", changed, v.connection.selectActive)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter to confirm select was ignored")
	}
	if len(requests) != 1 || requests[0].Action != "change" || requests[0].Values["tls"] != "on" {
		t.Fatalf("select commit request = %#v", requests)
	}
	requests = nil
	state.Accepted, state.RequestID = true, 2
	v.connection.pending = 0
	v.connection.control = "field-2"
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "s", Ctrl: true}); !changed {
		t.Fatal("ctrl+s ignored")
	}
	if len(requests) != 1 || requests[0].Action != "save" {
		t.Fatalf("ctrl+s request = %#v", requests)
	}
}

func TestConnectionHelpMentionsKeyboardFlows(t *testing.T) {
	state := connectionKeyboardSnapshot()
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: func(context.Context, ConnectionRequest) {}})
	rendered := fmt.Sprintf("%#v", v.helpOverlay())
	if !strings.Contains(rendered, "Ctrl+Enter connect") || !strings.Contains(rendered, "/ filter") {
		t.Fatal("connection help is missing keyboard guidance")
	}
}

func TestConnectionQuickConnectConfirmationSendsProfile(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	state := connectionKeyboardSnapshot()
	callback := func(_ context.Context, request ConnectionRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connection.control = "profile-0"
	v.connectionInput(ctx, tern.Key{Name: "enter", Ctrl: true})
	if len(requests) != 1 || requests[0].Action != "connect-profile" || requests[0].ProfileID != "profile-sqlite" {
		t.Fatalf("quick connect request = %#v", requests)
	}
	next := *state
	next.RequestID, next.Accepted = requests[0].RequestID, true
	next.Confirm = "Connect using these settings?"
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if v.connection.control != "confirm" || v.connection.confirmAction != "connect-profile" || v.connection.confirmProfile != "profile-sqlite" {
		t.Fatalf("confirmation state = control %q action %q profile %q", v.connection.control, v.connection.confirmAction, v.connection.confirmProfile)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed {
		t.Fatal("confirm key ignored")
	}
	if len(requests) != 2 || requests[1].Action != "connect-profile" || requests[1].ProfileID != "profile-sqlite" || !requests[1].Confirmed {
		t.Fatalf("confirmed quick connect request = %#v", requests)
	}
	if v.connection.control != "profile-0" {
		t.Fatalf("focus after confirmation = %q, want profile-0", v.connection.control)
	}
}

func TestConnectionProfileEnterConnectsSearchAndEdit(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	state := connectionKeyboardSnapshot()
	callback := func(_ context.Context, request ConnectionRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})

	v.connectionInput(ctx, &tern.Focus{ID: "main.connection-0.profiles.profile-0"})
	if v.connection.control != "profile-0" {
		t.Fatalf("focus control = %q, want profile-0", v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "j", Text: "j"}); !changed || v.connection.control != "profile-1" {
		t.Fatalf("j navigation: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter on profile was ignored")
	}
	if len(requests) != 1 || requests[0].Action != "connect-profile" || requests[0].ProfileID != "profile-postgres" {
		t.Fatalf("enter quick connect = %#v", requests)
	}

	v.connection.pending, v.connection.pendingAction, requests = 0, "", nil
	v.connection.control = "profile-2"
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "e", Text: "e"}); !changed {
		t.Fatal("e on profile was ignored")
	}
	if len(requests) != 1 || requests[0].Action != "select" || requests[0].ProfileID != "profile-mysql" {
		t.Fatalf("edit load request = %#v", requests)
	}
	next := *state
	next.Selected = 2
	next.RequestID, next.Accepted = requests[0].RequestID, true
	next.Fields = []ConnectionField{
		{Key: "plugin", Label: "Plugin", Value: "mysql", Options: []string{"sqlite", "postgres", "mysql"}},
		{Key: "name", Label: "Name", Value: "Office MySQL"},
		{Key: "target", Label: "Target", Value: "office"},
		{Key: "tls", Label: "TLS", Value: "off", Options: []string{"off", "on"}},
	}
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if got := v.connection.control; got != "field-2" {
		t.Fatalf("control after edit load = %q, want field-2", got)
	}

	v.connection.control = "profile-filter"
	v.connection.filter, v.connection.filterCursor, requests = nil, 0, nil
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "o", Text: "office"}); !changed {
		t.Fatal("filter typing ignored")
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter in non-empty filter ignored")
	}
	if len(requests) != 1 || requests[0].Action != "connect-profile" || requests[0].ProfileID != "profile-mysql" {
		t.Fatalf("search enter connected wrong profile: %#v", requests)
	}

	v.connection.pending, v.connection.pendingAction, requests = 0, "", nil
	v.connection.control, v.connection.filter, v.connection.filterCursor = "profile-filter", []rune("missing"), 7
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter with no matches was ignored")
	}
	if len(requests) != 0 {
		t.Fatalf("search enter with no match connected: %#v", requests)
	}

	v.connection.control = "profile-0"
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "n", Text: "n"}); !changed {
		t.Fatal("n on profile was ignored")
	}
	if len(requests) != 1 || requests[0].Action != "new" {
		t.Fatalf("n request = %#v", requests)
	}
}

func TestConnectionSelectMenuKeyboardAndPointer(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	state := connectionKeyboardSnapshot()
	callback := func(_ context.Context, request ConnectionRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connection.control = "field-0"

	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed || v.connection.selectControl != "field-0" {
		t.Fatalf("enter did not open select: changed=%t open=%q", changed, v.connection.selectControl)
	}
	if len(requests) != 0 || v.connection.values["plugin"] != "sqlite" {
		t.Fatalf("opening select changed value or sent request: value=%q requests=%#v", v.connection.values["plugin"], requests)
	}
	if rendered := fmt.Sprintf("%#v", v.connectionView()); !strings.Contains(rendered, "Open:true") {
		t.Fatal("open select is not rendered open")
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.selectActive != "postgres" {
		t.Fatalf("down in select: changed=%t active=%q", changed, v.connection.selectActive)
	}
	if rendered := fmt.Sprintf("%#v", v.connectionView()); !strings.Contains(rendered, `Active:"postgres"`) {
		t.Fatal("open select does not render the highlighted option")
	}
	if len(requests) != 0 || v.connection.values["plugin"] != "sqlite" {
		t.Fatalf("highlighting an option changed value or sent request: value=%q requests=%#v", v.connection.values["plugin"], requests)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "escape"}); !changed || v.connection.selectControl != "" || v.connection.values["plugin"] != "sqlite" {
		t.Fatalf("escape did not close select: changed=%t open=%q value=%q", changed, v.connection.selectControl, v.connection.values["plugin"])
	}
	if len(requests) != 0 {
		t.Fatalf("escape sent request: %#v", requests)
	}

	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.selectControl != "field-0" || v.connection.selectActive != "sqlite" {
		t.Fatalf("closed down did not open select: changed=%t open=%q active=%q", changed, v.connection.selectControl, v.connection.selectActive)
	}
	v.connectionInput(ctx, tern.Key{Name: "down"})
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed || v.connection.selectControl != "" {
		t.Fatalf("enter did not commit select: changed=%t open=%q", changed, v.connection.selectControl)
	}
	if len(requests) != 1 || requests[0].Action != "change" || requests[0].Values["plugin"] != "postgres" {
		t.Fatalf("select commit request = %#v", requests)
	}
	next := *state
	next.RequestID, next.Accepted = requests[0].RequestID, true
	next.Fields = []ConnectionField{
		{Key: "plugin", Label: "Plugin", Value: "postgres", Options: []string{"sqlite", "postgres"}},
		{Key: "name", Label: "Name"},
		{Key: "target", Label: "Target", Value: "office"},
		{Key: "tls", Label: "TLS", Value: "off", Options: []string{"off", "on"}},
	}
	v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
	if v.connection.control != "field-0" {
		t.Fatalf("select commit moved focus to %q", v.connection.control)
	}

	id := fmt.Sprintf("main.connection-%d.field-0", v.connection.generation)
	if changed, _ := v.connectionInput(ctx, &tern.Toggle{ID: id, Open: true}); !changed || v.connection.selectControl != "field-0" {
		t.Fatalf("pointer toggle open failed: changed=%t open=%q", changed, v.connection.selectControl)
	}
	requests = nil
	if changed, _ := v.connectionInput(ctx, &tern.Change{ID: id, Value: "sqlite"}); !changed {
		t.Fatal("pointer select change was ignored")
	}
	if v.connection.selectControl != "" || v.connection.values["plugin"] != "sqlite" {
		t.Fatalf("pointer change left open=%q value=%q", v.connection.selectControl, v.connection.values["plugin"])
	}
	if len(requests) != 1 || requests[0].Action != "change" || requests[0].Values["plugin"] != "sqlite" {
		t.Fatalf("pointer select request = %#v", requests)
	}
}

func TestConnectionSQLitePickerFilterAndEscape(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"alpha.db", "beta.db"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "target", Label: "SQLite file", Value: filepath.Join(dir, "old.db"), Picker: true}}}
	v := newViewer(Snapshot{Connection: state})
	ctx := context.Background()
	v.connectionAction(ctx, "pick-file")
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "/", Text: "/"}); !changed || v.connection.control != "picker-filter" {
		t.Fatalf("slash in picker: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "a", Text: "alpha"}); !changed {
		t.Fatal("picker filter typing ignored")
	}
	entries := v.connectionPickerEntries()
	if len(entries) != 1 || entries[0].Name() != "alpha.db" {
		t.Fatalf("filtered picker entries = %#v", entries)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "escape"}); !changed || !v.connection.picker || len(v.connection.pickerFilter) != 0 {
		t.Fatalf("first escape: changed=%t picker=%t filter=%q", changed, v.connection.picker, string(v.connection.pickerFilter))
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "escape"}); !changed || v.connection.picker || v.connection.control != "pick-file" {
		t.Fatalf("second escape: changed=%t picker=%t control=%q", changed, v.connection.picker, v.connection.control)
	}

	v.connectionAction(ctx, "pick-file")
	pickerID := fmt.Sprintf("main.connection-%d.form.picker-filter", v.connection.generation)
	if changed, _ := v.connectionInput(ctx, &tern.Focus{ID: pickerID}); !changed {
		t.Fatal("picker filter focus ignored")
	}
	if changed, _ := v.connectionInput(ctx, &tern.Edit{ID: pickerID, From: 0, To: 0, Text: "beta", Cursor: 4}); !changed {
		t.Fatal("picker filter edit ignored")
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.control != "picker-parent" {
		t.Fatalf("down from filter: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.control != "picker-0" {
		t.Fatalf("down to entry: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "up"}); !changed || v.connection.control != "picker-parent" {
		t.Fatalf("up to parent: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "up"}); !changed || v.connection.control != "picker-filter" {
		t.Fatalf("up to filter: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter on filtered picker ignored")
	}
	if v.connection.picker || v.connection.values["target"] != filepath.Join(dir, "beta.db") {
		t.Fatalf("picked %q, picker=%t", v.connection.values["target"], v.connection.picker)
	}
}

func TestConnectionConfirmationArrowKeys(t *testing.T) {
	ctx := context.Background()
	state := connectionKeyboardSnapshot()
	state.Confirm = "Connect?"
	v := newViewer(Snapshot{Connection: state})
	v.connection.control = "confirm"
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "down"}); !changed || v.connection.control != "cancel-confirm" {
		t.Fatalf("down on confirmation: changed=%t control=%q", changed, v.connection.control)
	}
	if changed, _ := v.connectionInput(ctx, tern.Key{Name: "up"}); !changed || v.connection.control != "confirm" {
		t.Fatalf("up on confirmation: changed=%t control=%q", changed, v.connection.control)
	}
}

func TestConnectionSQLitePicker(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "database.db"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "target", Label: "SQLite file", Value: filepath.Join(dir, "old.db"), Picker: true}}}
	v := newViewer(Snapshot{Connection: state})
	v.connectionAction(context.Background(), "pick-file")
	if changed, _ := v.connectionInput(context.Background(), tern.Key{Name: "down"}); !changed || v.connection.control != "picker-0" {
		t.Fatalf("picker down navigation: changed=%t control=%q", changed, v.connection.control)
	}
	for i, entry := range v.connection.entries {
		if entry.Name() == "database.db" {
			v.connectionAction(context.Background(), fmt.Sprintf("picker-%d", i))
			break
		}
	}
	if got := v.connection.values["target"]; got != filepath.Join(dir, "database.db") {
		t.Fatalf("picked %q", got)
	}
	if !v.connection.secretEdited["target"] {
		t.Fatal("selected secret target would be omitted")
	}
}
