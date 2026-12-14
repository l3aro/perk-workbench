package ternview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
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
