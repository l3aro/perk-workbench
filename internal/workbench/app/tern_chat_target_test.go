package app

import (
	"context"
	"strings"
	"testing"
)

func TestNativeApprovalShowsDistinctSQLitePaths(t *testing.T) {
	m := New("", context.Background(), nil, false)
	m.databaseInfo.Product = "SQLite"
	m.Target = "/prod/app.db"
	production := m.ternChatTarget()
	m.Target = "/test/app.db"
	test := m.ternChatTarget()
	if production == test || !strings.Contains(production, "/prod/app.db") || !strings.Contains(test, "/test/app.db") {
		t.Fatalf("ambiguous database targets: %q and %q", production, test)
	}
	m.Target = "file://alice:secret@example.test/app.db?password=secret"
	unsafe := m.ternChatTarget()
	if strings.Contains(unsafe, "secret") || strings.Contains(unsafe, "alice") || !strings.Contains(unsafe, "unknown database target") {
		t.Fatalf("unsafe or misleading target label: %q", unsafe)
	}
}
