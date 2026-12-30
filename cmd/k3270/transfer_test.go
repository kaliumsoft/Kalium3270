package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadRefusesOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.txt")
	if err := os.WriteFile(path, []byte("last good copy"), 0600); err != nil {
		t.Fatal(err)
	}
	err := transferFile(context.Background(), nil, "DATA", "", path, "tso", false)
	if !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "last good copy" {
		t.Fatal("existing file changed", string(data), err)
	}
}
