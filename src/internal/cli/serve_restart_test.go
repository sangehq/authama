package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/util/envnames"
	"github.com/sangehq/authama/src/internal/util/testcred"
	"github.com/sangehq/authama/src/internal/web"
)

func healthServer(t *testing.T, body string) (host string, port int) {
	t.Helper()
	// Some sandboxes cannot bind a socket; the probe is then not testable here.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot bind a port here:", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintln(w, body)
	}))
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	h, p, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(p)
	return h, n
}

// Every authama answering is found; anything else on a port is not authama,
// and a closed port is skipped. A pid offered without a proof of a control key
// held here is not taken (audit A-SEC-09): this test used to expect the first
// server's unproven 4242, which an older build gave any local caller and a
// decoy can give too. TestStopAllLearnsThePidOnlyOfAServerItHoldsTheKeyFor
// covers the proven case.
func TestStopAllFindsEveryAuthamaWebUI(t *testing.T) {
	host, current := healthServer(t, `{"app":"authama","instance":"aaaa","pid":4242,"version":"v0.1.0"}`)
	_, older := healthServer(t, `{"app":"authama","instance":"bbbb"}`)
	_, other := healthServer(t, `{"app":"something-else","instance":"cccc"}`)
	ln, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Skip("cannot bind a port here:", err)
	}
	closed := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	found := findServers(host, []int{current, older, other, closed}, "", nil)
	if len(found) != 2 || found[0].PID != 0 || found[0].Version != "" || found[1].PID != 0 {
		t.Fatalf("found = %+v", found)
	}
	// A server that proved no key held here is reported with the commands
	// that stop it, never guessed at.
	err = stopFound(found[1], "")
	if err == nil || !strings.Contains(err.Error(), "lsof -ti tcp:"+strconv.Itoa(older)) {
		t.Errorf("stopping an older build: %v", err)
	}
	if err := stopFound(foundServer{Addr: found[0].Addr, PID: os.Getpid()}, ""); err == nil {
		t.Error("stop-all would stop the process running it")
	}
	var out bytes.Buffer
	if failed := stopAll(&out, host, []int{older}, "", nil); failed != 1 || !strings.Contains(out.String(), "could not stop the web UI at") {
		t.Errorf("stopAll = %d, %q", failed, out.String())
	}
	// The home's record supplies the pid an older build does not say: here
	// this test's own pid, which stopFound refuses, proving the record's pid
	// was the one used.
	out.Reset()
	rec := &serveRecord{PID: os.Getpid(), Instance: "bbbb", Addr: found[1].Addr}
	if failed := stopAll(&out, host, []int{older}, "", rec); failed != 1 || !strings.Contains(out.String(), "it is this process") {
		t.Errorf("with the record: %q", out.String())
	}
}

// The handoff is read once and cleared, so no child of the new server
// inherits the token.
func TestTheHandoffIsReadOnceAndCleared(t *testing.T) {
	printed := testcred.Secret("printed")
	t.Setenv(envnames.ServeHandoff, inlineHandoff(t, serveHandoff{Token: printed, Port: 7822, Record: true, Addr: "127.0.0.1:7822", Instance: "aaaa"}))
	h := takeHandoff()
	if h == nil || h.Token != printed || h.Port != 7822 || !h.Record {
		t.Fatalf("handoff = %+v", h)
	}
	if _, ok := os.LookupEnv(envnames.ServeHandoff); ok {
		t.Error("the handoff was left in the environment")
	}
	t.Setenv(envnames.ServeHandoff, `{"token":"","port":0}`)
	if takeHandoff() != nil {
		t.Error("an empty handoff was taken")
	}
}

func TestStopAllProbesTheDefaultRangeAndTheConfiguredPort(t *testing.T) {
	ports := serverPorts(9000, &serveRecord{Addr: "127.0.0.1:7911"})
	if ports[0] != web.DefaultPort || len(ports) != web.DefaultPortAttempts+2 ||
		!slices.Contains(ports, 9000) || !slices.Contains(ports, 7911) {
		t.Errorf("ports = %v", ports)
	}
	if got := serverPorts(web.DefaultPort, nil); len(got) != web.DefaultPortAttempts {
		t.Errorf("the default port was probed twice: %v", got)
	}
}

