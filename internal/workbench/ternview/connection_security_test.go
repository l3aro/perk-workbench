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

func TestConnectionURLFieldsMaskedBeforeBackendSeesCredentials(t *testing.T) {
	for _, key := range []string{"target", "database"} {
		t.Run(key, func(t *testing.T) {
			ctx := context.Background()
			var req ConnectionRequest
			callback := func(_ context.Context, r ConnectionRequest) { req = r }
			state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: key, Label: "URL"}, {Key: "tls", Value: "off", Options: []string{"off", "on"}}}}
			v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
			v.connectionAction(ctx, "field-0")
			value := "mongodb://user:password@example"
			v.connectionInput(ctx, tern.Key{Name: "paste", Text: value})
			if strings.Contains(fmt.Sprintf("%#v", v.connectionView()), "password") {
				t.Fatal("credentials visible before request")
			}
			v.connectionAction(ctx, "field-1")
			next := *state
			next.RequestID, next.Accepted = req.RequestID, true
			next.Fields = []ConnectionField{{Key: key, Label: "URL", Secret: true}, {Key: "tls", Value: "on", Options: []string{"off", "on"}}}
			v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
			v.connectionAction(ctx, "save")
			if req.Values[key] != value {
				t.Fatal("credential URL omitted after backend marked it secret")
			}
		})
	}
}

func TestConnectionDeletedProfileClearsDraftAndSecrets(t *testing.T) {
	ctx := context.Background()
	var req ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { req = r }
	state := &ConnectionSnapshot{Open: true, Selected: 0, Profiles: []ConnectionProfile{{ID: "one"}}, Fields: []ConnectionField{{Key: "name", Value: "old"}, {Key: "password", Secret: true}}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connectionAction(ctx, "field-1")
	v.connectionInput(ctx, tern.Key{Name: "paste", Text: "secret"})
	v.connectionAction(ctx, "delete")
	confirm := *state
	confirm.RequestID, confirm.Accepted, confirm.Confirm = req.RequestID, true, "Delete?"
	v.updateSnapshot(Snapshot{Connection: &confirm, ConnectionRequest: callback})
	v.connectionAction(ctx, "confirm")
	result := confirm
	result.RequestID, result.Confirm, result.Profiles = req.RequestID, "", nil
	result.Fields = []ConnectionField{{Key: "name", Value: ""}, {Key: "password", Secret: true}}
	v.updateSnapshot(Snapshot{Connection: &result, ConnectionRequest: callback})
	v.connectionAction(ctx, "save")
	if req.Values["name"] != "" {
		t.Fatal("deleted profile name survived")
	}
	if _, ok := req.Values["password"]; ok {
		t.Fatal("deleted profile secret survived")
	}
}

func TestConnectionConfirmationRejectsStaleActions(t *testing.T) {
	ctx := context.Background()
	var reqs []ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { reqs = append(reqs, r) }
	state := &ConnectionSnapshot{Open: true, Selected: 0, Profiles: []ConnectionProfile{{ID: "one"}}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connectionAction(ctx, "delete")
	first := *state
	first.RequestID, first.Accepted, first.Confirm = reqs[len(reqs)-1].RequestID, true, "Delete?"
	v.updateSnapshot(Snapshot{Connection: &first, ConnectionRequest: callback})
	stale := fmt.Sprintf("main.connection-%d.confirm", v.connection.generation)
	v.connectionAction(ctx, "cancel-confirm")
	cleared := first
	cleared.RequestID, cleared.Confirm = reqs[len(reqs)-1].RequestID, ""
	v.updateSnapshot(Snapshot{Connection: &cleared, ConnectionRequest: callback})
	v.connectionAction(ctx, "delete")
	second := cleared
	second.RequestID, second.Confirm = reqs[len(reqs)-1].RequestID, "Delete?"
	v.updateSnapshot(Snapshot{Connection: &second, ConnectionRequest: callback})
	before := len(reqs)
	v.connectionInput(ctx, &tern.Action{ID: stale})
	if len(reqs) != before {
		t.Fatal("stale confirmation approved later dialog")
	}
}

func TestConnectionInsecureTestConfirmationPreservesActionAndValues(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { requests = append(requests, r) }
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "host", Value: "remote"}, {Key: "password", Secret: true}}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connectionAction(ctx, "field-1")
	v.connectionInput(ctx, tern.Key{Name: "paste", Text: "secret"})
	v.connectionAction(ctx, "test")
	warning := *state
	warning.RequestID, warning.Accepted, warning.Confirm = requests[0].RequestID, true, "TLS is disabled. Continue?"
	v.updateSnapshot(Snapshot{Connection: &warning, ConnectionRequest: callback})
	stale := fmt.Sprintf("main.connection-%d.confirm", v.connection.generation)
	v.connectionAction(ctx, "confirm")
	if len(requests) != 2 || requests[1].Action != "test" || !requests[1].Confirmed || requests[1].Values["password"] != "secret" {
		t.Fatal("confirmation changed test request")
	}
	repeated := warning
	repeated.RequestID = requests[1].RequestID
	v.updateSnapshot(Snapshot{Connection: &repeated, ConnectionRequest: callback})
	before := len(requests)
	v.connectionInput(ctx, &tern.Action{ID: stale})
	if len(requests) != before {
		t.Fatal("old warning action approved a subsequent confirmation")
	}
}

