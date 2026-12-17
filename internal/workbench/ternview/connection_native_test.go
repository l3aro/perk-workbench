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
	v.connectionAction(ctx, "field-2")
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
	if v.connection.control != "field-2" {
		t.Fatalf("control after plugin change = %q, want host field", v.connection.control)
	}
	want = fmt.Sprintf("main.connection-%d.form.fields.field-row-2.wrap-2.field-2", v.connection.generation)
	if got := v.focusTarget(); got != want {
		t.Fatalf("focus target after plugin change = %q, want %q", got, want)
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