// A restarted server never re-arms the sign-in token the old one printed:
// a used link stayed used only until the next rebuild (review R-SEC-05). It
// mints a fresh token, keeps the control key so the record stays valid, and
// hands the old token on only through Links, which hold unused ones.
func TestARestartMintsAFreshSignInToken(t *testing.T) {
	h := &serveHandoff{Token: testcred.Secret("printed"), Control: testcred.Secret("control")}
	token, control := serveTokens(h)
	if token == "" || token == h.Token {
		t.Errorf("restart sign-in token = %q, want a fresh one", token)
	}
	if control != h.Control {
		t.Errorf("control key = %q, want the old one kept", control)
	}
	token, control = serveTokens(nil)
	if token == "" || control == "" || token == control {
		t.Errorf("a first launch: token %q control %q", token, control)
	}
}

// The handoff this build writes, with no token since R-SEC-05, is taken by
// the next server; without this a restart quietly started from scratch.
func TestTheHandoffThisBuildWritesIsTaken(t *testing.T) {
	// This build hands over through a file (handoffEnv); the inline form is
	// an older build's and carries no control key (TestAnInlineHandoffCarriesNoSecrets).
	t.Setenv("TMPDIR", t.TempDir())
	control := testcred.Secret("control")
	entry, err := handoffEnv(serveHandoff{Control: control, Port: 7822, Record: true, Addr: "127.0.0.1:7822", Instance: "aaaa"})
	if err != nil {
		t.Fatal(err)
	}
	_, value, _ := strings.Cut(entry, "=")
	t.Setenv(envnames.ServeHandoff, value)
	h := takeHandoff()
	if h == nil || h.Control != control || h.Port != 7822 {
		t.Fatalf("handoff written without a token was not taken: %+v", h)
	}
}

// A restart runs the binary at this executable's path while it is there,
// else the authama PATH resolves, else it says why (found 2026-11-13: a
// server started from a checkout that then moved execed a missing file).
func TestARestartRunsTheBinaryOnPATHWhenItsOwnIsGone(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "authama")
	onPath := filepath.Join(dir, "elsewhere", "authama")
	for _, f := range []string{own, onPath} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("bin"), 0o755); err != nil { //nolint:gosec // a test executable
			t.Fatal(err)
		}
	}
	look := func(string) (string, error) { return onPath, nil }
	if got, err := restartExecutable(own, look); err != nil || got != own {
		t.Errorf("own binary present: %q, %v", got, err)
	}
	gone := filepath.Join(dir, "moved-away", "authama")
	want, _ := filepath.EvalSymlinks(onPath)
	if got, err := restartExecutable(gone, look); err != nil || got != want {
		t.Errorf("own binary gone: %q, %v; want the one on PATH", got, err)
	}
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	if _, err := restartExecutable(gone, none); err == nil || !strings.Contains(err.Error(), gone) || !strings.Contains(err.Error(), "PATH") {
		t.Errorf("nothing to run: %v; want the reason naming the old path and PATH", err)
	}
}

// The handoff's secrets (control key, sessions, form tokens) no longer ride
// in the environment, where /proc/<pid>/environ keeps them for the life of
// the process (R-SEC-21): the variable names an owner-only file, which the
// new server reads once and removes.
func TestTheHandoffTravelsInAnOwnerOnlyFile(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	control := testcred.Secret("control")
	entry, err := handoffEnv(serveHandoff{Control: control, Port: 7822, Addr: "127.0.0.1:7822", Instance: "aaaa"})
	if err != nil {
		t.Fatal(err)
	}
	name, value, _ := strings.Cut(entry, "=")
	if name != envnames.ServeHandoff {
		t.Fatalf("entry %q sets the wrong variable", name)
	}
	if strings.Contains(value, control) {
		t.Fatal("the control key is in the environment")
	}
	path, ok := strings.CutPrefix(value, handoffFilePrefix)
	if !ok {
		t.Fatalf("value %q names no file", value)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("handoff file mode = %v, want 0600", info.Mode().Perm())
	}
	t.Setenv(envnames.ServeHandoff, value)
	h := takeHandoff()
	if h == nil || h.Control != control || h.Port != 7822 {
		t.Fatalf("handoff from the file = %+v", h)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the handoff file was left behind")
	}
}

