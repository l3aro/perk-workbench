package ternview

import (
	"context"
	"strings"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// databaseSwitchState tracks one explicit PostgreSQL database switch from
// confirmation through acknowledgement. PostgreSQL can only address objects
// in the connected database, so switching reconnects to the selected root's
// database on the same server.
type databaseSwitchState struct {
	target     string
	confirming bool
	pending    bool
	requestID  uint64
	observed   bool
	observedID uint64
}

// isNoncurrentPostgresDatabase reports whether item is a PostgreSQL database
// root other than the connected database. Without a known connected database
// the viewer cannot tell the roots apart and leaves their behavior unchanged.
func (v *viewer) isNoncurrentPostgresDatabase(item SchemaItem) bool {
	return v.supportsSchemas() && strings.EqualFold(item.Kind, "database") &&
		v.snapshot.Database != "" && item.Name != v.snapshot.Database
}

// canSwitchDatabase reports whether item offers the explicit switch action.
func (v *viewer) canSwitchDatabase(item SchemaItem) bool {
	return v.snapshot.ConnectionRequest != nil && v.isNoncurrentPostgresDatabase(item)
}

// databaseSwitchInFlight reports whether a switch is pending, locally before
// the host acknowledges it or through the host's Connection.Busy snapshot.
func (v *viewer) databaseSwitchInFlight() bool {
	if v.databaseSwitch.pending {
		return true
	}
	s := v.snapshot.Connection
	return s != nil && !s.Open && s.Busy
}

// databaseSwitchStatus is the workspace status shown while a switch is in
// flight.
func (v *viewer) databaseSwitchStatus() string {
	if !v.databaseSwitchInFlight() {
		return ""
	}
	if target := v.databaseSwitch.target; target != "" {
		return "Switching database to " + target + "…"
	}
	return "Switching database…"
}

// databaseSwitchBlockedReason reports the active operation that prevents a
// database switch. Empty means the switch may proceed or ask for confirmation.
func (v *viewer) databaseSwitchBlockedReason() string {
	switch {
	case v.databaseSwitchInFlight():
		return ""
	case v.cancel != nil:
		return "Cannot switch databases while a query is running"
	case v.confirm != "":
		return "Cannot switch databases while a query confirmation is open"
	case v.browseWrite != nil || v.browseWriteDone != nil:
		return "Finish or cancel the row write before switching databases"
	case v.document != nil || v.documentReadDone != nil || v.documentWriteDone != nil:
		return "Finish or cancel the document edit before switching databases"
	case v.externalEditor != nil:
		return "Close the external editor before switching databases"
	case v.schemaForm != nil || v.schemaChoice != nil:
		return "Finish or cancel the schema change before switching databases"
	case v.inspectDone != nil || v.scopeDone != nil || v.browseDone != nil:
		return "Wait for the current database operation before switching databases"
	case v.snapshot.Chat.Busy || v.snapshot.Chat.Streaming != "" || v.snapshot.Chat.ToolActivity != "" ||
		v.snapshot.Chat.Selecting || v.snapshot.Chat.Approval != nil || v.chatPendingID != 0 || v.chatSwitchPending != 0:
		return "Wait for the assistant before switching databases"
	}
	return ""
}

// requestDatabaseSwitch is the single entry point for Enter and the Switch
// database button. It guards active work, confirms before dropping a
// nonempty SQL draft, and otherwise sends the request immediately.
func (v *viewer) requestDatabaseSwitch(ctx context.Context, target string) bool {
	if target == "" || v.databaseSwitch.confirming || v.databaseSwitchInFlight() {
		return true
	}
	if reason := v.databaseSwitchBlockedReason(); reason != "" {
		v.message = reason
		return true
	}
	if strings.TrimSpace(string(v.draft)) != "" {
		v.databaseSwitch = databaseSwitchState{target: target, confirming: true}
		v.message = ""
		return true
	}
	return v.sendDatabaseSwitch(ctx, target)
}

// acceptDatabaseSwitchConfirm sends the confirmed switch. The modal is
// dismissed first so a newly active operation cannot leave it stuck open.
func (v *viewer) acceptDatabaseSwitchConfirm(ctx context.Context) bool {
	if !v.databaseSwitch.confirming {
		return false
	}
	target := v.databaseSwitch.target
	v.databaseSwitch = databaseSwitchState{}
	if target == "" {
		return true
	}
	if reason := v.databaseSwitchBlockedReason(); reason != "" {
		v.message = reason
		return true
	}
	return v.sendDatabaseSwitch(ctx, target)
}

// cancelDatabaseSwitchConfirm closes the draft-loss confirmation without
// touching the draft.
func (v *viewer) cancelDatabaseSwitchConfirm() bool {
	if !v.databaseSwitch.confirming {
		return false
	}
	v.databaseSwitch = databaseSwitchState{}
	v.message = "Cancelled"
	return true
}

// sendDatabaseSwitch sends the workspace switch request using the connection
// request sequence. The local pending latch blocks interaction before the
// host publishes its Busy snapshot.
func (v *viewer) sendDatabaseSwitch(ctx context.Context, target string) bool {
	if v.snapshot.ConnectionRequest == nil || target == "" {
		return false
	}
	if v.databaseSwitchInFlight() {
		return true
	}
	v.connection.sequence++
	requestID := v.connection.sequence
	v.databaseSwitch = databaseSwitchState{target: target, pending: true, requestID: requestID}
	v.message = "Switching database to " + target + "…"
	v.snapshot.ConnectionRequest(ctx, ConnectionRequest{
		Action:    "switch-database",
		Values:    map[string]string{"database": target},
		RequestID: requestID,
	})
	return true
}

// reconcileDatabaseSwitch resolves the pending switch from the host's
// Connection snapshot. A matching RequestID (or the target Database already
// published) ends the pending state; Busy keeps it blocked and stale
// snapshots are ignored.
func (v *viewer) reconcileDatabaseSwitch(snapshot Snapshot) {
	ds := &v.databaseSwitch
	if !ds.pending {
		v.reconcileObservedDatabaseSwitch(snapshot)
		return
	}
	c := snapshot.Connection
	if c != nil && c.Busy {
		return
	}
	target := ds.target
	if snapshot.Database != "" && snapshot.Database == target {
		v.finishDatabaseSwitch(true, "", target)
		return
	}
	if c == nil || c.RequestID != ds.requestID {
		return
	}
	if c.Accepted {
		v.finishDatabaseSwitch(true, "", target)
		return
	}
	message := strings.TrimSpace(c.Message)
	if message == "" {
		message = "Database switch failed: " + target
	}
	v.finishDatabaseSwitch(false, message, target)
}

// reconcileObservedDatabaseSwitch handles a host-published switch that began
// without a local pending latch (for example after a workspace switch was
// started by another surface). Busy blocks interaction; the settled snapshot
// shows a failure or clears the confirmed draft on success.
func (v *viewer) reconcileObservedDatabaseSwitch(snapshot Snapshot) {
	ds := &v.databaseSwitch
	c := snapshot.Connection
	if c != nil && !c.Open && c.Busy {
		if ds.confirming {
			return
		}
		ds.observed = true
		ds.observedID = c.RequestID
		return
	}
	if !ds.observed || c == nil || c.Open || c.Busy {
		if ds.observed && c != nil && c.Open {
			ds.observed, ds.observedID = false, 0
		}
		return
	}
	if ds.observedID != 0 && c.RequestID != ds.observedID {
		return
	}
	ds.observed, ds.observedID = false, 0
	if c.Accepted {
		v.clearDatabaseSwitchDraft()
		v.message = ""
		return
	}
	message := strings.TrimSpace(c.Message)
	if message == "" {
		message = "Database switch failed"
	}
	v.message = message
}

// finishDatabaseSwitch clears the pending state and, on success only, drops
// the SQL draft that confirmation allowed discarding. A failed switch leaves
// the draft untouched so the previous session remains usable.
func (v *viewer) finishDatabaseSwitch(success bool, message, target string) {
	v.databaseSwitch = databaseSwitchState{}
	if success {
		v.clearDatabaseSwitchDraft()
		v.message = ""
		return
	}
	if message == "" {
		message = "Database switch failed: " + target
	}
	v.message = message
}

// clearDatabaseSwitchDraft drops the SQL editor contents and the undo/redo
// history that could resurrect the pre-switch draft.
func (v *viewer) clearDatabaseSwitchDraft() {
	v.draft = nil
	v.cursor, v.anchor = 0, 0
	v.selecting = false
	v.verticalColumn, v.verticalColumnSet = 0, false
	v.undo, v.redo = nil, nil
	v.historyIndex, v.historyDraft, v.historyCursor = 0, "", 0
	v.historyUndo, v.historyRedo = nil, nil
	v.historyActive = false
	v.displacedDrafts = nil
	v.confirm = ""
	v.explainStatement, v.explainChoices = "", nil
}

// databaseSwitchConfirmOverlay asks before a switch drops a nonempty SQL
// draft.
func (v *viewer) databaseSwitchConfirmOverlay() tern.Element {
	ds := &v.databaseSwitch
	return confirmSpec{
		Key:   "switch-database-confirm",
		Title: "Switch database?",
		Meta:  ds.target,
		Icon:  ui.IconWarn,
		Body: []tern.Element{
			ui.Text{Spans: []ui.Span{{T: "Switching to ", S: "muted"}, {T: ds.target, S: "strong"}, {T: " drops the current unsaved SQL draft.", S: "muted"}}},
			v.confirmStatement(strings.TrimSpace(string(v.draft))),
		},
		AcceptLabel: "Switch database",
		Danger:      true,
		AcceptKey:   "enter",
		Size:        ui.SizeMD,
	}.overlay()
}

// databaseSwitchConfirmInput handles the draft-loss modal, consuming every
// other input while it is open.
func (v *viewer) databaseSwitchConfirmInput(ctx context.Context, input tern.Input) (changed, handled bool) {
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"), e.Is("ctrl+c"), e.Is("n"):
			return v.cancelDatabaseSwitchConfirm(), true
		case e.Is("enter"), e.Is("y"):
			return v.acceptDatabaseSwitchConfirm(ctx), true
		}
	case *tern.Action:
		switch e.ID {
		case "layer.switch-database-confirm.foot.accept":
			return v.acceptDatabaseSwitchConfirm(ctx), true
		case "layer.switch-database-confirm.foot.cancel":
			return v.cancelDatabaseSwitchConfirm(), true
		}
	}
	return false, true
}
