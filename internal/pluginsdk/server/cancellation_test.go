package server

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

type cancellationService struct {
	driver.SessionService
	cancel context.CancelFunc
	err    error
}

func (s *cancellationService) RowWrite(context.Context, driver.RowWriteRequest) (driver.RowWriteResponse, error) {
	s.cancel()
	return driver.RowWriteResponse{Result: driver.WriteResult{RowsAffected: 1}}, s.err
}

type cancellationFactory struct {
	driver.Factory
	service *cancellationService
	cancel  context.CancelFunc
}

func (f *cancellationFactory) Capabilities() driver.Capabilities {
	return driver.Capabilities{WriteCapabilities: driver.WriteCapabilities{RowWriter: true}}
}

func (f *cancellationFactory) Open(context.Context, string) (driver.OpenResult, error) {
	f.cancel()
	return driver.OpenResult{Service: f.service}, nil
}

func TestSuccessfulOpenReturnsSessionAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	service := &cancellationService{}
	factory := &cancellationFactory{service: service, cancel: cancel}
	s := &state{factory: factory, sessions: map[uint64]driver.SessionService{}, requests: map[uint64]context.CancelFunc{}, nextSession: 1}
	var output bytes.Buffer
	s.handle(ctx, 1, methodOpen, json.RawMessage(`{"target":"test"}`), &sink{out: &output, open: true})
	var got response
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var opened struct {
		SessionID uint64 `json:"session_id"`
	}
	if err := json.Unmarshal(got.Result, &opened); err != nil || got.Error != nil || opened.SessionID != 1 || s.sessions[opened.SessionID] != service {
		t.Fatalf("open response = %#v, decoded = %#v, error = %v", got, opened, err)
	}
}

func TestCommittedWriteReturnsSuccessAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	service := &cancellationService{cancel: cancel}
	s := &state{sessions: map[uint64]driver.SessionService{1: service}, requests: map[uint64]context.CancelFunc{}}
	var output bytes.Buffer
	s.handle(ctx, 2, "perk/v1/row_write", json.RawMessage(`{"session_id":1,"request":{"operation":"delete","table":"items"}}`), &sink{out: &output, open: true})
	var got response
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var result driver.RowWriteResponse
	if err := json.Unmarshal(got.Result, &result); err != nil || got.Error != nil || result.Result.RowsAffected != 1 {
		t.Fatalf("write response = %#v, decoded = %#v, error = %v", got, result, err)
	}
}

func TestCancelledWriteReturnsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	service := &cancellationService{cancel: cancel, err: context.Canceled}
	s := &state{sessions: map[uint64]driver.SessionService{1: service}, requests: map[uint64]context.CancelFunc{}}
	var output bytes.Buffer
	s.handle(ctx, 3, "perk/v1/row_write", json.RawMessage(`{"session_id":1,"request":{"operation":"delete","table":"items"}}`), &sink{out: &output, open: true})
	var got response
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error == nil || got.Error.Code != Cancelled {
		t.Fatalf("response = %#v, want cancellation", got)
	}
}
