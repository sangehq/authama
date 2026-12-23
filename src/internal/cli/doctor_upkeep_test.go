package cli

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/inventory"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/change"
	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/mutation"
	"github.com/sangehq/authama/src/internal/util/paths"
)

// staleRecords gives the home two records no manifest key owns: one whose key
// is gone from disk, and one whose private key is still there.
func staleRecords(t *testing.T, p paths.Paths) {
	t.Helper()
	dir := filepath.Join(p.SSHDir, "profiles", "work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "still-here"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inv := inventory.New()
	inv.Keys["SHA256:gone"] = inventory.KeyRecord{Path: "~/.ssh/profiles/work/gone"}
	inv.Keys["SHA256:here"] = inventory.KeyRecord{Path: "~/.ssh/profiles/work/still-here"}
	if err := inv.Save(p.Inventory()); err != nil {
		t.Fatal(err)
	}
}

func recorded(t *testing.T, p paths.Paths, fp string) bool {
	t.Helper()
	inv, err := inventory.Load(p.Inventory())
	if err != nil {
		t.Fatal(err)
	}
	_, ok := inv.Keys[fp]
	return ok
}

// --fix drops the record of a key that is gone, says so first, and keeps the
// record of one whose files are still there.
func TestDoctorFixDropsRecordsOfGoneKeys(t *testing.T) {
	p := editHome(t)
	staleRecords(t, p)
	out, _ := runErr(t, "doctor", "--fix", "--dry-run")
	if !strings.Contains(out, "drop the inventory record SHA256:gone") || strings.Contains(out, "SHA256:here") {
		t.Fatalf("dry run:\n%s", out)
	}
	if !recorded(t, p, "SHA256:gone") {
		t.Fatal("--dry-run dropped the record")
	}
	out, _ = runErr(t, "doctor", "--fix", "--yes")
	if !strings.Contains(out, "dropped 1 inventory record(s)") {
		t.Errorf("fix:\n%s", out)
	}
	if recorded(t, p, "SHA256:gone") || !recorded(t, p, "SHA256:here") {
		t.Error("--fix should drop the gone key's record and keep the other")
	}
}

// dockerLogin is a docker config holding a login of its own.
func dockerLogin() string {
	return fmt.Sprintf(`{"auths":{"ghcr.io":{"auth":%q}}}`, rand.Text())
}

func looseDocker(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func ownerOnlyMode(t *testing.T, path string) bool {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm() == 0o600
}

// A docker config others can read is a note while it holds no credential, and
// fails --strict when it does. --fix lists it and tightens it either way.
func TestDoctorJudgesTheDockerConfigByWhatItHolds(t *testing.T) {
	editHome(t)
	run(t, "ssh", "config", "render", "--yes")
	path := looseDocker(t, `{"auths":{},"credsStore":"osxkeychain"}`)
	out, err := runErr(t, "doctor", "--strict")
	if err != nil || !strings.Contains(out, "holds no credential") {
		t.Fatalf("a config without a credential should pass --strict with a note (%v):\n%s", err, out)
	}
	if out, _ := runErr(t, "doctor", "--fix", "--dry-run"); !strings.Contains(out, "owner-only: "+path) || ownerOnlyMode(t, path) {
		t.Fatalf("--dry-run should list the file and leave it:\n%s", out)
	}
	if err := os.WriteFile(path, []byte(dockerLogin()), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runErr(t, "doctor", "--strict"); err == nil || !strings.Contains(out, "group/world-readable") {
		t.Errorf("a config with a credential should fail --strict:\n%s", out)
	}
	run(t, "doctor", "--fix", "--yes")
	if !ownerOnlyMode(t, path) {
		t.Error("--fix left the file readable by others")
	}
}

// The web's fix does the same as the CLI's: the preview names the token file
// and the record and touches neither, and applying it fixes both.
func TestWebDoctorFixCoversTokenFilesAndRecords(t *testing.T) {
	p := editHome(t)
	staleRecords(t, p)
	path := looseDocker(t, dockerLogin())
	t.Cleanup(mutation.Release)
	ch := change.DoctorFix()
	plan, err := change.Preview(p, ch)
	if err != nil || plan.Err != "" {
		t.Fatalf("%v %s", err, plan.Err)
	}
	if !strings.Contains(strings.Join(plan.Effects, "\n"), path) || !strings.Contains(plan.Output, "dropped 1 inventory record(s)") {
		t.Errorf("effects %q, output %q", plan.Effects, plan.Output)
	}
	if ownerOnlyMode(t, path) || !recorded(t, p, "SHA256:gone") {
		t.Fatal("the preview changed the home")
	}
	if _, _, err := change.Apply(p, ch, plan.Hash, 10, history.SourceWeb); err != nil {
		t.Fatal(err)
	}
	if !ownerOnlyMode(t, path) || recorded(t, p, "SHA256:gone") || !recorded(t, p, "SHA256:here") {
		t.Error("applying it should tighten the file and drop only the gone key's record")
	}
}

// Reserving a managed key by profile/key stops doctor failing on it, shows in
// key list and show, and ends when a host takes the key.
func TestKeyReserveManagedLifecycle(t *testing.T) {
	p := editHome(t)
	run(t, "ssh", "profile", "add", "work")
	run(t, "ssh", "key", "add", "work", "work_ci-ed25519")
	run(t, "ssh", "config", "render", "--yes")
	if out, err := runErr(t, "doctor"); err == nil || !strings.Contains(out, "unwired") {
		t.Fatalf("the key should start unwired and failing:\n%s", out)
	}
	before, _ := os.ReadFile(p.Manifest())
	run(t, "ssh", "key", "reserve", "work/work_ci-ed25519", "--for", "the CI runner", "--dry-run")
	if after, _ := os.ReadFile(p.Manifest()); string(after) != string(before) {
		t.Fatal("--dry-run changed the manifest")
	}
	run(t, "ssh", "key", "reserve", "work/work_ci-ed25519", "--for", "the CI runner", "--note", "not made yet", "--yes")
	want := "work/work_ci-ed25519 - reserved for the CI runner: not made yet"
	if out, err := runErr(t, "doctor", "--strict"); err != nil || !strings.Contains(out, want) || strings.Contains(out, "unwired") {
		t.Fatalf("doctor after reserving (%v):\n%s", err, out)
	}
	if out := run(t, "ssh", "key", "list"); !strings.Contains(out, want) || strings.Contains(out, "unwired") {
		t.Errorf("key list:\n%s", out)
	}
	if out := run(t, "ssh", "show", "work/work_ci-ed25519"); !strings.Contains(out, "kept on purpose") || strings.Contains(out, "UNWIRED") {
		t.Errorf("show:\n%s", out)
	}
	for _, bad := range []string{"work/nope", "nobody/work_ci-ed25519"} {
		if _, err := runErr(t, "ssh", "key", "reserve", bad, "--yes"); err == nil {
			t.Errorf("reserved %s", bad)
		}
	}
	run(t, "ssh", "key", "unreserve", "work/work_ci-ed25519", "--yes")
	if out, err := runErr(t, "doctor"); err == nil || !strings.Contains(out, "unwired") {
		t.Errorf("after unreserve the key is unwired again:\n%s", out)
	}
	run(t, "ssh", "key", "reserve", "work/work_ci-ed25519", "--yes")
	run(t, "ssh", "host", "add", "work", "ci", "--hostname", "ci.example", "-u", "me")
	run(t, "ssh", "host", "edit", "work", "ci", "--key-name", "work_ci-ed25519")
	m, err := manifest.Load(p.Manifest())
	if err != nil || manifest.IsReserved(m, "work/work_ci-ed25519") {
		t.Errorf("a host using the key should end its reservation (%v)", err)
	}
	if _, err := runErr(t, "ssh", "key", "reserve", "work/work_ci-ed25519", "--yes"); err == nil {
		t.Error("reserved a key a host uses")
	}
}
