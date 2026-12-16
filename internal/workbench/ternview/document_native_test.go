package ternview

import (
	"context"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

func documentTestViewer(write func(context.Context, sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error)) *viewer {
	v := newViewer(Snapshot{})
	v.browseItem = SchemaItem{Name: "albums", Kind: "collection"}
	v.browseView, v.focus = true, 2
	v.browseSnapshot.Document = &sharedsql.DocumentWriteCapability{Format: sharedsql.DocumentFormatMongoExtendedJSON, Text: true}
	v.browseSnapshot.DocumentWrite = write
	return v
}

func TestDocumentInsertValidatesAndSaves(t *testing.T) {
	var got sharedsql.DocumentWriteRequest
	v := documentTestViewer(func(_ context.Context, request sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error) {
		got = request
		return sharedsql.WriteResult{RowsAffected: 1}, nil
	})
	v.focus, v.browseView = 2, true
	if !v.openDocumentInsert() || v.document == nil {
		t.Fatal("document insert did not open")
	}
	v.document.text = []rune(`{"name":`)
	v.requestDocumentSave()
	if v.document.confirming || v.document.err == "" {
		t.Fatal("invalid JSON was not rejected")
	}
	v.document.text = []rune(`{"name":"x"}`)
	v.requestDocumentSave()
	if !v.document.confirming {
		t.Fatal("valid document did not ask for confirmation")
	}
	v.runDocumentSave(context.Background())
	result := <-v.documentWriteDone
	v.finishDocumentWrite(context.Background(), result)
	if got.Operation != sharedsql.DocumentWriteInsert || got.Collection != "albums" || got.Document == nil || string(got.Document.Data) != `{"name":"x"}` {
		t.Fatalf("request = %+v", got)
	}
	if v.document != nil {
		t.Fatal("document editor stayed open after save")
	}
}

func TestDocumentEditLoadsAndReplaces(t *testing.T) {
	identity := sharedsql.DocumentPayload{Format: sharedsql.DocumentFormatMongoExtendedJSON, Data: []byte(`{"_id":1}`)}
	v := documentTestViewer(func(_ context.Context, request sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error) {
		if request.Operation != sharedsql.DocumentWriteReplace || request.ID == nil || string(request.ID.Data) != `{"_id":1}` {
			t.Fatalf("request = %+v", request)
		}
		return sharedsql.WriteResult{RowsAffected: 1}, nil
	})
	v.browseSnapshot.DocumentRead = func(context.Context, SchemaItem, sharedsql.DocumentPayload) (sharedsql.DocumentPayload, error) {
		return sharedsql.DocumentPayload{Format: identity.Format, Data: []byte(`{"_id":1,"name":"old"}`)}, nil
	}
	v.browseSnapshot.DocumentIDs = []sharedsql.DocumentPayload{identity}
	if !v.openDocumentEdit(context.Background()) || !v.document.loading {
		t.Fatal("document edit did not start loading")
	}
	v.finishDocumentRead(<-v.documentReadDone)
	if v.document.loading || string(v.document.text) != `{"_id":1,"name":"old"}` {
		t.Fatalf("loaded = %q loading=%t", v.document.text, v.document.loading)
	}
	v.document.text = []rune(`{"_id":1,"name":"new"}`)
	v.requestDocumentSave()
	v.runDocumentSave(context.Background())
	v.finishDocumentWrite(context.Background(), <-v.documentWriteDone)
	if v.document != nil {
		t.Fatal("document editor stayed open after replace")
	}
}

func TestDocumentDeleteConfirmsAndDeletes(t *testing.T) {
	identity := sharedsql.DocumentPayload{Format: sharedsql.DocumentFormatMongoExtendedJSON, Data: []byte(`{"_id":1}`)}
	var got sharedsql.DocumentWriteRequest
	v := documentTestViewer(func(_ context.Context, request sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error) {
		got = request
		return sharedsql.WriteResult{RowsAffected: 1}, nil
	})
	v.browseSnapshot.DocumentIDs = []sharedsql.DocumentPayload{identity}
	v.browseRow = 0
	if !v.openDocumentDelete() || v.document == nil || v.document.mode != "delete" || !v.document.confirming {
		t.Fatal("document delete did not open confirmation")
	}
	v.runDocumentSave(context.Background())
	v.finishDocumentWrite(context.Background(), <-v.documentWriteDone)
	if got.Operation != sharedsql.DocumentWriteDelete || got.Collection != "albums" || got.ID == nil || string(got.ID.Data) != `{"_id":1}` {
		t.Fatalf("request = %+v", got)
	}
	if v.document != nil {
		t.Fatal("document confirm stayed open after delete")
	}
}

func TestDocumentWriteRequiresCallback(t *testing.T) {
	v := documentTestViewer(nil)
	v.openDocumentInsert()
	if _, err := v.documentWriteRequest(); err == nil {
		t.Fatal("write without callback was accepted")
	}
}
