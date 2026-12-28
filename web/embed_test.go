package web

import (
	"io/fs"
	"strings"
	"testing"
)

func TestDistContainsBuiltShellAssets(t *testing.T) {
	index, err := Dist.ReadFile("dist/index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	if !strings.Contains(string(index), "Moneyrows") {
		t.Fatalf("embedded index.html does not contain the application shell")
	}

	var jsFound, cssFound bool
	err = fs.WalkDir(Dist, "dist", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, readErr := Dist.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		real := len(data) > 0 && !strings.Contains(string(data), "<!doctype html>")
		jsFound = jsFound || strings.HasSuffix(path, ".js") && real
		cssFound = cssFound || strings.HasSuffix(path, ".css") && real
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded dist: %v", err)
	}
	if !jsFound {
		t.Error("embedded dist has no real JavaScript asset")
	}
	if !cssFound {
		t.Error("embedded dist has no real CSS asset")
	}
}
