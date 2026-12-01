package desktop

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// L2/L3's notification path. Notify picks its backend with exec.LookPath, so a
// stub first on PATH makes both outcomes decidable without a desktop session -
// which is the reason this package had no test file at all until now.

func stubBackend(t *testing.T, name string) string {
	t.Helper()
	forceBackend(t, name)
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.txt")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]\\n' \"$a\" >> " + log + "; done\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return log
}

// The contract every caller relies on: false means nothing was delivered, so
// the notifier can decline to spend its cadence on a message nobody saw.
// forceBackend turns delivery on under go test (notifykit keeps it off by
// default) and names the backend, so the macOS helper app is never assembled
// in a test, and keeps notifykit's state in the test's own directory.
func forceBackend(t *testing.T, name string) {
	t.Helper()
	t.Setenv("NOTIFYKIT_DESKTOP", "1")
	t.Setenv("NOTIFYKIT_BACKEND", name)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

func platformBackend(t *testing.T) string {
	t.Helper()
	switch runtime.GOOS {
	case "darwin":
		// go-notifykit dropped terminal-notifier (2026-11-08), and runs its
		// macOS fallback as /usr/bin/osascript by absolute path, so no stub on
		// PATH can stand in for it: forcing it here would post real banners.
		t.Skip("no stubbable backend on macOS: go-notifykit runs /usr/bin/osascript by absolute path")
	case "linux":
		return "notify-send"
	}
	t.Skip("no scriptable backend on " + runtime.GOOS)
	return ""
}

// Under go test, with nothing set, notifykit delivers nothing: no test can put
// a banner on a developer's screen.
func TestNotifyIsSilentUnderGoTest(t *testing.T) {
	log := stubBackend(t, platformBackend(t))
	t.Setenv("NOTIFYKIT_DESKTOP", "")
	if Notify("title", "message") {
		t.Error("Notify delivered under go test")
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("the backend ran under go test")
	}
}

// AUTHAMA_NOTIFICATIONS=off still turns notifications off.
func TestNotificationsOffIsHonoured(t *testing.T) {
	log := stubBackend(t, platformBackend(t))
	t.Setenv("AUTHAMA_NOTIFICATIONS", "off")
	if Notify("title", "message") {
		t.Error("Notify delivered with AUTHAMA_NOTIFICATIONS=off")
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("the backend ran with AUTHAMA_NOTIFICATIONS=off")
	}
}

func TestNotifyReportsFalseWhenNoBackendExists(t *testing.T) {
	forceBackend(t, platformBackend(t))
	t.Setenv("PATH", t.TempDir())
	if Notify("title", "message") {
		t.Error("with nothing on PATH, Notify must report that it delivered nothing")
	}
}

func TestNotifyUsesThePlatformsBackend(t *testing.T) {
	log := stubBackend(t, platformBackend(t))

	if !Notify("authama", "a key is due") {
		t.Fatal("Notify should report success when a backend handled it")
	}
	argv, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the backend was not invoked: %v", err)
	}
	for _, want := range []string{"authama", "a key is due"} {
		if !strings.Contains(string(argv), want) {
			t.Errorf("argv = %q, want it to carry %q", argv, want)
		}
	}
}

// Quoting is the part that can go wrong silently. The title and body are the
// tool's own text plus a key name, and a key name can contain a quote or an
// apostrophe; on macOS both are interpolated into an AppleScript literal and on
// Windows into a PowerShell one. A broken escape either drops the notification
// or runs whatever follows.
func TestQuotingSurvivesCharactersThatWouldCloseTheLiteral(t *testing.T) {
	for _, in := range []string{`plain`, `it's`, `say "hi"`, `back\slash`, `mixed "and" it's`} {
		apple := appleQuote(in)
		if !strings.HasPrefix(apple, `"`) || !strings.HasSuffix(apple, `"`) {
			t.Errorf("appleQuote(%q) = %s, want a double-quoted literal", in, apple)
		}
		// Every inner quote and backslash escaped, so the literal cannot end early.
		inner := apple[1 : len(apple)-1]
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' {
				i++ // skip what it escapes
				continue
			}
			if inner[i] == '"' {
				t.Errorf("appleQuote(%q) = %s: an unescaped quote closes the literal", in, apple)
				break
			}
		}

		ps := psQuote(in)
		if !strings.HasPrefix(ps, "'") || !strings.HasSuffix(ps, "'") {
			t.Errorf("psQuote(%q) = %s, want a single-quoted literal", in, ps)
		}
		// PowerShell escapes a quote by doubling it, so every one inside must be
		// part of a pair.
		body := ps[1 : len(ps)-1]
		for i := 0; i < len(body); i++ {
			if body[i] != '\'' {
				continue
			}
			if i+1 >= len(body) || body[i+1] != '\'' {
				t.Errorf("psQuote(%q) = %s: a lone quote closes the literal", in, ps)
				break
			}
			i++
		}
	}
}

// A notification carries a Group, so the same event posted again replaces its
// banner rather than stacking another (the go-notifykit rule, one banner per
// event; review R-INC-10). Different events keep their own banners.
func TestANotificationIsGroupedByItsTitle(t *testing.T) {
	a, b := notification("key due soon", "work_gh"), notification("rotation failed", "work_gh")
	if a.Group == "" || a.Group != notification("key due soon", "another body").Group {
		t.Errorf("one event's banners are not grouped: %q", a.Group)
	}
	if a.Group == b.Group {
		t.Errorf("two different events share a group: %q", a.Group)
	}
	if a.Title != "key due soon" || a.Body != "work_gh" {
		t.Errorf("notification = %+v", a)
	}
}