// The handoff file holds the control key and every session's form token. A
// restart whose new process never starts removed nothing, so the file stayed
// in the temporary directory; and the variable naming it was trusted to
// name any file, which the new server read and deleted (audit A-SEC-04,
// 2026-11-16).
func TestAFailedRelaunchLeavesNoHandoffBehind(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	notRunnable := filepath.Join(t.TempDir(), "authama")
	if err := os.WriteFile(notRunnable, []byte("not a program"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := restartFrom
	restartFrom = func() (string, error) { return notRunnable, nil }
	t.Cleanup(func() { restartFrom = old })
	stopped := false
	err := relaunch(serveHandoff{Control: "c", Port: 7822}, nil, func() { stopped = true })()
	if err == nil {
		t.Fatal("a binary that cannot run was relaunched")
	}
	if stopped {
		t.Error("the old server stopped although the new one never started")
	}
	left, _ := filepath.Glob(filepath.Join(tmp, "authama-handoff-*"))
	if len(left) != 0 {
		t.Errorf("the handoff was left behind: %v", left)
	}
}

func TestTheHandoffNamesOnlyItsOwnFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	elsewhere := filepath.Join(t.TempDir(), "notes.json")
	if err := os.WriteFile(elsewhere, []byte(`{"control":"c","port":7822}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{elsewhere, filepath.Join(tmp, "notes.json")} {
		if err := os.WriteFile(name, []byte(`{"control":"c","port":7822}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(envnames.ServeHandoff, handoffFilePrefix+name)
		if h := takeHandoff(); h != nil {
			t.Errorf("a handoff was taken from %s", name)
		}
		if _, err := os.Stat(name); err != nil {
			t.Errorf("%s, which is not a handoff, was removed: %v", name, err)
		}
	}
	entry, err := handoffEnv(serveHandoff{Control: "c", Port: 7822})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(envnames.ServeHandoff, strings.TrimPrefix(entry, envnames.ServeHandoff+"="))
	if h := takeHandoff(); h == nil || h.Control != "c" {
		t.Errorf("the handoff this build writes was not taken: %+v", h)
	}
}

// The inline form, written by builds before the file handoff, skips the file
// check, so it must not carry secrets into the new server (review F8): its
// sessions, links and control key are dropped, and what it says about where
// the old server listened is kept.
func TestAnInlineHandoffCarriesNoSecrets(t *testing.T) {
	t.Setenv(envnames.ServeHandoff, inlineHandoff(t, serveHandoff{
		Token: testcred.Secret("printed"), Control: testcred.Secret("control"),
		Port: 7822, Addr: "127.0.0.1:7822", Instance: "aaaa",
		Sessions: []web.SessionState{{}}, Links: []web.LinkState{{}},
	}))
	h := takeHandoff()
	if h == nil || h.Port != 7822 || h.Addr != "127.0.0.1:7822" {
		t.Fatalf("handoff = %+v", h)
	}
	if h.Control != "" || len(h.Sessions) != 0 || len(h.Links) != 0 {
		t.Errorf("an inline handoff kept its secrets: control %q, %d sessions, %d links", h.Control, len(h.Sessions), len(h.Links))
	}
}

// inlineHandoff is h as the JSON itself, the form older builds put in the
// variable.
func inlineHandoff(t *testing.T, h serveHandoff) string {
	t.Helper()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
