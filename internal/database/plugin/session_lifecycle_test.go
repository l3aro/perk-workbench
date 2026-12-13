package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestSessionCloseWaitsForCanceledDriverCall(t *testing.T) {
	writer := &recordingRequestWriter{frames: make(chan []byte, 4)}
	client := cancellationTestClient(writer)
	proxy := &sessionProxy{client: client, loader: &Loader{}, sessionID: 7}
	callDone := make(chan error, 1)
	go func() { _, err := proxy.Execute(context.Background(), "write"); callDone <- err }()
	readFrame := func() []byte {
		t.Helper()
		select {
		case frame := <-writer.frames:
			return frame
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for request")
			return nil
		}
	}
	var requestFrame request
	if err := json.Unmarshal(readFrame(), &requestFrame); err != nil {
		t.Fatal(err)
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- proxy.Close() }()
	var cancelFrame notification
	if err := json.Unmarshal(readFrame(), &cancelFrame); err != nil {
		t.Fatal(err)
	}
	if cancelFrame.Method != methodCancel {
		t.Fatalf("got %s, want cancellation", cancelFrame.Method)
	}
	if _, err := proxy.Execute(context.Background(), "later"); err == nil {
		t.Fatal("call accepted after close started")
	}
	select {
	case frame := <-writer.frames:
		t.Fatalf("close sent before driver returned: %s", frame)
	default:
	}
	if err := client.dispatch([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{}}`, requestFrame.ID))); err != nil {
		t.Fatal(err)
	}
	client.flushDeliveries()
	if err := <-callDone; err != nil {
		t.Fatalf("call error = %v, want successful driver response", err)
	}
	var closeFrame request
	if err := json.Unmarshal(readFrame(), &closeFrame); err != nil {
		t.Fatal(err)
	}
	if closeFrame.Method != methodClose {
		t.Fatalf("got %s, want close", closeFrame.Method)
	}
	if err := client.dispatch([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{}}`, closeFrame.ID))); err != nil {
		t.Fatal(err)
	}
	client.flushDeliveries()
	if err := <-closeDone; err != nil {
		t.Fatal(err)
	}
}
