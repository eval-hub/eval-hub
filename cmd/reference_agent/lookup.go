package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"time"
)

type task struct{ key, code string }

var tasks = [...]task{
	{"harbour-north-beacon", "HN-7QU2-1143"},
	{"bell-rock-buoy", "BR-5TKC-9034"},
	{"tide-gauge-east", "TG-2JWQ-4471"},
}

type entry struct {
	Value string `json:"value"`
}

func (a agent) lookup(ctx context.Context, t task) (string, error) {
	if a.lookupURL == "" {
		return t.code, nil
	}
	var e entry
	if err := fetch(ctx, a.lookupURL+"/lookup/"+t.key, nil, &e, 1024); err != nil {
		return "", err
	}
	if e.Value != t.code {
		return "", errors.New("lookup service fixture mismatch")
	}
	return e.Value, nil
}

func lookupHandler() http.Handler {
	mux := http.NewServeMux()
	for _, t := range tasks {
		mux.HandleFunc("GET /lookup/"+t.key, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, entry{Value: t.code})
		})
	}
	return mux
}

func serve() error {
	server := http.Server{
		Addr: ":8080", Handler: lookupHandler(),
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
	}
	return server.ListenAndServe()
}

var client = &http.Client{
	Timeout:       30 * time.Second,
	Transport:     &http.Transport{MaxResponseHeaderBytes: 16 * 1024}, // Ignore ambient proxy settings.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func fetch(ctx context.Context, endpoint string, payload, dst any, limit int64) error {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errors.New("upstream request failed")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return errors.New("invalid upstream body")
	}
	return json.Unmarshal(data, dst)
}
