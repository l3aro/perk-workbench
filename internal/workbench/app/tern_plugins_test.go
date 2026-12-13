package app

import (
	"context"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/database/plugin"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

// nativePluginRequest drives one native manager request with the next
// request identity.
func nativePluginRequest(t *testing.T, model *Model, request ternview.PluginRequest) Model {
	t.Helper()
	request.RequestID = model.ternActive.plugins.requestID + 1
	updated, _ := model.Update(ternPluginRequestMsg{session: model.ternActive.id, ctx: context.Background(), request: request})
	return updated.(Model)
}

// TestNativePluginConfirmationGatesInspectAndApprove: executing the
// untrusted executable requires an explicit confirmation bound to the
// exact executable, and approval requires the preview that was shown.
func TestNativePluginConfirmationGatesInspectAndApprove(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PERK_PLUGIN_MANAGER_NAME", "nativeplugin")
	snapshotAppConfig(t)
	helper := setupManagerHelper(t)
	model := readyModel(t)
	ternTestSession(&model)

	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "open"})
	if snapshot := model.ternPluginSnapshot(); snapshot == nil || !snapshot.Open {
		t.Fatal("open did not open the manager")
	}

	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "preview", Value: helper})
	preview := model.ternPluginSnapshot()
	if preview.Busy || preview.Preview != nil || !strings.Contains(preview.Confirm, "runs the executable") {
		t.Fatalf("unconfirmed preview = %+v, want a warning and no execution", preview)
	}

	// A confirmed request for different bytes cannot reuse that warning.
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "preview", Value: helper + "-other", Confirmed: true})
	if preview := model.ternPluginSnapshot(); preview.Busy || !strings.Contains(preview.Confirm, "runs the executable") {
		t.Fatalf("mismatched confirmation = %+v, want a fresh warning", preview)
	}

	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "preview", Value: helper})
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "preview", Value: helper, Confirmed: true})
	preview = model.ternPluginSnapshot()
	if !preview.Busy || !preview.Cancellable {
		t.Fatalf("confirmed preview = %+v, want a cancellable inspect", preview)
	}

	result := model.pluginPreviewCmdContext(context.Background(), helper)()
	message, ok := result.(pluginPreviewMsg)
	if !ok || message.err != nil {
		t.Fatalf("preview result = %#v", result)
	}
	updated, _ := model.Update(ternPluginResultMsg{session: model.ternActive.id, operation: model.ternActive.plugins.operation, requestID: preview.RequestID, result: message})
	model = updated.(Model)
	preview = model.ternPluginSnapshot()
	if preview.Busy || preview.Cancellable || preview.Preview == nil || preview.Preview.Entry != helper {
		t.Fatalf("preview snapshot = %+v, want the inspected preview", preview)
	}
	if !strings.Contains(preview.Preview.Details, message.preview.SHA256) {
		t.Fatalf("preview details = %q, want the digest", preview.Preview.Details)
	}

	// Approving needs its own confirmation bound to the previewed entry.
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "approve", ID: helper})
	if confirm := model.ternPluginSnapshot().Confirm; !strings.Contains(confirm, "Enable") {
		t.Fatalf("unconfirmed approve = %q, want a warning", confirm)
	}
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "approve", ID: helper + "-other", Confirmed: true})
	if confirm := model.ternPluginSnapshot().Confirm; !strings.Contains(confirm, "Enable") {
		t.Fatalf("mismatched approve = %q, want a fresh warning", confirm)
	}
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "approve", ID: helper})
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "approve", ID: helper, Confirmed: true})
	preview = model.ternPluginSnapshot()
	if !preview.Busy {
		t.Fatal("confirmed approve did not start the re-verification")
	}

	// The approve result persists the descriptor globally.
	updated, _ = model.Update(ternPluginResultMsg{
		session:   model.ternActive.id,
		operation: model.ternActive.plugins.operation,
		requestID: preview.RequestID,
		result:    pluginApproveMsg{path: helper, plugins: []PluginConfig{{Path: helper, SHA256: message.preview.SHA256}}},
	})
	model = updated.(Model)
	if len(appConfig.Plugins) != 1 || appConfig.Plugins[0].Path != helper {
		t.Fatalf("appConfig.Plugins = %+v, want the approved descriptor", appConfig.Plugins)
	}
	if got := model.ternPluginSnapshot().Message; !strings.Contains(got, "restart required") {
		t.Fatalf("message = %q, want the restart notice", got)
	}
}

// TestNativePluginStaleRequestsAndRestartGate: an older request identity
// never mutates the manager, and restarting a plugin requires a
// confirmation bound to that entry.
func TestNativePluginStaleRequestsAndRestartGate(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := readyModel(t)
	ternTestSession(&model)
	control := &fakePluginControl{statuses: []plugin.Status{statusFixture()}}
	model.SetPluginControl(control)

	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "open"})
	updated, _ := model.Update(ternPluginRequestMsg{session: model.ternActive.id, ctx: context.Background(), request: ternview.PluginRequest{Action: "close", RequestID: 0}})
	model = updated.(Model)
	if !model.ternPluginSnapshot().Open {
		t.Fatal("stale request closed the manager")
	}

	snapshot := model.ternPluginSnapshot()
	if len(snapshot.Entries) != 1 || snapshot.Entries[0].ID != "./kv" || !snapshot.Entries[0].CanRestart {
		t.Fatalf("entries = %+v, want the live restartable entry", snapshot.Entries)
	}

	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "restart", ID: "./kv"})
	if confirm := model.ternPluginSnapshot().Confirm; !strings.Contains(confirm, "Restart plugin ./kv") {
		t.Fatalf("unconfirmed restart = %q, want a warning", confirm)
	}
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "restart", ID: "./other", Confirmed: true})
	if snapshot := model.ternPluginSnapshot(); snapshot.Busy || !strings.Contains(snapshot.Confirm, "Restart plugin ./other") {
		t.Fatalf("mismatched restart = %+v, want no execution", snapshot)
	}
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "cancel-confirm"})
	if confirm := model.ternPluginSnapshot().Confirm; confirm != "" {
		t.Fatalf("cancel-confirm left warning %q", confirm)
	}
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "restart", ID: "./kv"})
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "restart", ID: "./kv", Confirmed: true})
	if !model.ternPluginSnapshot().Busy {
		t.Fatal("confirmed restart did not start")
	}
}

// TestNativePluginApproveRejectsMissingPreview: a confirmed approve
// cannot pin anything unless the manager holds that exact preview.
func TestNativePluginApproveRejectsMissingPreview(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := readyModel(t)
	ternTestSession(&model)
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "open"})
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "approve", ID: "/tmp/missing"})
	model = nativePluginRequest(t, &model, ternview.PluginRequest{Action: "approve", ID: "/tmp/missing", Confirmed: true})
	snapshot := model.ternPluginSnapshot()
	if snapshot.Busy || snapshot.Preview != nil || !strings.Contains(snapshot.Message, "Preview changed") {
		t.Fatalf("approve without preview = %+v, want a refusal", snapshot)
	}
}
