package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every docs page ends at the README's documentation index, exactly once, at
// the depth its folder needs (audit 2026-12-07 F-021: 9 of 79 pages had none).
func TestEveryDocsPageLinksBackToTheIndex(t *testing.T) {
	top := repoTop(t)
	docs := filepath.Join(top, "docs")
	pages := 0
	err := filepath.WalkDir(docs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		pages++
		rel, _ := filepath.Rel(top, p)
		depth := strings.Count(filepath.ToSlash(rel), "/")
		want := "[← Docs index](" + strings.Repeat("../", depth) + "README.md#documentation)"
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if n := strings.Count(string(b), "[← Docs index]("); n != 1 || !strings.Contains(string(b), want) {
			t.Errorf("%s: want exactly one %s, found %d index links", filepath.ToSlash(rel), want, n)
		} else if lines := strings.Split(strings.TrimRight(string(b), "\n "), "\n"); !strings.Contains(lines[len(lines)-1], want) {
			t.Errorf("%s: the index link is not the page's last line; it ends with %q", filepath.ToSlash(rel), lines[len(lines)-1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 79 pages on 2026-12-07; a walk that stops finding them must not pass.
	if pages < 70 {
		t.Fatalf("read %d docs pages, expected at least 70", pages)
	}
}
