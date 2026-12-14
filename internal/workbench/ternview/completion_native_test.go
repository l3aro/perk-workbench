package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestInlineCompletionAcceptsOnTab(t *testing.T) {
	v := newViewer(Snapshot{Statement: "sel", CompletionWords: []string{"SELECT"}})
	if candidate, suffix := v.completion(); candidate != "SELECT" || suffix != "ECT" {
		t.Fatalf("completion = %q/%q", candidate, suffix)
	}
	changed, _ := v.input(context.Background(), nil, tern.Key{Name: "tab"})
	if !changed || string(v.draft) != "SELECT" || v.cursor != 6 {
		t.Fatalf("changed=%t draft=%q cursor=%d", changed, v.draft, v.cursor)
	}
}

func TestInlineCompletionPrefersSchemaNames(t *testing.T) {
	v := newViewer(Snapshot{Statement: "alb", Schema: []SchemaItem{{Name: "albums", Kind: "table"}}})
	if candidate, _ := v.completion(); candidate != "albums" {
		t.Fatalf("candidate = %q", candidate)
	}
}

func TestInlineCompletionKeepsUnicodePrefixIntact(t *testing.T) {
	v := newViewer(Snapshot{Statement: "tít", CompletionWords: []string{"título"}})
	candidate, suffix := v.completion()
	if candidate != "título" || suffix != "ulo" {
		t.Fatalf("completion = %q/%q", candidate, suffix)
	}
}
