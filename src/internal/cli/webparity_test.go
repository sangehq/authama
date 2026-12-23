package cli

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/inventory"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/change"
	"github.com/sangehq/authama/src/internal/services/editor"
	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/keysvc"
	"github.com/sangehq/authama/src/internal/services/mutation"
	"github.com/sangehq/authama/src/internal/services/snapshots"
	"github.com/sangehq/authama/src/internal/util/paths"
	"github.com/sangehq/authama/src/internal/util/testcred"
)

// Generated per run (internal/util/testcred), never written down.
var (
	credSecretA      = testcred.Secret("secreta")
	credSecretB      = testcred.Secret("secretb")
	credSecretParity = testcred.Secret("secretparity")
)

// Every change the web offers must leave the home exactly as the CLI command
// it stands for does. Each case runs the CLI in one home and the change, through
// Preview and Apply, in an identical second home, then compares every file
// either could have written.

func ptr[T any](v T) *T { return &v }

// twinHomes builds a home by running setup through the CLI, then copies it.
func twinHomes(t *testing.T, setup [][]string) (cli, web paths.Paths) {
	t.Helper()
	cli = editHome(t)
	for _, args := range setup {
		run(t, args...)
	}
	mutation.Release()
	base := t.TempDir()
	web = paths.Paths{SSHDir: filepath.Join(base, ".ssh"), ConfigDir: filepath.Join(base, "cfg")}
	copyTree(t, cli.SSHDir, web.SSHDir)
	copyTree(t, cli.ConfigDir, web.ConfigDir)
	return cli, web
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.Walk(from, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if fi.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, fi.Mode().Perm()); err != nil {
			return err
		}
		// Snapshots are ordered by modification time, so the copy keeps it.
		return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	})
	if err != nil {
		t.Fatal(err)
	}
}

// stateOf reads the files a change may write, with the home's own paths
// replaced so two homes compare equal when they hold the same thing. Two mints
// of the same key differ in their bytes, so key blobs, fingerprints and private
// key contents compare by shape: the same keys, in the same places, recorded
// the same way.
func stateOf(t *testing.T, p paths.Paths) map[string]string {
	t.Helper()
	out := map[string]string{}
	if b, err := os.ReadFile(p.Manifest()); err == nil {
		out["manifest.json"] = string(b)
	}
	if b, err := os.ReadFile(p.Providers()); err == nil {
		out["providers.json"] = string(b)
	}
	out["inventory.json"] = inventoryShape(t, p)
	out["key-events.json"] = eventsShape(t, p)
	// Snapshot counts are compared for prune only (see the case): the web takes
	// a snapshot before every change it makes, where the CLI's config render,
	// providers --export and doctor --fix take none.
	out["snapshots"] = fmt.Sprint(len(snapshots.List(p.SnapshotsDir())))
	bundles, _ := filepath.Glob(filepath.Join(p.DistDir(), "authama-*.age"))
	out["bundles"] = fmt.Sprint(len(bundles))
	for _, f := range []string{p.Manifest(), p.Inventory()} {
		if fi, err := os.Stat(f); err == nil {
			out["mode "+filepath.Base(f)] = fi.Mode().Perm().String()
		}
	}
	_ = filepath.Walk(p.SSHDir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(p.SSHDir, path)
		key := "ssh/" + filepath.ToSlash(rel)
		if !snapshots.Archivable(fi.Name()) {
			out[key] = "<present " + fi.Mode().Perm().String() + ">"
			return nil
		}
		b, _ := os.ReadFile(path)
		out[key] = volatile(strings.ReplaceAll(string(b), p.SSHDir, "<ssh>"))
		return nil
	})
	return out
}

var (
	keyBlob     = regexp.MustCompile(`(ssh-ed25519|ssh-rsa|ecdsa-sha2-[a-z0-9]+) [A-Za-z0-9+/=]{16,}`)
	fingerprint = regexp.MustCompile(`SHA256:[A-Za-z0-9+/=]{20,}`)
)

func volatile(s string) string {
	return fingerprint.ReplaceAllString(keyBlob.ReplaceAllString(s, "$1 <key>"), "<fingerprint>")
}

// inventoryShape is the inventory with its fingerprint keys dropped and its
// records in path order, so two homes holding different mints of the same
// keys compare equal.
func inventoryShape(t *testing.T, p paths.Paths) string {
	t.Helper()
	inv, err := inventory.Load(p.Inventory())
	if err != nil {
		return "unreadable: " + err.Error()
	}
	var recs []string
	for _, r := range inv.Keys {
		b, _ := json.Marshal(r)
		recs = append(recs, volatile(string(b)))
	}
	sort.Strings(recs)
	return strings.Join(recs, "\n")
}

