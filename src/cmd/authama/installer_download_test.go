package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// lyingCurl is Apple's curl 8.14.1 as measured on macOS 27.3 on 2026-12-23:
// given --retry, it exits 0 when a request fails with an answer it does not
// retry (a 404, a refused connection, a transfer cut short). Standing it in
// front of the real curl checks the installer against it on every system.
const lyingCurl = `#!/bin/sh
for a in "$@"; do
  if [ "$a" = --retry ]; then %[1]q "$@"; exit 0; fi
done
exec %[1]q "$@"
`

// The installer must know when a download failed: a missing checksums.txt has
// its own message and its own explicit way past it, and a binary cut short is
// never installed, checksum or no checksum.
func TestTheInstallerKnowsWhenADownloadFailed(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("install.sh runs on Unix, and refuses root")
	}
	goos := map[string]string{"darwin": "macos", "linux": "linux"}[runtime.GOOS]
	// The machine's own architecture, as the installer reads it: an amd64 test
	// binary can run emulated on an arm64 machine.
	machine, err := exec.Command("uname", "-m").Output()
	if err != nil {
		t.Fatal(err)
	}
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[strings.TrimSpace(string(machine))]
	if goos == "" || arch == "" {
		t.Skipf("no asset name for %s on %s", runtime.GOOS, machine)
	}
	asset := "authama_" + goos + "_" + arch
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("no curl")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "curl"), fmt.Appendf(nil, lyingCurl, curl), 0o755); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}

	const binary = "#!/bin/sh\necho stand-in\n"
	sums := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(binary)), asset)
	serve := func(w http.ResponseWriter, body string) { _, _ = w.Write([]byte(body)) }
	cut := func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", fmt.Sprint(len(binary)))
		serve(w, binary[:len(binary)/2])
	}
	for name, tc := range map[string]struct {
		sums, asset func(w http.ResponseWriter, n int32) // n counts that file's requests from 1
		noVerify    bool
		says        string
		installed   bool
	}{
		"both arrive": {installed: true, says: "Installed authama"},
		"no checksums": {
			sums: func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusNotFound) },
			says: "checksums.txt not found",
		},
		"no checksums, allowed": {
			sums:     func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusNotFound) },
			noVerify: true, installed: true, says: "installing WITHOUT verification",
		},
		"no binary": {
			asset: func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusNotFound) },
			says:  "has no " + asset,
		},
		"binary cut short, unverified": {
			sums:     func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusNotFound) },
			asset:    func(w http.ResponseWriter, _ int32) { cut(w) },
			noVerify: true, says: "has no " + asset,
		},
		"a passing 503": {
			asset: func(w http.ResponseWriter, n int32) {
				if n == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				serve(w, binary)
			},
			installed: true, says: "Installed authama",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var sumsN, assetN atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/checksums.txt" && tc.sums != nil:
					tc.sums(w, sumsN.Add(1))
				case r.URL.Path == "/checksums.txt":
					serve(w, sums)
				case r.URL.Path == "/"+asset && tc.asset != nil:
					tc.asset(w, assetN.Add(1))
				case r.URL.Path == "/"+asset:
					serve(w, binary)
				default:
					t.Errorf("unexpected request for %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			dir := t.TempDir()
			cmd := exec.Command("bash", filepath.Join(repoRoot(t), "scripts", "install.sh"), "v0.1.0") //nolint:gosec // the repository's own installer
			// A short PATH: with brew on it the installer writes shell completions.
			cmd.Env = []string{
				"PATH=" + bin + ":/usr/bin:/bin", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1",
				"HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(),
				"AUTHAMA_RELEASE_BASE=" + srv.URL, "AUTHAMA_INSTALL_DIR=" + dir,
			}
			if tc.noVerify {
				cmd.Env = append(cmd.Env, "AUTHAMA_INSTALL_NO_VERIFY=1")
			}
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.installed || !strings.Contains(string(out), tc.says) {
				t.Errorf("exit %v, want installed=%v and %q in:\n%s", err, tc.installed, tc.says, out)
			}
			if _, err := os.Stat(filepath.Join(dir, "authama")); (err == nil) != tc.installed {
				t.Errorf("installed: %v, want %v", err == nil, tc.installed)
			}
		})
	}
}
