package testhelpers

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eval-hub/eval-hub/internal/eval_hub/validation"
	"github.com/eval-hub/eval-hub/internal/safefile"
	"github.com/go-playground/validator/v10"
)

// RepoRoot returns the source checkout root independently of the working directory.
func RepoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("runtime.Caller failed")
	}

	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "VERSION")); err == nil {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find repo root (go.mod and VERSION)")
		}
		dir = parent
	}
}

// RepoVersion returns the trimmed contents of the repository VERSION file.
func RepoVersion() (string, error) {
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}
	data, err := safefile.ReadFile(root, "VERSION")
	if err != nil {
		return "", fmt.Errorf("read VERSION: %w", err)
	}
	version := strings.TrimSpace(string(data))
	if version == "" {
		return "", fmt.Errorf("VERSION file is empty")
	}
	return version, nil
}

// Version returns the trimmed contents of the repository VERSION file.
func Version(t *testing.T) string {
	t.Helper()

	version, err := RepoVersion()
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func NewValidator(t *testing.T) *validator.Validate {
	t.Helper()

	validate, err := validation.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	return validate
}
