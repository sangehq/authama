package savedsel

import (
	"fmt"
	"sync"
	"testing"
)

// Two schedule changes at once (two browser tabs, or the web UI and the CLI)
// both land: AddSchedule reads, changes and writes exports/schedules.json
// under a lock, so neither writes back a list read before the other's change
// (audit 2026-12-07 F-007).
func TestConcurrentScheduleChangesAreAllKept(t *testing.T) {
	p := home(t)
	dir := t.TempDir()
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- AddSchedule(p, Schedule{Selection: fmt.Sprintf("sel%02d", i), Format: "csv", Folder: dir})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := Schedules(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != n {
		t.Fatalf("%d of %d concurrent schedules were kept", len(all), n)
	}
}

// Removals at once all land too: RemoveSchedules holds the same lock (audit
// 2026-12-22 F-036).
func TestConcurrentScheduleRemovalsAllLand(t *testing.T) {
	p := home(t)
	dir := t.TempDir()
	const n = 24
	for i := 0; i < n; i++ {
		if err := AddSchedule(p, Schedule{Selection: fmt.Sprintf("sel%02d", i), Format: "csv", Folder: dir}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n-1; i++ { // all but the last
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := RemoveSchedules(p, fmt.Sprintf("sel%02d", i), "")
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := Schedules(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Selection != "sel23" {
		t.Fatalf("after %d concurrent removals %d schedules are left, want only sel23", n-1, len(all))
	}
}
