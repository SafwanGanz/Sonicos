// Package lfm3 retains the old bridge interface for callers while the
// Shuttumani realtime operation remains unpublished.
package lfm3

import (
	"context"
	"errors"
)

var ErrRealtimeUnavailable = errors.New("Shuttumani realtime endpoint is not available yet")

type Config struct {
	BaseURL      string
	Model        string
	Instructions string
}

type Event struct {
	Type  string
	Delta string
	Text  string
}

type Session struct {
	InputRate  int
	OutputRate int
}

func Dial(context.Context, Config) (*Session, error) { return nil, ErrRealtimeUnavailable }

func (*Session) AppendAudio(context.Context, []byte) error { return ErrRealtimeUnavailable }

func (*Session) CompleteTurn(context.Context) error { return ErrRealtimeUnavailable }

func (*Session) CancelResponse(context.Context) error { return ErrRealtimeUnavailable }

func (*Session) Read(context.Context) (Event, error) { return Event{}, ErrRealtimeUnavailable }

func (*Session) Close() error { return nil }
