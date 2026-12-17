// Command reference_agent runs one qualification benchmark, or its fixture service.
package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	localID  = "agent-local-lookup"
	remoteID = "agent-remote-lookup"
	model    = "reference-model"
	runLimit = 300 * time.Second
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "serve" {
		if err := serve(); err != nil {
			fmt.Fprintln(os.Stderr, "lookup service failed")
			os.Exit(5)
		}
		return
	}
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: reference-agent [serve]")
		os.Exit(2)
	}
	// Also bound a stalled stdin or stdout pipe, outside HTTP request contexts.
	time.AfterFunc(runLimit, func() { os.Exit(4) })
	code := run(context.Background(), os.Stdin, os.Stdout, os.Getenv("REFERENCE_AGENT_MODEL_URL"), os.Getenv("REFERENCE_AGENT_LOOKUP_URL"))
	if code != 0 {
		fmt.Fprintln(os.Stderr, "reference benchmark failed")
	}
	os.Exit(code)
}

func validEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())
}

func run(ctx context.Context, in io.Reader, out io.Writer, modelURL, lookupURL string) int {
	var job struct {
		Benchmark string `json:"benchmark_id"`
	}
	data, err := io.ReadAll(io.LimitReader(in, 1025))
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &job, json.RejectUnknownMembers(true)) != nil || !validEndpoint(modelURL) {
		return 3
	}
	switch job.Benchmark {
	case localID:
		if lookupURL != "" {
			return 3
		}
	case remoteID:
		if !validEndpoint(lookupURL) {
			return 3
		}
	default:
		return 3
	}

	a := agent{strings.TrimRight(modelURL, "/") + "/chat/completions", strings.TrimRight(lookupURL, "/")}
	result, err := a.evaluate(ctx, job.Benchmark)
	if err != nil || ctx.Err() != nil {
		return 4
	}
	body, err := json.Marshal(result)
	if err != nil || len(body)+1 > 16*1024 {
		return 5
	}
	if n, err := out.Write(append(body, '\n')); err != nil || n != len(body)+1 {
		return 5
	}
	return 0
}
