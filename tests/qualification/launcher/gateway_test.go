package main

import (
	"errors"
	"io"
	"testing"

	"github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

type fakeExecStream struct {
	chunks  []*v1.ExecChunk
	pos     int
	exit    int
	exitErr error
}

func (s *fakeExecStream) Next() (*v1.ExecChunk, error) {
	if s.pos >= len(s.chunks) {
		return nil, io.EOF
	}
	chunk := s.chunks[s.pos]
	s.pos++
	return chunk, nil
}

func (s *fakeExecStream) ExitCode() (int, error) { return s.exit, s.exitErr }
func (s *fakeExecStream) Close() error           { return nil }

func TestCollectExecBoundsStdout(t *testing.T) {
	stream := &fakeExecStream{chunks: []*v1.ExecChunk{
		{Stream: types.StreamStdout, Data: make([]byte, maxStdoutBytes)},
		{Stream: types.StreamStdout, Data: []byte("x")},
	}}
	if _, err := collectExec(stream); err == nil || err.Error() != "exec stdout exceeds byte limit" {
		t.Fatalf("err = %v, want stdout byte limit", err)
	}
}

func TestCollectExecBoundsStderr(t *testing.T) {
	stream := &fakeExecStream{chunks: []*v1.ExecChunk{
		{Stream: types.StreamStderr, Data: make([]byte, maxStderrBytes)},
		{Stream: types.StreamStderr, Data: []byte("x")},
	}}
	if _, err := collectExec(stream); err == nil || err.Error() != "exec stderr exceeds byte limit" {
		t.Fatalf("err = %v, want stderr byte limit", err)
	}
}

func TestCollectExecUnknownStream(t *testing.T) {
	stream := &fakeExecStream{chunks: []*v1.ExecChunk{{Stream: "bogus", Data: []byte("x")}}}
	if _, err := collectExec(stream); err == nil {
		t.Fatal("unknown stream must be rejected")
	} else if _, ok := err.(checkError); !ok {
		t.Fatalf("err type = %T, want checkError", err)
	}
}

func TestCollectExecPropagatesStreamError(t *testing.T) {
	stream := &fakeExecStream{chunks: []*v1.ExecChunk{}, exitErr: errors.New("stream broke")}
	// No chunks: EOF ends the loop, then ExitCode surfaces the transport error.
	if _, err := collectExec(stream); err == nil || err.Error() != "stream broke" {
		t.Fatalf("err = %v", err)
	}
}
