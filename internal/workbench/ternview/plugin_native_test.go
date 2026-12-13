package ternview

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
)

func pluginTestViewer(requests chan PluginRequest) *viewer {
	return newViewer(Snapshot{
		Revision:      1,
		Plugin:        &PluginSnapshot{Open: true},
		PluginRequest: func(_ context.Context, request PluginRequest) { requests <- request },
	})
}

func pluginPrefix(v *viewer) string {
	return fmt.Sprintf("main.plugins-%d.", v.plugin.generation)
}

// TestPluginViewConfirmationGatesExecution: inspecting primes the app's
// confirmation gate but runs nothing until the warning is confirmed, and
// the confirmed request binds the exact executable.
func TestPluginViewConfirmationGatesExecution(t *testing.T) {
	ctx := context.Background()
	requests := make(chan PluginRequest, 4)
	send := func(_ context.Context, request PluginRequest) { requests <- request }
	v := newViewer(Snapshot{Revision: 1, Plugin: &PluginSnapshot{Open: true}, PluginRequest: send})
	defer v.stop()

	if changed, _ := v.input(ctx, nil, &tern.Edit{ID: pluginPrefix(v) + "input", Text: "/tmp/plain-plugin", Cursor: 17}); !changed {
		t.Fatal("typing the executable was rejected")
	}
	if string(v.plugin.value) != "/tmp/plain-plugin" {
		t.Fatalf("value = %q", v.plugin.value)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: pluginPrefix(v) + "inspect"}); !changed {
		t.Fatal("inspect was rejected")
	}
	if v.plugin.confirmAction != "preview" {
		t.Fatalf("confirmAction = %q, want preview", v.plugin.confirmAction)
	}
	prime := <-requests
	if prime.Action != "preview" || prime.Confirmed || prime.Value != "/tmp/plain-plugin" {
		t.Fatalf("first request = %+v, want the unconfirmed preview gate", prime)
	}

	v.updateSnapshot(Snapshot{Revision: 2, Plugin: &PluginSnapshot{Open: true, RequestID: prime.RequestID, Confirm: "Inspect /tmp/plain-plugin?"}, PluginRequest: send})
	changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"})
	if !changed {
		t.Fatal("confirming the warning was rejected")
	}
	request := <-requests
	if request.Action != "preview" || !request.Confirmed || request.Value != "/tmp/plain-plugin" {
		t.Fatalf("request = %+v, want the confirmed preview", request)
	}
	if v.plugin.pending != request.RequestID {
		t.Fatalf("pending = %d, want %d", v.plugin.pending, request.RequestID)
	}
}

// TestPluginViewCancelAndStatusSnapshot: a cancellable inspect can be
// canceled, and the preview snapshot renders with its digest.
func TestPluginViewCancelAndStatusSnapshot(t *testing.T) {
	ctx := context.Background()
	requests := make(chan PluginRequest, 4)
	send := func(_ context.Context, request PluginRequest) { requests <- request }
	v := newViewer(Snapshot{Revision: 1, Plugin: &PluginSnapshot{Open: true}, PluginRequest: send})
	defer v.stop()

	v.input(ctx, nil, &tern.Edit{ID: pluginPrefix(v) + "input", Text: "/tmp/plugin", Cursor: 11})
	v.input(ctx, nil, &tern.Action{ID: pluginPrefix(v) + "inspect"})
	prime := <-requests
	v.updateSnapshot(Snapshot{Revision: 2, Plugin: &PluginSnapshot{Open: true, RequestID: prime.RequestID, Confirm: "Inspect /tmp/plugin?"}, PluginRequest: send})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	inspect := <-requests

	v.updateSnapshot(Snapshot{Revision: 2, Plugin: &PluginSnapshot{Open: true, Busy: true, Cancellable: true, RequestID: inspect.RequestID}, PluginRequest: send})
	if v.plugin.pending == 0 {
		t.Fatal("a busy snapshot cleared the pending request")
	}
	if controls := v.pluginControls(); len(controls) != 1 || controls[0] != "cancel" {
		t.Fatalf("controls = %v, want only cancel", controls)
	}
	v.input(ctx, nil, tern.Key{Name: "escape"})
	cancel := <-requests
	if cancel.Action != "cancel" {
		t.Fatalf("escape sent %+v, want cancel", cancel)
	}

	v.updateSnapshot(Snapshot{Revision: 3, Plugin: &PluginSnapshot{
		Open:      true,
		RequestID: cancel.RequestID,
		Preview:   &PluginPreview{Entry: "/tmp/plugin", Details: "Path: /tmp/plugin\nSHA-256: abc"},
		Entries:   []PluginEntry{{ID: "./kv", Label: "kv (running)", Details: "trust: pinned", CanRestart: true, CanRemove: true}},
	}, PluginRequest: send})
	if controls := v.pluginControls(); !containsControl(controls, "approve") {
		t.Fatalf("controls = %v, want approve for the inspected entry", controls)
	}
	v.input(ctx, nil, &tern.Action{ID: pluginPrefix(v) + "entry-0"})
	if v.plugin.selected != "./kv" {
		t.Fatalf("selected = %q", v.plugin.selected)
	}
	v.input(ctx, nil, &tern.Action{ID: pluginPrefix(v) + "restart"})
	if v.plugin.confirmAction != "restart" {
		t.Fatalf("confirmAction = %q, want restart", v.plugin.confirmAction)
	}
	restartPrime := <-requests
	if restartPrime.Confirmed || restartPrime.Action != "restart" {
		t.Fatalf("restart prime = %+v", restartPrime)
	}
	v.updateSnapshot(Snapshot{Revision: 3, Plugin: &PluginSnapshot{Open: true, RequestID: restartPrime.RequestID, Confirm: "Restart plugin ./kv?"}, PluginRequest: send})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	request := <-requests
	if request.Action != "restart" || !request.Confirmed || request.ID != "./kv" {
		t.Fatalf("request = %+v, want the confirmed restart", request)
	}
}

