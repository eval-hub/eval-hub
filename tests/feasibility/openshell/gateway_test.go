package main

import (
	"errors"
	"io"
	"testing"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

type scriptedStream struct {
	chunks     []*types.ExecChunk
	closed     bool
	exitCalled bool
	readErr    error
	exitErr    error
}

func (s *scriptedStream) Next() (*types.ExecChunk, error) {
	if len(s.chunks) == 0 {
		if s.readErr != nil {
			return nil, s.readErr
		}
		return nil, io.EOF
	}
	chunk := s.chunks[0]
	s.chunks = s.chunks[1:]
	return chunk, nil
}

func (s *scriptedStream) ExitCode() (int, error) {
	s.exitCalled = true
	return 7, s.exitErr
}

func (s *scriptedStream) Close() error {
	s.closed = true
	return nil
}

func TestExecStreamBound(t *testing.T) {
	for _, stream := range []types.StreamType{types.StreamStdout, types.StreamStderr} {
		t.Run(string(stream), func(t *testing.T) {
			part := &types.ExecChunk{Stream: stream, Data: make([]byte, maxExecOutputBytes/2)}
			extra := &types.ExecChunk{Stream: stream, Data: []byte("!")}
			s := &scriptedStream{chunks: []*types.ExecChunk{part, part, extra, extra}}
			if _, err := collectExec(s); err == nil || !s.closed || s.exitCalled || len(s.chunks) != 1 {
				t.Fatalf("overflow should cancel immediately: %+v %v", s, err)
			}
		})
	}
	s := &scriptedStream{chunks: []*types.ExecChunk{
		{Stream: types.StreamStdout, Data: make([]byte, maxExecOutputBytes)},
		{Stream: types.StreamStderr, Data: []byte("error")},
	}}
	result, err := collectExec(s)
	if err != nil || !s.closed || result.ExitCode != 7 || len(result.Stdout) != maxExecOutputBytes || string(result.Stderr) != "error" {
		t.Fatalf("failed to collect stream: %v", err)
	}
}

func TestExecStreamFailure(t *testing.T) {
	for _, s := range []*scriptedStream{
		{readErr: errors.New("read error")},
		{exitErr: errors.New("missing exit")},
		{chunks: []*types.ExecChunk{{Stream: "unknown"}}},
	} {
		if _, err := collectExec(s); err == nil || !s.closed {
			t.Fatalf("stream failure ignored: %+v", s)
		}
	}
}
