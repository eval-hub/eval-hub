package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
)

type agent struct {
	modelURL, lookupURL string
}

type metric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

// Task numbers identify the fixed fixture entries without logging arguments.
type evidence struct {
	Task int    `json:"task"`
	Name string `json:"name"`
	OK   bool   `json:"ok"`
}

type result struct {
	Schema    string     `json:"schema"`
	Benchmark string     `json:"benchmark_id"`
	Model     string     `json:"model"`
	Count     int        `json:"num_examples_evaluated"`
	Metrics   []metric   `json:"metrics"`
	Score     float64    `json:"overall_score"`
	Calls     []evidence `json:"tool_calls"`
}

func (a agent) evaluate(ctx context.Context, benchmark string) (result, error) {
	r := result{Schema: "evalhub.reference-agent.result/v1", Benchmark: benchmark, Model: model, Count: len(tasks)}
	correct := 0
	for i, t := range tasks {
		history := []message{
			{Role: "system", Content: "Use lookup once to get the inventory code. Reply with only the code."},
			{Role: "user", Content: "Inventory key: " + t.key},
		}
		first, err := a.chat(ctx, history)
		if err != nil {
			return result{}, err
		}
		if len(first.Calls) == 0 {
			continue // A direct answer earns no credit, even if correct.
		}
		call := first.Calls[0]
		var args struct {
			Key string `json:"key"`
		}
		if json.Unmarshal([]byte(call.Function.Arguments), &args, json.RejectUnknownMembers(true)) != nil || args.Key == "" {
			return result{}, errProtocol
		}
		match := args.Key == t.key
		r.Calls = append(r.Calls, evidence{Task: i + 1, Name: "lookup", OK: match})
		if !match {
			continue // Never send a model-supplied path to the service.
		}
		value, err := a.lookup(ctx, t)
		if err != nil {
			return result{}, err
		}
		history = append(history, first, message{Role: "tool", CallID: call.ID, Content: value})
		final, err := a.chat(ctx, history)
		if err != nil || len(final.Calls) != 0 {
			return result{}, errProtocol
		}
		if strings.TrimSpace(final.Content) == t.code {
			correct++
		}
	}
	r.Score = float64(correct) / float64(r.Count)
	r.Metrics = []metric{{"accuracy", r.Score}, {"tool_use_rate", float64(len(r.Calls)) / float64(r.Count)}}
	return r, nil
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type message struct {
	Role    string     `json:"role"`
	Content string     `json:"content,omitempty"`
	CallID  string     `json:"tool_call_id,omitempty"`
	Calls   []toolCall `json:"tool_calls,omitempty"`
}

var errProtocol = errors.New("invalid inference response")

var lookupTool = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        "lookup",
		"description": "Get the inventory code for a key.",
		"parameters": map[string]any{
			"type":                 "object",
			"required":             []string{"key"},
			"additionalProperties": false,
			"properties":           map[string]any{"key": map[string]string{"type": "string"}},
		},
	},
}

func (a agent) chat(ctx context.Context, history []message) (message, error) {
	request := map[string]any{
		"model":               model,
		"messages":            history,
		"temperature":         0,
		"max_tokens":          256,
		"parallel_tool_calls": false,
		"tools":               []any{lookupTool},
	}
	var response struct {
		Choices []struct {
			Message message `json:"message"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := fetch(ctx, a.modelURL, request, &response, 1<<20); err != nil {
		return message{}, err
	}
	if len(response.Choices) != 1 {
		return message{}, errProtocol
	}
	choice := response.Choices[0]
	m := choice.Message
	if m.Role != "assistant" || m.CallID != "" {
		return message{}, errProtocol
	}
	if choice.Finish == "stop" && len(m.Calls) == 0 && strings.TrimSpace(m.Content) != "" {
		return m, nil
	}
	if choice.Finish == "tool_calls" && len(m.Calls) == 1 {
		c := m.Calls[0]
		if c.ID != "" && c.Type == "function" && c.Function.Name == "lookup" {
			return m, nil
		}
	}
	return message{}, errProtocol
}
