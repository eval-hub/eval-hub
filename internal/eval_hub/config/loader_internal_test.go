package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadProviderDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "provider.yaml")
	content := "id: metadata_provider\nname: Metadata Provider\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("write provider: %v", err)
	}

	raw, err := readProviderDocument(path)
	if err != nil {
		t.Fatalf("readProviderDocument() = %v, want nil", err)
	}
	if string(raw) != content {
		t.Fatalf("readProviderDocument() = %q, want %q", raw, content)
	}

	if _, err := readProviderDocument(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("readProviderDocument(missing) = nil, want error")
	}
	if _, err := readProviderDocument(filepath.Join(dir, "..", "outside.yaml")); err == nil {
		t.Fatal("readProviderDocument(outside) = nil, want error")
	}
}
