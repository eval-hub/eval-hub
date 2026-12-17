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

// maxOutputBytes bounds a result on stdout; a variable so tests can force the limit.
var maxOutputBytes int64 = 16 * 1024

func main() {
	os.Exit(cli(os.Args, os.Stdin, os.Stdout, os.Stderr, serve))
}

func cli(args []string, stdin io.Reader, stdout, stderr io.Writer, serveFn func() error) int {
	if len(args) == 2 && args[1] == "serve" {
		if err := serveFn(); err != nil {
			_, _ = fmt.Fprintln(stderr, "lookup service failed")
			return 5
		}
		return 0
	}
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "usage: reference-agent [serve]")
		return 2
	}
	// Also bound a stalled stdin or stdout pipe, outside HTTP request contexts.
	time.AfterFunc(runLimit, func() { os.Exit(4) })
	code := run(context.Background(), stdin, stdout, os.Getenv("REFERENCE_AGENT_MODEL_URL"), os.Getenv("REFERENCE_AGENT_LOOKUP_URL"))
	if code != 0 {
		_, _ = fmt.Fprintln(stderr, "reference benchmark failed")
	}
	return code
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
	if err != nil || int64(len(body))+1 > maxOutputBytes {
		return 5
	}
	if n, err := out.Write(append(body, '\n')); err != nil || n != len(body)+1 {
		return 5
	}
	return 0
}
