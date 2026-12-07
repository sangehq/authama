package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The golangci-lint a contributor is told to install is the one CI runs, so a
// local lint reports what CI reports (audit 2026-12-07 F-019).
func TestLocalLintVersionMatchesCI(t *testing.T) {
	top := repoTop(t)
	mk, err := os.ReadFile(filepath.Join(top, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	local := regexp.MustCompile(`(?m)^GOLANGCI_LINT_VERSION := (v\d+\.\d+\.\d+)$`).FindSubmatch(mk)
	if local == nil {
		t.Fatal("Makefile has no GOLANGCI_LINT_VERSION := vX.Y.Z")
	}
	ci, err := os.ReadFile(filepath.Join(top, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	pins := regexp.MustCompile(`(?m)^\s+version: (v\d+\.\d+\.\d+)\s*$`).FindAllSubmatch(ci, -1)
	if len(pins) == 0 {
		t.Fatal("ci.yml pins no golangci-lint version, so there is nothing to compare")
	}
	for _, p := range pins {
		if string(p[1]) != string(local[1]) {
			t.Errorf("ci.yml pins golangci-lint %s, the Makefile %s", p[1], local[1])
		}
	}
	if regexp.MustCompile(`golangci-lint@latest`).Match(mk) {
		t.Error("the Makefile still offers golangci-lint@latest")
	}
}