// eventsShape is key-events.json by each record's path: which events it
// holds and where the key came from, not when, so two homes that did the
// same things a second apart compare equal.
func eventsShape(t *testing.T, p paths.Paths) string {
	t.Helper()
	inv, err := inventory.Load(p.Inventory())
	if err != nil {
		return "unreadable: " + err.Error()
	}
	var recs []string
	for fp, r := range inv.Keys {
		ev := inv.Events[fp]
		var kinds []string
		for k := range ev.At {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		recs = append(recs, r.Path+": "+ev.Origin+" "+strings.Join(kinds, ","))
	}
	sort.Strings(recs)
	return strings.Join(recs, "\n")
}

func TestEveryWebChangeMatchesItsCommand(t *testing.T) {
	setup := [][]string{
		{"ssh", "profile", "add", "work"},
		{"ssh", "host", "add", "work", "gh", "-H", "github.com", "-u", "git"},
		{"ssh", "host", "add", "work", "db", "-H", "db.example", "-u", "ops", "--tag", "prod"},
		{"ssh", "reconcile", "--yes", "--no-pin"},
		{"ssh", "key", "add", "work", "spare"},
		{"ssh", "host", "add", "work", "new01", "-H", "new01.example", "-u", "ops"},
	}
	// Changes that act outside the home are compared by what they did there:
	// each side gets its own stand-in docker and notifier, logging its calls.
	logs := map[string]string{}
	stubs := func(name, script string) func(t *testing.T, side string) {
		return func(t *testing.T, side string) {
			bin := t.TempDir()
			logs[side] = filepath.Join(bin, "calls.log")
			stubBin(t, bin, name, `printf '%s\n' "$*" >> "`+logs[side]+`"`+"\n"+script)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
	// The web asks `docker context inspect` once per preview, so reads are
	// left out: what must match is every call that changes something. Each
	// side has its own home, so paths under it are compared by name.
	writes := func(side string) string {
		b, _ := os.ReadFile(logs[side])
		var keep []string
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if !strings.Contains(l, " inspect ") {
				keep = append(keep, sameIconPath(l))
			}
		}
		return strings.Join(keep, "\n")
	}
	sameCalls := func(t *testing.T) {
		a, b := writes("cli"), writes("web")
		if a == "" || a != b {
			t.Errorf("the two sides made different calls:\n--- cli\n%s--- web\n%s", a, b)
		}
	}
	// The notification both sides send is compared where a stub can record it:
	// on macOS go-notifykit runs /usr/bin/osascript by absolute path.
	notifyCalls := func(t *testing.T) {
		if runtime.GOOS == "darwin" {
			t.Skip("no stubbable notification backend on macOS")
		}
		sameCalls(t)
	}
	needsAge := func(t *testing.T, _ string) {
		if !hasAge() {
			t.Skip("age not installed")
		}
		if os.Getenv("AUTHAMA_AGE_RECIPIENT") == "" {
			recipient, _ := ageIdentity(t)
			t.Setenv("AUTHAMA_AGE_RECIPIENT", recipient)
		}
	}
	// The token changes write outside the home. Each side gets its own token
	// files, through the variables npm and Composer themselves read, so the
	// two can be compared and neither reaches a real one.
	tokenFiles := map[string]string{}
	tokenSide := func(seed bool) func(t *testing.T, side string) {
		return func(t *testing.T, side string) {
			dir := t.TempDir()
			t.Setenv("NPM_CONFIG_USERCONFIG", filepath.Join(dir, ".npmrc"))
			t.Setenv("COMPOSER_HOME", filepath.Join(dir, "composer"))
			t.Setenv("GH_TOKEN", credSecretParity)
			tokenFiles[side] = dir
			if seed {
				body := "//registry.npmjs.org/:_authToken=" + credSecretA + "\n//npm.example.com/:_authToken=" + credSecretB + "\n"
				if err := os.WriteFile(filepath.Join(dir, ".npmrc"), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// sameTokenFiles checks the web side's file holds what the change was for
	// and lacks what it removed, then that both sides wrote the same bytes.
	sameTokenFiles := func(want, holds, lacks string) func(t *testing.T) {
		return func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join(tokenFiles["web"], want))
			if err != nil || !strings.Contains(string(b), holds) || (lacks != "" && strings.Contains(string(b), lacks)) {
				t.Errorf("the web side's %s should hold %q and not %q (%v):\n%s", want, holds, lacks, err, b)
			}
			for _, rel := range []string{".npmrc", filepath.Join("composer", "auth.json")} {
				a, errA := os.ReadFile(filepath.Join(tokenFiles["cli"], rel))
				w, errW := os.ReadFile(filepath.Join(tokenFiles["web"], rel))
				if (errA == nil) != (errW == nil) || string(a) != string(w) {
					t.Errorf("%s differs:\n--- cli (%v)\n%s--- web (%v)\n%s", rel, errA, a, errW, w)
				}
			}
		}
	}
	// go-notifykit is off under go test; turn it on and name the stubbed
	// backend, so neither side assembles the macOS helper app.
	notifierStub := func(name string) func(t *testing.T, side string) {
		stub := stubs(name, "")
		return func(t *testing.T, side string) {
			t.Setenv("NOTIFYKIT_DESKTOP", "1")
			t.Setenv("NOTIFYKIT_BACKEND", name)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			stub(t, side)
		}
	}
	// On macOS go-notifykit runs /usr/bin/osascript by absolute path, which no
	// stub can stand in for, so both sides deliver nothing ("none") and must
	// still agree; Linux compares real calls to a stubbed notify-send.
	notifier := notifierStub("notify-send")
	if runtime.GOOS == "darwin" {
		notifier = notifierStub("none")
	}
	// A VM host whose VM the (stubbed) hypervisor no longer lists.
	goneVM := func(p paths.Paths) {
		m, _ := manifest.Load(p.Manifest())
		prof := m.Profiles["work"]
		prof.Hosts = append(prof.Hosts, manifest.Host{Alias: "devbox", Hostname: "devbox", User: "dev",
			VM: &manifest.VMSpec{Hypervisor: "lima", Name: "gone"}})
		m.SetProfile("work", prof)
		_ = m.Save(p.Manifest())
	}
	limaLists := func(t *testing.T, side string) {
		stubs("limactl", `[ "$1" = list ] && printf '%s\n' '{"name":"default","status":"Stopped"}'`)(t, side)
		t.Setenv("AUTHAMA_VM_HYPERVISORS", "lima")
	}
	// One loose keypair, the same bytes in both homes.
	var looseKey, loosePub []byte
	loose := func(p paths.Paths) {
		if looseKey == nil {
			dir, err := os.MkdirTemp("", "loose")
			if err != nil {
				return
			}
			defer func() { _ = os.RemoveAll(dir) }()
			k := filepath.Join(dir, "k")
			if err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "docker devbox", "-f", k).Run(); err != nil {
				return
			}
			looseKey, _ = os.ReadFile(k)
			loosePub, _ = os.ReadFile(k + ".pub")
		}
		_ = os.WriteFile(filepath.Join(p.SSHDir, "loose-vm"), looseKey, 0o600)
		_ = os.WriteFile(filepath.Join(p.SSHDir, "loose-vm.pub"), loosePub, 0o644)
	}
	// The schedule is installed into a throwaway home with a stubbed
	// scheduler, so the test never registers a real job.
	schedHomes := map[string]string{}
	schedSide := func(t *testing.T, side string) {
		dir := t.TempDir()
		schedHomes[side] = dir
		t.Setenv("HOME", dir)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
		for _, n := range []string{"launchctl", "systemctl", "crontab", "schtasks"} {
			stubBin(t, dir, n, "exit 0")
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	sameSchedule := func(t *testing.T) {
		list := func(side string) map[string]string {
			out := map[string]string{}
			_ = filepath.WalkDir(schedHomes[side], func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() && !strings.Contains(path, "launchctl") {
					rel, _ := filepath.Rel(schedHomes[side], path)
					b, _ := os.ReadFile(path)
					out[rel] = string(b)
				}
				return nil
			})
			return out
		}
		a, b := list("cli"), list("web")
		if len(a) != len(b) {
			t.Errorf("the two sides installed different files:\n--- cli %v\n--- web %v", a, b)
		}
		found := false
		for k, v := range a {
			if b[k] != v {
				t.Errorf("%s differs", k)
			}
			found = found || (strings.Contains(v, "sync") && strings.Contains(v, "--quiet") && strings.Contains(v, "--yes"))
		}
		if !found && runtime.GOOS != "windows" {
			t.Errorf("no installed file runs the sync: %v", a)
		}
	}
	// Another machine's ~/.ssh, whose config names a key beside it that
	// import adopts by copying it in.
	importSrc := filepath.Join(t.TempDir(), "other-ssh")
	_ = os.MkdirAll(importSrc, 0o700)
	_ = os.WriteFile(filepath.Join(importSrc, "config"),
		[]byte("Host legacy\n  HostName legacy.example\n  User ops\n  IdentityFile ~/.ssh/legacy_key\n"), 0o600)
	importKey := make([]byte, 48)
	_, _ = rand.Read(importKey)
	_ = os.WriteFile(filepath.Join(importSrc, "legacy_key"), importKey, 0o600)

	withHostService := func(p paths.Paths) {
		r := editor.RoutesOf(editor.New(p))
		if _, err := r.UpsertHost("work", "db", editor.HostFields{RouteFields: editor.RouteFields{Services: []string{"cloudflare-warp"}}}); err != nil {
			panic(err)
		}
	}
	withCatalogService := func(p paths.Paths) {
		if err := editor.New(p).UpsertService(manifest.ServiceSpec{Name: "cf-prod", Kind: "cloudflare-access", Label: "Prod Access"}); err != nil {
			panic(err)
		}
	}
	// withRoutes gives db a second name, a variant and an option on both, as
	// the route cases change them.
	withRoutes := func(p paths.Paths) {
		r := editor.RoutesOf(editor.New(p))
		set := [][2]string{{"Compression", "yes"}}
		if _, err := r.UpsertHost("work", "db", editor.HostFields{AddAliases: []string{"db-a"},
			RouteFields: editor.RouteFields{SetOptions: set, Comment: ptr("the db box")}}); err != nil {
			panic(err)
		}
		if _, err := r.SetVariant("work", "db", "warp", editor.VariantFields{Hostname: ptr("10.116.0.3"),
			RouteFields: editor.RouteFields{Proxy: ptr("none"), SetOptions: set}}); err != nil {
			panic(err)
		}
	}
	// handEdited renders db's routes, then types a line into its managed block.
	handEdited := func(p paths.Paths) {
		withRoutes(p)
		mutation.Release()
		plan, err := change.Preview(p, change.ConfigRender())
		if err == nil {
			_, _, err = change.Apply(p, change.ConfigRender(), plan.Hash, 10, history.SourceWeb)
		}
		if err != nil {
			panic(err)
		}
		edited := false
		_ = filepath.Walk(p.SSHDir, func(path string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() {
				return nil
			}
			b, _ := os.ReadFile(path)
			if s := string(b); strings.Contains(s, "Managed by authama") && strings.Contains(s, "\nHost db db-a\n") {
				edited = os.WriteFile(path, []byte(strings.Replace(s, "\nHost db db-a\n", "\nHost db db-a\n    ServerAliveCountMax 4\n", 1)), 0o600) == nil
			}
			return nil
		})
		if !edited {
			panic("no managed file holds Host db db-a")
		}
	}

	cases := []struct {
		name  string
		cli   []string
		ch    change.Change
		pre   func(p paths.Paths)             // applied to both homes first
		env   func(t *testing.T, side string) // before each side runs
		check func(t *testing.T)              // after both have
	}{
		{"profile add", []string{"ssh", "profile", "add", "home", "--key-comment", "{profile} laptop"},
			change.ProfileAdd("home", "", "", "{profile} laptop"), nil, nil, nil},
		{"profile edit", []string{"ssh", "profile", "edit", "work", "--key-scope", "shared", "--key-name", "work_all"},
			change.ProfileEdit("work", ptr("shared"), ptr("work_all")), nil, nil, nil},
		{"profile delete", []string{"ssh", "profile", "delete", "work", "--yes"}, change.ProfileDelete("work"), nil, nil, nil},
		{"host add", []string{"ssh", "host", "add", "work", "web", "-H", "web.example", "-u", "deploy", "-p", "2222", "--tag", "a", "--tag", "b"},
			change.HostAdd("work", "web", change.HostInput{Hostname: ptr("web.example"), User: ptr("deploy"), Port: ptr(2222),
				Tags: &[]string{"a", "b"}}), nil, nil, nil},
		{"host edit", []string{"ssh", "host", "edit", "work", "db", "-u", "root", "--tag", ""},
			change.HostEdit("work", "db", change.HostInput{User: ptr("root"), Tags: &[]string{""}}), nil, nil, nil},
		{"host delete", []string{"ssh", "host", "delete", "work", "db", "--yes"}, change.HostDelete("work", "db"), nil, nil, nil},
		{"host add with routes", []string{"ssh", "host", "add", "work", "web", "-H", "web.example", "-u", "deploy",
			"--alias", "web-cf", "--proxy", "cloudflared", "--connect-timeout", "10", "--option", "ServerAliveInterval=30",
			"--section", "prod: Cloudflare Access", "--comment", "the web box"},
			change.HostAdd("work", "web", change.HostInput{Hostname: ptr("web.example"), User: ptr("deploy"),
				AddAliases: []string{"web-cf"}, RouteInput: change.RouteInput{Proxy: ptr("cloudflared"), ConnectTimeout: ptr(10),
					Options: [][2]string{{"ServerAliveInterval", "30"}}, Section: ptr("prod: Cloudflare Access"), Comment: ptr("the web box")}}),
			nil, nil, nil},
		{"host add --update", []string{"ssh", "host", "add", "work", "db", "-H", "db2.example", "-u", "ops", "--update",
			"--proxy-command", "nc -X 5 -x proxy:1080 %h %p"},
			change.HostAdd("work", "db", change.HostInput{Hostname: ptr("db2.example"), User: ptr("ops"), Update: true,
				RouteInput: change.RouteInput{ProxyCommand: ptr("nc -X 5 -x proxy:1080 %h %p")}}), nil, nil, nil},
		{"host edit routes", []string{"ssh", "host", "edit", "work", "db", "--alias", "db-b", "--remove-alias", "db-a",
			"--proxy-jump", "bastion", "--unset-option", "Compression", "--comment", ""},
			change.HostEdit("work", "db", change.HostInput{AddAliases: []string{"db-b"}, RemoveAliases: []string{"db-a"},
				RouteInput: change.RouteInput{ProxyJump: ptr("bastion"), Unset: []string{"Compression"}, Comment: ptr("")}}),
			withRoutes, nil, nil},
		{"host variant set", []string{"ssh", "host", "variant", "set", "work", "db", "warp", "-H", "10.116.0.3", "-p", "2222",
			"--proxy", "none", "--connect-timeout", "10", "--option", "ServerAliveInterval=20", "--section", "prod: WARP"},
			change.HostVariantSet("work", "db", "warp", change.VariantInput{Hostname: ptr("10.116.0.3"), Port: ptr(2222),
				RouteInput: change.RouteInput{Proxy: ptr("none"), ConnectTimeout: ptr(10),
					Options: [][2]string{{"ServerAliveInterval", "20"}}, Section: ptr("prod: WARP")}}), nil, nil, nil},
		{"host variant edit", []string{"ssh", "host", "variant", "set", "work", "db", "warp", "--unset-option", "Compression",
			"--proxy", "off"},
			change.HostVariantSet("work", "db", "warp", change.VariantInput{RouteInput: change.RouteInput{Proxy: ptr("off"),
				Unset: []string{"Compression"}}}), withRoutes, nil, nil},
		{"host variant remove", []string{"ssh", "host", "variant", "remove", "work", "db", "warp"},
			change.HostVariantRemove("work", "db", "warp"), withRoutes, nil, nil},
		{"host add --service", []string{"ssh", "host", "add", "work", "web", "-H", "web.example", "-u", "deploy",
			"--service", "cloudflare-access"},
			change.HostAdd("work", "web", change.HostInput{Hostname: ptr("web.example"), User: ptr("deploy"),
				RouteInput: change.RouteInput{Services: []string{"cloudflare-access"}}}), nil, nil, nil},
		{"host edit --service", []string{"ssh", "host", "edit", "work", "db", "--service", "tailscale",
			"--remove-service", "cloudflare-warp"},
			change.HostEdit("work", "db", change.HostInput{RouteInput: change.RouteInput{Services: []string{"tailscale"},
				RemoveServices: []string{"cloudflare-warp"}}}), withHostService, nil, nil},
		{"host variant set --service", []string{"ssh", "host", "variant", "set", "work", "db", "warp",
			"--service", "cloudflare-warp"},
			change.HostVariantSet("work", "db", "warp", change.VariantInput{RouteInput: change.RouteInput{Services: []string{"cloudflare-warp"}}}),
			withRoutes, nil, nil},
		{"service add", []string{"ssh", "service", "add", "cf-prod", "--kind", "cloudflare-access", "--label", "Prod Access"},
			change.ServiceUpsert(manifest.ServiceSpec{Name: "cf-prod", Kind: "cloudflare-access", Label: "Prod Access"}, false),
			nil, nil, nil},
		{"service edit", []string{"ssh", "service", "edit", "cf-prod", "--kind", "cloudflare-access", "--label", "Updated"},
			change.ServiceUpsert(manifest.ServiceSpec{Name: "cf-prod", Kind: "cloudflare-access", Label: "Updated"}, true),
			withCatalogService, nil, nil},
		{"service remove", []string{"ssh", "service", "remove", "cf-prod", "--yes"},
			change.ServiceRemove("cf-prod"), withCatalogService, nil, nil},
		{"config keep-edits", []string{"ssh", "config", "keep-edits", "--yes"}, change.ConfigKeepEdits(), handEdited, nil, nil},
		{"config render --force", []string{"ssh", "config", "render", "--force", "--yes"}, change.ConfigRenderWith(true),
			handEdited, nil, nil},
		{"key delete", []string{"ssh", "key", "delete", "work/spare", "--yes"},
			change.KeyDelete(manifest.KeyRef{Profile: "work", KeyName: "spare"}), nil, nil, nil},
		{"vm add", []string{"ssh", "vm", "add", "work", "devbox", "--hypervisor", "parallels", "--vm", "Ubuntu", "-u", "dev", "--yes"},
			change.VMAdd("work", "devbox", "parallels", "Ubuntu", "dev"), nil, nil, nil},
		{"config render", []string{"ssh", "config", "render", "--yes"}, change.ConfigRender(), nil, nil, nil},
		{"reconcile", []string{"ssh", "reconcile", "--yes", "--no-pin"}, change.Reconcile(), nil, nil, nil},
		{"keygen", []string{"ssh", "keygen", "work", "--no-pin", "--yes"}, change.Keygen("work"), nil, nil, nil},
		{"key add", []string{"ssh", "key", "add", "work", "extra", "--type", "ed25519", "--host", "new01"},
			change.KeyAdd("work", "extra", "ed25519", "new01"), nil, nil, nil},
		// A missing .pub is rebuilt from its private key; the web derives it from
		// the real private key, since a preview's copy holds none.
		{"key regen-pub", []string{"ssh", "key", "regen-pub", "work", "--yes"},
			change.KeyRegenPub(paths.Paths{}, keysvc.Selection{Selectors: []string{"work"}}), func(p paths.Paths) {
				pubs, _ := filepath.Glob(filepath.Join(p.SSHDir, "profiles", "work", "*gh*.pub"))
				if len(pubs) == 0 {
					panic("no .pub for work's gh key to remove")
				}
				for _, f := range pubs {
					if err := os.Remove(f); err != nil {
						panic(err)
					}
				}
			}, nil, nil},
		// The Naming page: the manifest's rules, one profile's, the key
		// template (which keeps every existing key name) and a profile's code.
		{"naming set", []string{"ssh", "naming", "set", "--envs=prd,stg", "--enforce=warn", "--start=1"},
			change.NamingSet("", change.NamingFields{Envs: &[]string{"prd", "stg"}, Enforce: ptr("warn"), Start: ptr(1)}), nil, nil, nil},
		{"naming set --profile", []string{"ssh", "naming", "set", "--profile", "work", "--alias={code}-{role}-{nn}", "--code-fallback=profile"},
			change.NamingSet("work", change.NamingFields{Alias: ptr("{code}-{role}-{nn}"), CodeFallback: ptr("profile")}), nil, nil, nil},
		{"naming key-template", []string{"ssh", "naming", "key-template", "{profile}_{alias}_k-{algo}", "--yes"},
			change.NamingKeyTemplate("", "{profile}_{alias}_k-{algo}"), nil, nil, nil},
		{"profile code", []string{"ssh", "profile", "edit", "work", "--code=wk"}, change.ProfileCode("work", "wk"), nil, nil, nil},
		{"providers export", []string{"ssh", "providers", "--export"}, change.ProvidersExport(), nil, nil, nil},
		{"settings init", []string{"settings", "init"}, change.SettingsInit(false), nil, nil, nil},
		{"token init", []string{"token", "init", "--target", "npm"}, change.TokenInit([]string{"npm"}), nil, nil, nil},
		{"profile add in a category", []string{"ssh", "profile", "add", "lab", "--category", "clients"},
			change.ProfileAddIn("lab", "", "", "", "clients"), nil, nil, nil},
		{"profile key comment", []string{"ssh", "profile", "edit", "work", "--key-comment", "{profile} {date}"},
			change.ProfileKeyComment("work", "{profile} {date}"), nil, nil, nil},
		{"snapshots prune", []string{"ssh", "snapshots", "prune", "--keep", "2"}, change.SnapshotsPrune(2), nil, nil, nil},
		{"doctor fix", []string{"doctor", "--fix"}, change.DoctorFix(), func(p paths.Paths) {
			_ = os.Chmod(p.Manifest(), 0o644)
		}, nil, nil},
		{"host apply", []string{"ssh", "host", "apply", "work", "--host", "db db2.example:2200 root db", "--host", "cache cache.example ops", "--yes"},
			change.HostApply("work", []editor.HostSpec{{Alias: "db", Hostname: "db2.example", Port: 2200, User: "root", Role: "db"},
				{Alias: "cache", Hostname: "cache.example", User: "ops"}}, false, ""), nil, nil, nil},
		{"host apply, new profile", []string{"ssh", "host", "apply", "lab", "box", "box.example", "me", "--category", "clients", "--yes"},
			change.HostApply("lab", []editor.HostSpec{{Alias: "box", Hostname: "box.example", User: "me"}}, false, "clients"), nil, nil, nil},
		{"profile category", []string{"ssh", "profile", "edit", "work", "--category", "clients"},
			change.ProfileCategory("work", "clients"), nil, nil, nil},
		{"profile purge", []string{"ssh", "profile", "delete", "work", "--purge", "--yes"}, change.ProfilePurge("work"), nil, needsAge, nil},
		{"clean", []string{"ssh", "clean", "--yes"}, change.Clean(false), func(p paths.Paths) {
			inv, err := inventory.Load(p.Inventory())
			if err != nil {
				return
			}
			// The same record in both homes: spare's, pointed at a key no
			// manifest entry owns.
			for fp, rec := range inv.Keys {
				if strings.HasSuffix(rec.Path, "/spare") {
					rec.Path = "~/.ssh/profiles/work/ghost-ed25519"
					inv.Keys[fp] = rec
				}
			}
			_ = inv.Save(p.Inventory())
		}, nil, nil},
		{"bundle", []string{"ssh", "bundle", "--keep", "1"}, change.Bundle(1), nil, needsAge, nil},
		{"vm docker-context", []string{"ssh", "vm", "docker-context", "devbox"}, change.VMDockerContext("devbox"), func(p paths.Paths) {
			m, _ := manifest.Load(p.Manifest())
			prof := m.Profiles["work"]
			prof.Hosts = append(prof.Hosts, manifest.Host{Alias: "devbox", Hostname: "devbox", User: "dev",
				VM: &manifest.VMSpec{Hypervisor: "lima", Name: "default"}})
			m.SetProfile("work", prof)
			_ = m.Save(p.Manifest())
		}, stubs("docker", `[ "$2" != inspect ]`), sameCalls},
		{"snapshots restore", []string{"ssh", "snapshots", "restore", "ssh-", "--yes"}, change.SnapshotRestore("", "ssh-", 10), func(p paths.Paths) {
			f, _ := os.OpenFile(filepath.Join(p.SSHDir, "config"), os.O_APPEND|os.O_WRONLY, 0o600)
			_, _ = f.WriteString("# edited after the snapshot\n")
			_ = f.Close()
		}, nil, nil},
		{"notify test", []string{"ssh", "notify", "test"}, change.NotifyTest(), nil, notifier, notifyCalls},
		{"audit notify", []string{"ssh", "audit", "--notify"}, change.AuditNotify(), nil, notifier, nil},
		{"token delete", []string{"token", "delete", "npm", "npm.example.com"},
			change.TokenDelete("npm", "npm.example.com"), nil, tokenSide(true), sameTokenFiles(".npmrc", credSecretA, "npm.example.com")},
		{"token apply", []string{"token", "apply", "--no-env-hint"}, change.TokenApply(), nil, tokenSide(false),
			sameTokenFiles(filepath.Join("composer", "auth.json"), credSecretParity, "")},
		{"vm sync", []string{"ssh", "vm", "sync", "--yes"}, change.VMSync(false), goneVM, limaLists, nil},
		{"vm adopt-key", []string{"ssh", "vm", "adopt-key", "loose-vm", "work", "devbox", "--hypervisor", "parallels", "--vm", "Ubuntu", "-u", "dev", "--yes"},
			change.VMAdoptKey("loose-vm", "work", "devbox", "parallels", "Ubuntu", "dev"), loose, nil, nil},
		{"vm schedule", []string{"ssh", "vm", "sync", "--install-schedule", "--yes"}, change.VMSchedule(true), nil, schedSide, sameSchedule},
		{"key reserve", []string{"ssh", "key", "reserve", "loose-vm", "--for", "devbox", "--note", "Docker VM, later", "--yes"},
			change.KeyReserve("loose-vm", "devbox", "Docker VM, later"), loose, nil, nil},
		{"key unreserve", []string{"ssh", "key", "unreserve", "loose-vm", "--yes"}, change.KeyUnreserve("loose-vm"), func(p paths.Paths) {
			loose(p)
			_ = editor.New(p).ReserveKey("loose-vm", manifest.ReservedKey{For: "devbox"})
		}, nil, nil},
		{"key reserve, managed", []string{"ssh", "key", "reserve", "work/spare", "--for", "the CI runner", "--yes"},
			change.KeyReserve("work/spare", "the CI runner", ""), nil, nil, nil},
		{"key unreserve, managed", []string{"ssh", "key", "unreserve", "work/spare", "--yes"}, change.KeyUnreserve("work/spare"), func(p paths.Paths) {
			_ = editor.New(p).ReserveManagedKey(manifest.KeyRef{Profile: "work", KeyName: "spare"}, manifest.KeyReservation{For: "the CI runner"})
		}, nil, nil},
		{"import", []string{"ssh", "import", importSrc, "--force", "--yes"},
			change.SSHImport(paths.Paths{}, importSrc, true), nil, nil, nil},
		{"key root", []string{"ssh", "key", "root", "keys", "--yes"}, change.KeyRoot("keys", "keys"), nil, nil, nil},
		{"key ack", []string{"ssh", "key", "ack", "work"}, change.KeyAck(keysvc.Selection{Selectors: []string{"work"}}), nil, nil, nil},
	}
	if len(cases) != 60 {
		t.Fatalf("%d cases; every change the web offers needs one", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cliHome, webHome := twinHomes(t, setup)
			ch := tc.ch
			// A restore reads its snapshot from the home it restores, which
			// exists only now.
			if ch.Command == "snapshots restore" {
				ch = change.SnapshotRestore(webHome.SnapshotsDir(), "ssh-", 10)
			}
			// regen-pub derives from the private keys of the home it is built for.
			if ch.Command == "key regen-pub" {
				ch = change.KeyRegenPub(webHome, keysvc.Selection{Selectors: []string{"work"}})
			}
			// import stands in for keys only in a copy of the home it is built for.
			if ch.Command == "import" {
				ch = change.SSHImport(webHome, importSrc, true)
			}
			if tc.pre != nil {
				tc.pre(cliHome)
				tc.pre(webHome)
			}
			mutation.Release()
			if tc.env != nil {
				tc.env(t, "cli")
			}
			if out, err := runIn(t, "", tc.cli...); err != nil && !errors.Is(err, errNotClean) {
				t.Fatalf("%v: %v\n%s", tc.cli, err, out)
			}
			mutation.Release()
			if tc.env != nil {
				tc.env(t, "web")
			}
			plan, err := change.Preview(webHome, ch)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Err != "" {
				t.Fatalf("the preview says it would fail: %s", plan.Err)
			}
			if _, _, err := change.Apply(webHome, ch, plan.Hash, 10, history.SourceWeb); err != nil {
				t.Fatalf("apply: %v", err)
			}
			if tc.check != nil {
				tc.check(t)
			}
			a, b := stateOf(t, cliHome), stateOf(t, webHome)
			var names []string
			for k := range a {
				names = append(names, k)
			}
			for k := range b {
				if _, ok := a[k]; !ok {
					names = append(names, k)
				}
			}
			sort.Strings(names)
			if len(names) < 3 {
				t.Fatalf("compared %d files; the comparison is not reaching the homes", len(names))
			}
			for _, n := range names {
				if n == "snapshots" && tc.name != "snapshots prune" {
					continue
				}
				if a[n] != b[n] {
					t.Errorf("%s differs:\n--- cli\n%s\n--- web\n%s", n, a[n], b[n])
				}
			}
		})
	}
}

// iconFlag is notify-send's --icon=<path>, which go-notifykit points at the
// icon it writes into the home's state directory.
var iconFlag = regexp.MustCompile(`--icon=\S*/`)

// sameIconPath keeps an icon argument's file name and drops the directory,
// which differs between two homes that are otherwise doing the same thing.
func sameIconPath(call string) string {
	return iconFlag.ReplaceAllString(call, "--icon=<state>/")
}

func TestSameIconPathComparesTheIconByName(t *testing.T) {
	a := sameIconPath("--app-name=authama --urgency=low --icon=/tmp/x/003/authama/notifykit/icon.png -- T B")
	b := sameIconPath("--app-name=authama --urgency=low --icon=/tmp/x/005/authama/notifykit/icon.png -- T B")
	if a != b || !strings.Contains(a, "--icon=<state>/icon.png") {
		t.Fatalf("%q and %q should match", a, b)
	}
	if got := sameIconPath("context create x --docker host=ssh://a/b"); got != "context create x --docker host=ssh://a/b" {
		t.Fatalf("a call without --icon changed: %q", got)
	}
}