// The notifier's app id is reverse-DNS under com.simtabi, since Simtabi LLC
// owns sange (owner, 2026-11-17). macOS remembers the notification permission
// by AppID+".notifier", so this changes only with a release note.
func TestTheAppIDIsUnderComSimtabi(t *testing.T) {
	if AppID != "com.simtabi.sange.authama" {
		t.Errorf("AppID is %q", AppID)
	}
}

// Authama.app's bundle id (src/scripts/macos-app.sh) is the notifier's app id,
// so the two cannot drift apart when the identity moves.
func TestTheMacAppBundleIDIsTheAppID(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "scripts", "macos-app.sh"))
	if err != nil {
		t.Fatal(err)
	}
	ids := regexp.MustCompile(`<key>CFBundleIdentifier</key><string>([^<]+)</string>`).FindAllStringSubmatch(string(b), -1)
	if len(ids) != 1 || ids[0][1] != AppID {
		t.Fatalf("macos-app.sh bundle ids %v, want exactly one, %q", ids, AppID)
	}
}

// PowerShell ends a single-quoted literal at any of its single quotes,
// typographic ones (U+2018-U+201B) included, so each must be doubled like an
// ASCII quote, or a title containing one runs the rest as code (audit F-14,
// 2026-11-25).
func TestPSQuoteDoublesTypographicQuotes(t *testing.T) {
	for _, q := range []rune{'‘', '’', '‚', '‛'} {
		in := "it" + string(q) + "; Remove-Item x; " + string(q)
		got := []rune(psQuote(in))
		body := got[1 : len(got)-1]
		for i := 0; i < len(body); i++ {
			if body[i] != q {
				continue
			}
			if i+1 >= len(body) || body[i+1] != q {
				t.Errorf("psQuote(%q) = %s: a lone %U closes the literal", in, string(got), q)
				break
			}
			i++
		}
	}
}

// stubOnPath puts a logging stub for each name on a fresh PATH and returns
// each stub's argv log, without forcing notifykit's backend.
func stubOnPath(t *testing.T, names ...string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	logs := map[string]string{}
	for _, name := range names {
		log := filepath.Join(dir, name+".argv")
		script := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]\\n' \"$a\" >> " + log + "; done\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		logs[name] = log
	}
	t.Setenv("PATH", dir)
	return logs
}

func ran(log string) bool { _, err := os.Stat(log); return err == nil }

// The fallback runs only when notifykit cannot be configured, and it used to
// skip every switch notifykit honours: under go test it put real banners on
// the screen. It now stays silent there, as Notify does.
func TestTheFallbackIsSilentUnderGoTest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stubs are shell scripts")
	}
	logs := stubOnPath(t, "terminal-notifier", "osascript", "notify-send")
	t.Setenv("NOTIFYKIT_DESKTOP", "")
	t.Setenv("AUTHAMA_NOTIFY_DESKTOP", "")
	t.Setenv("CI", "")
	if legacyNotify("title", "message") {
		t.Error("the fallback delivered under go test")
	}
	for name, log := range logs {
		if ran(log) {
			t.Errorf("the fallback ran %s under go test", name)
		}
	}
}

// The owner ruled out third-party notifiers (2026-11-08): on macOS the
// fallback goes to osascript even when terminal-notifier is installed.
func TestTheFallbackNeverCallsTerminalNotifier(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("terminal-notifier was a macOS branch")
	}
	logs := stubOnPath(t, "terminal-notifier", "osascript")
	t.Setenv("NOTIFYKIT_DESKTOP", "1")
	if !legacyNotify("authama", "a key is due") {
		t.Fatal("with delivery forced, the fallback should report it delivered")
	}
	if ran(logs["terminal-notifier"]) {
		t.Error("the fallback called terminal-notifier")
	}
	if !ran(logs["osascript"]) {
		t.Error("the fallback did not use osascript")
	}
}

func TestTheFallbackFollowsNotifykitsSwitches(t *testing.T) {
	cases := []struct {
		name      string
		env       map[string]string
		underTest bool
		want      bool
	}{
		{"a plain run", nil, false, true},
		{"under go test", nil, true, false},
		{"in CI", map[string]string{"CI": "true"}, false, false},
		{"CI=false", map[string]string{"CI": "false"}, false, true},
		{"notifications off", map[string]string{"AUTHAMA_NOTIFICATIONS": "off"}, false, false},
		{"authama's switch off", map[string]string{"AUTHAMA_NOTIFY_DESKTOP": "0"}, false, false},
		{"notifykit's switch off", map[string]string{"NOTIFYKIT_DESKTOP": "off"}, false, false},
		{"forced under go test", map[string]string{"NOTIFYKIT_DESKTOP": "1"}, true, true},
		{"forced in CI", map[string]string{"AUTHAMA_NOTIFY_DESKTOP": "yes", "CI": "1"}, false, true},
		{"off beats forced", map[string]string{"AUTHAMA_NOTIFICATIONS": "no", "NOTIFYKIT_DESKTOP": "1"}, true, false},
	}
	for _, c := range cases {
		get := func(k string) string { return c.env[k] }
		if got := legacyAllowed(get, c.underTest); got != c.want {
			t.Errorf("%s: legacyAllowed = %v, want %v", c.name, got, c.want)
		}
	}
}
