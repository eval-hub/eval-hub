package testhelpers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	got := Version(t)
	want, err := RepoVersion()
	if err != nil {
		t.Fatalf("RepoVersion() = %v", err)
	}
	if got != want {
		t.Fatalf("Version() = %q, want %q", got, want)
	}
}

func TestNewValidator(t *testing.T) {
	validate := NewValidator(t)
	if validate == nil {
		t.Fatal("NewValidator() returned nil")
	}
}

func TestRepoVersion(t *testing.T) {
	t.Chdir(t.TempDir())

	root, err := RepoRoot()
	if err != nil {
		t.Fatalf("RepoRoot() = %v", err)
	}
	wantBytes, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	want := strings.TrimSpace(string(wantBytes))

	got, err := RepoVersion()
	if err != nil {
		t.Fatalf("RepoVersion() = %v", err)
	}
	if got != want {
		t.Fatalf("RepoVersion() = %q, want %q", got, want)
	}
}
