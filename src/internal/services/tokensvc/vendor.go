package tokensvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sangehq/authama/src/internal/core/tokens"
	"github.com/sangehq/authama/src/internal/util/timedcmd"
)

// RepositorySnippet is the composer.json repositories entry a vendor
// documents, to print beside a saved credential.
func RepositorySnippet(url string) string {
	return "\"repositories\": [\n    {\n        \"type\": \"composer\",\n        \"url\": " + strconvQuote(url) + "\n    }\n]"
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// HasComposerRepository reports whether composer.json text already lists a
// repository with url, in either of the forms Composer accepts (a list, or an
// object keyed by name). A trailing slash does not make two urls differ.
func HasComposerRepository(text []byte, url string) (bool, error) {
	var doc struct {
		Repositories json.RawMessage `json:"repositories"`
	}
	if err := json.Unmarshal(text, &doc); err != nil {
		return false, fmt.Errorf("composer.json: %w", err)
	}
	if len(doc.Repositories) == 0 {
		return false, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(doc.Repositories, &entries); err != nil {
		var named map[string]json.RawMessage
		if err := json.Unmarshal(doc.Repositories, &named); err != nil {
			return false, fmt.Errorf("composer.json: repositories is neither a list nor an object")
		}
		for _, e := range named {
			entries = append(entries, e)
		}
	}
	want := strings.TrimRight(url, "/")
	for _, e := range entries {
		var r struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(e, &r) == nil && strings.EqualFold(strings.TrimRight(r.URL, "/"), want) {
			return true, nil
		}
	}
	return false, nil
}

// ComposerConfigRunner runs `composer config` in dir; tests replace it.
// Composer edits its own file, so the project's layout, order and escaping
// are kept.
var ComposerConfigRunner = func(dir string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := timedcmd.Command(ctx, "composer", append([]string{"config", "--working-dir", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("composer config: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// AddComposerRepository adds a composer repository named name at url to the
// project in dir, through `composer config repositories.<name> composer <url>`.
// It reports false, and runs nothing, when composer.json already lists url.
// It never writes a credential.
func AddComposerRepository(dir, name, url string) (bool, error) {
	text, err := os.ReadFile(filepath.Join(dir, "composer.json"))
	if err != nil {
		return false, fmt.Errorf("no composer.json in %s: %w", dir, err)
	}
	has, err := HasComposerRepository(text, url)
	if err != nil || has {
		return false, err
	}
	if err := ComposerConfigRunner(dir, "repositories."+name, "composer", url); err != nil {
		return false, err
	}
	return true, nil
}

// Pasted is what a vendor's pasted auth.json or install instructions name:
// the http-basic host, the user name, the password when the paste carries
// one, and the composer repository url when it gives one.
type Pasted struct {
	Host, Username, Password, Repository string
	// Vendor is the catalog vendor the host belongs to, if any.
	Vendor *tokens.Vendor
}

var (
	pasteHTTPBasic = regexp.MustCompile(`"http-basic"\s*:\s*\{\s*"([^"]+)"\s*:\s*\{([^}]*)`)
	pasteUsername  = regexp.MustCompile(`"username"\s*:\s*"([^"]*)"`)
	pastePassword  = regexp.MustCompile(`"password"\s*:\s*"([^"]*)"`)
	pasteRepoURL   = regexp.MustCompile(`"type"\s*:\s*"composer"\s*,\s*"url"\s*:\s*"(https?://[^"]+)"|"url"\s*:\s*"(https?://[^"]+)"\s*,\s*"type"\s*:\s*"composer"`)
)

// ParsePaste reads a vendor's auth.json http-basic block, or install
// instructions that hold one, and returns what it names. A block cut off
// after "password": (a vendor page that shows the token elsewhere) still
// gives the host and user name. Text with no http-basic block, but with a
// composer repository url, gives that url's host.
func ParsePaste(text string) (Pasted, error) {
	var p Pasted
	if m := pasteRepoURL.FindStringSubmatch(text); m != nil {
		p.Repository = m[1] + m[2]
	}
	if m := pasteHTTPBasic.FindStringSubmatch(text); m != nil {
		p.Host = strings.TrimSpace(m[1])
		if u := pasteUsername.FindStringSubmatch(m[2]); u != nil {
			p.Username = u[1]
		}
		if pw := pastePassword.FindStringSubmatch(m[2]); pw != nil {
			p.Password = pw[1]
		}
	} else if p.Repository != "" {
		p.Host = hostOf(p.Repository)
	}
	if p.Host == "" {
		return p, errors.New("the paste names no http-basic host and no composer repository url")
	}
	if v, ok := tokens.VendorForHost(p.Host); ok {
		p.Vendor = &v
		if p.Repository == "" {
			p.Repository = v.Repository
		}
	}
	if p.Repository == "" {
		p.Repository = "https://" + p.Host
	}
	return p, nil
}

func hostOf(url string) string {
	s := url
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return s
}
