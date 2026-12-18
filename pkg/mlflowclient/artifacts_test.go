package mlflowclient

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUploadArtifact(t *testing.T) {
	t.Parallel()

	const artifactPath = "1/run-1/artifacts/evaluation-card.json"
	body := []byte(`{"card_version":"1.0"}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Fatalf("method = %s, want PUT", r.Method)
		}
		if !strings.HasSuffix(r.URL.Path, artifactPath) {
			t.Fatalf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("content-type = %q", got)
		}
		if r.ContentLength != int64(len(body)) {
			t.Fatalf("content-length = %d, want %d", r.ContentLength, len(body))
		}
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(payload) != string(body) {
			t.Fatalf("body = %s", string(payload))
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	url, err := client.UploadArtifact(artifactPath, bytes.NewReader(body), "application/json")
	if err != nil {
		t.Fatalf("UploadArtifact() err = %v", err)
	}
	want := srv.URL + "/api/2.0/mlflow-artifacts/artifacts/1/run-1/artifacts/evaluation-card.json"
	if url != want {
		t.Fatalf("url = %q, want %q", url, want)
	}
}

func TestBuildArtifactUploadEndpoint(t *testing.T) {
	t.Parallel()

	got, err := buildArtifactUploadEndpoint("1/run 1/artifacts/evaluation-card.json")
	if err != nil {
		t.Fatalf("buildArtifactUploadEndpoint() err = %v", err)
	}
	want := "/api/2.0/mlflow-artifacts/artifacts/1/run%201/artifacts/evaluation-card.json"
	if got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}

	if _, err := buildArtifactUploadEndpoint(""); err == nil {
		t.Fatal("expected error for empty artifact path")
	}
	if _, err := buildArtifactUploadEndpoint("/"); err == nil {
		t.Fatal("expected error for slash-only artifact path")
	}
	if _, err := buildArtifactUploadEndpoint("../etc/passwd"); err == nil {
		t.Fatal("expected error for path with .. segment")
	}
	if _, err := buildArtifactUploadEndpoint("1/./artifacts/file.json"); err == nil {
		t.Fatal("expected error for path with . segment")
	}
	if _, err := buildArtifactUploadEndpoint("1/../artifacts/file.json"); err == nil {
		t.Fatal("expected error for path with embedded .. segment")
	}
}

func TestUploadArtifactValidationErrors(t *testing.T) {
	t.Parallel()

	var nilClient *Client
	if _, err := nilClient.UploadArtifact("path", strings.NewReader("x"), ""); err == nil {
		t.Fatal("expected error for nil client")
	}

	client := NewClient("http://example.com").WithContext(t.Context())
	if _, err := client.UploadArtifact("", strings.NewReader("x"), ""); err == nil {
		t.Fatal("expected error for empty artifact path")
	}
	if _, err := client.UploadArtifact("path", nil, ""); err == nil {
		t.Fatal("expected error for nil reader")
	}
}

func TestUploadArtifactErrorResponse(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error_code":"INVALID_PARAMETER_VALUE","message":"bad path"}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	_, err := client.UploadArtifact("1/run-1/artifacts/file.json", strings.NewReader("{}"), "application/json")
	if err == nil {
		t.Fatal("expected upload error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", apiErr.StatusCode)
	}
}

func TestUploadArtifactWithWorkspaceHeader(t *testing.T) {
	t.Parallel()

	headerCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headerCh <- r.Header.Get("X-MLFLOW-WORKSPACE")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).
		WithContext(t.Context()).
		WithWorkspacesSupport(true).
		WithWorkspace("tenant-a")
	_, err := client.UploadArtifact("1/run-1/artifacts/file.json", strings.NewReader("{}"), "application/json")
	if err != nil {
		t.Fatalf("UploadArtifact() err = %v", err)
	}
	if got := <-headerCh; got != "tenant-a" {
		t.Fatalf("workspace header = %q", got)
	}
}

func TestDownloadArtifactWithWorkspaceHeader(t *testing.T) {
	t.Parallel()

	headerCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headerCh <- r.Header.Get("X-MLFLOW-WORKSPACE")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).
		WithContext(t.Context()).
		WithWorkspacesSupport(true).
		WithWorkspace("tenant-b")
	reader, err := client.DownloadArtifact("1/run-1/artifacts/file.json")
	if err != nil {
		t.Fatalf("DownloadArtifact() err = %v", err)
	}
	defer func() { _ = reader.Close() }()
	if got := <-headerCh; got != "tenant-b" {
		t.Fatalf("workspace header = %q", got)
	}
}

func TestUploadArtifactWithoutKnownContentLength(t *testing.T) {
	t.Parallel()

	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, `{"card_version":"1.0"}`)
		_ = pw.Close()
	}()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != -1 {
			t.Fatalf("content-length = %d, want -1 for streaming reader", r.ContentLength)
		}
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(payload) != `{"card_version":"1.0"}` {
			t.Fatalf("body = %q", string(payload))
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	if _, err := client.UploadArtifact("1/run-1/artifacts/file.json", pr, "application/json"); err != nil {
		t.Fatalf("UploadArtifact() err = %v", err)
	}
}

func TestDownloadArtifactValidationErrors(t *testing.T) {
	t.Parallel()

	var nilClient *Client
	if reader, err := nilClient.DownloadArtifact("path"); err == nil {
		t.Fatal("expected error for nil client")
	} else if reader != nil {
		_ = reader.Close()
	}

	client := NewClient("http://example.com").WithContext(t.Context())
	if reader, err := client.DownloadArtifact(""); err == nil {
		t.Fatal("expected error for empty artifact path")
	} else if reader != nil {
		_ = reader.Close()
	}
}

func TestDownloadArtifactErrorResponse(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error_code":"RESOURCE_DOES_NOT_EXIST","message":"not found"}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	reader, err := client.DownloadArtifact("1/run-1/artifacts/missing.json")
	if reader != nil {
		_ = reader.Close()
	}
	if err == nil {
		t.Fatal("expected download error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", apiErr.StatusCode)
	}
}

func TestDownloadArtifact(t *testing.T) {
	t.Parallel()

	const artifactPath = "1/run-1/artifacts/evaluation-card.json"
	body := []byte(`{"card_version":"1.0"}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("method = %s, want GET", r.Method)
		}
		if !strings.HasSuffix(r.URL.Path, artifactPath) {
			t.Fatalf("path = %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	reader, err := client.DownloadArtifact(artifactPath)
	if err != nil {
		t.Fatalf("DownloadArtifact() err = %v", err)
	}
	defer func() { _ = reader.Close() }()
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll() err = %v", err)
	}
	if string(got) != string(body) {
		t.Fatalf("body = %q, want %q", string(got), string(body))
	}
}

func TestListArtifactsNilClient(t *testing.T) {
	t.Parallel()

	var nilClient *Client
	if _, err := nilClient.ListArtifacts("run-1", "", ""); err == nil {
		t.Fatal("expected error for nil client")
	}
}

func TestListArtifactsForwardsOptions(t *testing.T) {
	t.Parallel()

	const (
		artifactPath = "models/weights"
		pageToken    = "next/+token"
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/2.0/mlflow/artifacts/list" {
			t.Errorf("path = %q, want /api/2.0/mlflow/artifacts/list", r.URL.Path)
		}
		query := r.URL.Query()
		if got := query.Get("run_id"); got != "run-1" {
			t.Errorf("run_id = %q, want run-1", got)
		}
		if got := query.Get("path"); got != artifactPath {
			t.Errorf("path query = %q, want %q", got, artifactPath)
		}
		if got := query.Get("page_token"); got != pageToken {
			t.Errorf("page_token = %q, want %q", got, pageToken)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"root_uri":"mlflow-artifacts:/experiments/1/runs/run-1/artifacts",
			"files":[{"path":"models/weights/model.bin","is_dir":false,"file_size":42}],
			"next_page_token":"next-page"
		}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	result, err := client.ListArtifacts("run-1", artifactPath, pageToken)
	if err != nil {
		t.Fatalf("ListArtifacts() err = %v", err)
	}
	if len(result.Files) != 1 {
		t.Fatalf("len(Files) = %d, want 1", len(result.Files))
	}
	if got := result.Files[0].Path; got != "models/weights/model.bin" {
		t.Errorf("Files[0].Path = %q, want models/weights/model.bin", got)
	}
	if got := result.Files[0].FileSize; got != 42 {
		t.Errorf("Files[0].FileSize = %d, want 42", got)
	}
	if got := result.NextPageToken; got != "next-page" {
		t.Errorf("NextPageToken = %q, want next-page", got)
	}
}

func TestListArtifactsRejectsEmptyRunID(t *testing.T) {
	t.Parallel()

	requestReceived := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case requestReceived <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	for _, runID := range []string{"", " \t "} {
		if _, err := client.ListArtifacts(runID, "", ""); err == nil {
			t.Errorf("ListArtifacts(%q) expected an error for empty run ID", runID)
		} else if !strings.Contains(err.Error(), "run ID is required") {
			t.Errorf("ListArtifacts(%q) err = %q, want run ID validation error", runID, err)
		}
	}
	select {
	case <-requestReceived:
		t.Fatal("ListArtifacts() sent a request for an empty run ID")
	default:
	}
}

func TestListArtifactsMapsMLflowError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error_code":"INVALID_PARAMETER_VALUE","message":"bad artifact path"}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL).WithContext(t.Context())
	_, err := client.ListArtifacts("run-1", "bad/path", "")
	if err == nil {
		t.Fatal("ListArtifacts() expected an error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, http.StatusBadRequest)
	}
	if apiErr.MLFlowError == nil {
		t.Fatal("MLFlowError is nil")
	}
	if apiErr.MLFlowError.ErrorCode != "INVALID_PARAMETER_VALUE" {
		t.Errorf("ErrorCode = %q, want INVALID_PARAMETER_VALUE", apiErr.MLFlowError.ErrorCode)
	}
	if apiErr.MLFlowError.Message != "bad artifact path" {
		t.Errorf("Message = %q, want bad artifact path", apiErr.MLFlowError.Message)
	}
}