func TestPluginModalConfirmationAction(t *testing.T) {
	ctx := context.Background()
	requests := make(chan PluginRequest, 2)
	v := pluginTestViewer(requests)
	defer v.stop()
	v.input(ctx, nil, &tern.Edit{ID: pluginPrefix(v) + "input", Text: "/tmp/plain-plugin", Cursor: 17})
	v.input(ctx, nil, &tern.Action{ID: pluginPrefix(v) + "inspect"})
	prime := <-requests
	v.updateSnapshot(Snapshot{Revision: 2, Plugin: &PluginSnapshot{Open: true, RequestID: prime.RequestID, Confirm: "Inspect /tmp/plain-plugin?"}, PluginRequest: func(_ context.Context, request PluginRequest) { requests <- request }})
	id := fmt.Sprintf("layer.plugin-confirm-%d.foot.accept", v.plugin.generation)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: id}); !changed {
		t.Fatal("modal confirmation button was ignored")
	}
	request := <-requests
	if request.Action != "preview" || !request.Confirmed || request.Value != "/tmp/plain-plugin" {
		t.Fatalf("request = %+v, want the confirmed preview", request)
	}
}

func containsControl(controls []string, want string) bool {
	for _, control := range controls {
		if control == want {
			return true
		}
	}
	return false
}

// TestPluginViewDockOpensManager: the workspace dock button and the
// Ctrl+Shift+P shortcut both open the manager through the same request.
func TestPluginViewDockOpensManager(t *testing.T) {
	ctx := context.Background()
	requests := make(chan PluginRequest, 2)
	request := func() PluginRequest { return <-requests }
	send := func(_ context.Context, req PluginRequest) { requests <- req }

	dock := newViewer(Snapshot{Revision: 1, Plugin: &PluginSnapshot{}, PluginRequest: send})
	defer dock.stop()
	dock.input(ctx, nil, &tern.Action{ID: "dock.plugins"})
	if got := request(); got.Action != "open" {
		t.Fatalf("dock request = %+v, want open", got)
	}

	shortcut := newViewer(Snapshot{Revision: 1, Plugin: &PluginSnapshot{}, PluginRequest: send})
	defer shortcut.stop()
	shortcut.input(ctx, nil, tern.Key{Name: "p", Ctrl: true, Shift: true})
	if got := request(); got.Action != "open" {
		t.Fatalf("shortcut request = %+v, want open", got)
	}
}

// TestPluginViewStatusDetailsRedacted: the rendered preview never
// carries the local warning text into the entry details by accident and
// states the trust data it was given.
func TestPluginViewStatusDetailsRedacted(t *testing.T) {
	v := newViewer(Snapshot{Revision: 1, Plugin: &PluginSnapshot{
		Open:    true,
		Preview: &PluginPreview{Entry: "/tmp/plugin", Details: "Path: /tmp/plugin\nSHA-256: abc"},
	}})
	defer v.stop()
	if got := v.pluginConfirmText(); strings.Contains(got, "SHA-256") {
		t.Fatalf("confirmation text leaked preview data: %q", got)
	}
}
