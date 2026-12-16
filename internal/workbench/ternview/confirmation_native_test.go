package ternview

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func modalOverlay(layer tern.Element) (ui.Overlay, bool) {
	if overlay, ok := layer.(ui.Overlay); ok {
		return overlay, true
	}
	if col, ok := layer.(ui.Col); ok && len(col.Children) == 1 {
		overlay, ok := col.Children[0].(ui.Overlay)
		return overlay, ok
	}
	return ui.Overlay{}, false
}

func TestCanonicalActionIDs(t *testing.T) {
	for raw, want := range map[string]string{
		"main.header.1.connections":                               "dock.connections",
		"main.header.1.plugins":                                   "dock.plugins",
		"main.body.right.query-log.2.0.load-3-0":                  "main.query-log.load-3-0",
		"main.body.right.query-log.2.1.prevpage":                  "main.query-log.prevpage",
		"main.body.right.query-log.status.0.prevpage":             "main.query-log.prevpage",
		"main.body.right.query-log.head.1.detail-0-0":             "main.query-log.detail-0-0",
		"main.body.right.query-log.list.item-3-0":                 "main.query-log.list.item-3-0",
		"main.body.right.query-log.list.item-3-0.copy":            "main.query-log.list.item-3-0.copy",
		"main.body.chat.actions.new":                              "main.chat.new",
		"main.body.chat.composer.body.input":                      "main.chat.input",
		"main.body.chat.messages.suggestions":                     "main.chat.suggestions",
		"main.body.chat.slash.list":                               "main.chat.slash.list",
		"main.chat.slash.list":                                    "main.chat.slash.list",
		"main.body.right.workspace.browse.results.pager.prevpage": "main.browse.results.prevpage",
		"main.body.right.workspace.browse.results.pager.nextpage": "main.browse.results.nextpage",
		"main.body.right.workspace.editor":                        "dock.editor",
		"main.body.right.workspace.editor-insert":                 "dock.editor",
	} {
		if got := canonicalViewID(raw); got != want {
			t.Errorf("canonicalViewID(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDestructiveQueryUsesModalOverlay(t *testing.T) {
	v := newViewer(Snapshot{})
	v.confirm = "DELETE FROM items"
	layer := v.view().Layer
	overlay, ok := modalOverlay(layer)
	if !ok || !overlay.Modal || overlay.Common.Key != "query-confirm" {
		t.Fatalf("query confirmation layer = %#v", layer)
	}
}

func TestBrowseWriteUsesModalOverlay(t *testing.T) {
	v := newWriteViewer(t, writePage(), nil)
	v.browseWrite = &browseWriteState{Mode: "delete", Confirming: true}
	layer := v.view().Layer
	overlay, ok := modalOverlay(layer)
	if !ok || !overlay.Modal || overlay.Common.Key != "browse-confirm" {
		t.Fatalf("browse confirmation layer = %#v", layer)
	}
}

func TestConnectionConfirmationUsesModalOverlay(t *testing.T) {
	v := newViewer(Snapshot{Connection: &ConnectionSnapshot{Open: true}})
	v.connection.confirmAction = "delete"
	layer := v.view().Layer
	overlay, ok := modalOverlay(layer)
	if !ok || !overlay.Modal || !strings.HasPrefix(overlay.Common.Key, "connection-confirm-") {
		t.Fatalf("connection confirmation layer = %#v", layer)
	}
}

func TestPluginConfirmationUsesModalOverlay(t *testing.T) {
	v := newViewer(Snapshot{Plugin: &PluginSnapshot{Open: true}})
	v.plugin.confirmAction = "remove"
	layer := v.view().Layer
	overlay, ok := modalOverlay(layer)
	if !ok || !overlay.Modal || !strings.HasPrefix(overlay.Common.Key, "plugin-confirm-") {
		t.Fatalf("plugin confirmation layer = %#v", layer)
	}
}

func TestChatApprovalUsesModalOverlay(t *testing.T) {
	var requests []ChatRequest
	v := newViewer(Snapshot{
		Chat:        ChatSnapshot{Enabled: true, Approval: &ChatApproval{ID: "write", Statement: "delete from t"}},
		ChatRequest: func(_ context.Context, request ChatRequest) { requests = append(requests, request) },
	})
	v.openChat()
	layer := v.view().Layer
	overlay, ok := modalOverlay(layer)
	if !ok || !overlay.Modal || overlay.Common.Key != fmt.Sprintf("chat-confirm-%d", v.chatApprovalGeneration) {
		t.Fatalf("chat approval layer = %#v", layer)
	}
	if changed, _ := v.input(context.Background(), nil, tern.Key{Name: "y"}); !changed {
		t.Fatal("modal approval did not handle the key")
	}
	if len(requests) != 1 || requests[0].Action != "approve" || requests[0].ID != "write" {
		t.Fatalf("approval requests: %#v", requests)
	}
}