func TestConnectionDraftSurvivesCloseAndClearsOldError(t *testing.T) {
	ctx := context.Background()
	var req ConnectionRequest
	callback := func(_ context.Context, r ConnectionRequest) { req = r }
	state := &ConnectionSnapshot{Open: true, Connected: true, Message: "invalid", Fields: []ConnectionField{{Key: "name", Value: "old"}}}
	v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
	v.connectionAction(ctx, "field-0")
	v.connectionInput(ctx, tern.Key{Name: "paste", Text: "new"})
	if strings.Contains(fmt.Sprintf("%#v", v.connectionView()), "invalid") {
		t.Fatal("stale validation error still shown")
	}
	v.connectionAction(ctx, "close")
	closed := *state
	closed.Open, closed.RequestID, closed.Accepted = false, req.RequestID, true
	v.updateSnapshot(Snapshot{Connection: &closed, ConnectionRequest: callback})
	v.connectionSend(ctx, "open", "", false)
	reopened := closed
	reopened.Open, reopened.RequestID = true, req.RequestID
	v.updateSnapshot(Snapshot{Connection: &reopened, ConnectionRequest: callback})
	if v.connection.values["name"] != "oldnew" {
		t.Fatal("close lost unsent draft")
	}
}

func TestConnectionTransitionsRejectPendingEdits(t *testing.T) {
	for _, action := range []string{"select", "new", "change"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			var request ConnectionRequest
			callback := func(_ context.Context, r ConnectionRequest) { request = r }
			state := &ConnectionSnapshot{
				Open: true, Profiles: []ConnectionProfile{{ID: "other"}},
				Fields: []ConnectionField{
					{Key: "host", Value: "old"},
					{Key: "plugin", Value: "one", Options: []string{"one", "two"}},
					{Key: "port", Value: "111"},
				},
			}
			v := newViewer(Snapshot{Connection: state, ConnectionRequest: callback})
			v.connectionAction(ctx, "field-0")
			switch action {
			case "select":
				v.connectionAction(ctx, "profile-0")
			case "new":
				v.connectionAction(ctx, "new")
			case "change":
				v.connection.control = "field-1"
				v.connectionInput(ctx, &tern.Change{ID: fmt.Sprintf("main.connection-%d.field-1", v.connection.generation), Value: "two"})
			}
			v.connection.control = "field-0"
			v.connection.cursor = 3
			v.connectionInput(ctx, tern.Key{Name: "paste", Text: "!"})
			id := fmt.Sprintf("main.connection-%d.field-0", v.connection.generation)
			v.connectionInput(ctx, &tern.Edit{ID: id, Len: 3, From: 3, To: 3, Text: "!", Cursor: 4})
			if v.connection.values["host"] != "old" {
				t.Fatal("accepted an edit while changing profile or plugin")
			}
			next := *state
			next.Accepted, next.RequestID = true, request.RequestID
			next.Fields = []ConnectionField{
				{Key: "host", Value: "fresh"},
				{Key: "plugin", Value: "two", Options: []string{"one", "two"}},
				{Key: "port", Value: "222"},
			}
			v.updateSnapshot(Snapshot{Connection: &next, ConnectionRequest: callback})
			if v.connection.values["host"] != "fresh" || v.connection.values["port"] != "222" {
				t.Fatalf("transition response lost: %#v", v.connection.values)
			}
		})
	}
}

func TestConnectionPickerSymlinkAndUnreadableDirectory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(child, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	state := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "target", Value: filepath.Join(dir, "old.db"), Picker: true}}}
	v := newViewer(Snapshot{Connection: state})
	v.connectionAction(ctx, "pick-file")
	for i, entry := range v.connection.entries {
		if entry.Name() == "link" {
			v.connectionAction(ctx, fmt.Sprintf("picker-%d", i))
			break
		}
	}
	if !v.connection.picker || v.connection.directory != filepath.Join(dir, "link") {
		t.Fatal("symlink directory was selected as a file")
	}
	missing := filepath.Join(dir, "missing")
	v.connectionPicker(missing)
	if !v.connection.picker || v.connection.directory != missing || v.connection.pickerError == "" {
		t.Fatal("picker hid inaccessible directory error")
	}
}
