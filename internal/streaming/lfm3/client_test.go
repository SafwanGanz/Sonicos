package lfm3

import (
	"context"
	"errors"
	"testing"
)

func TestRealtimeOperationsStayDisconnectedUntilDocumented(t *testing.T) {
	if _, err := Dial(context.Background(), Config{}); !errors.Is(err, ErrRealtimeUnavailable) {
		t.Fatalf("Dial error = %v", err)
	}
	session := &Session{}
	if err := session.AppendAudio(context.Background(), []byte{0, 0}); !errors.Is(err, ErrRealtimeUnavailable) {
		t.Fatalf("AppendAudio error = %v", err)
	}
	if err := session.CompleteTurn(context.Background()); !errors.Is(err, ErrRealtimeUnavailable) {
		t.Fatalf("CompleteTurn error = %v", err)
	}
	if _, err := session.Read(context.Background()); !errors.Is(err, ErrRealtimeUnavailable) {
		t.Fatalf("Read error = %v", err)
	}
}
