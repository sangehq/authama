package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/tokens"
	"github.com/sangehq/authama/src/internal/util/envnames"
	"github.com/sangehq/authama/src/internal/util/testcred"
)

// authJSON is an auth.json http-basic block for host, built from values
// generated per run.
func authJSON(host, user, pass string) string {
	b, _ := json.Marshal(map[string]any{"http-basic": map[string]any{host: map[string]string{"username": user, "password": pass}}})
	return string(b)
}

func (b *tokenBox) httpBasic(t *testing.T, host string) (user, pass string) {
	t.Helper()
	data, err := os.ReadFile(b.file(t, tokens.Composer))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		HTTPBasic map[string]struct{ Username, Password string } `json:"http-basic"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	e := doc.HTTPBasic[host]
	return e.Username, e.Password
}

// TestTokenSetVendorNeedsNoServer: a vendor service supplies its host, and
// the composer.json repositories entry is printed after the save. Proven red
// by dropping the preset from SetSpec.Check (--server is required).
func TestTokenSetVendorNeedsNoServer(t *testing.T) {
	b := tokenSandbox(t)
	key := testcred.Secret("scramble")
	out := b.ok(t, key+"\n", "set", "--service", "scramble-pro", "--username", "dev@example.com")
	if u, p := b.httpBasic(t, "satis.dedoc.co"); u != "dev@example.com" || p != key {
		t.Errorf("http-basic satis.dedoc.co = %q (password matches: %v)", u, p == key)
	}
	if !strings.Contains(out, `"url": "https://satis.dedoc.co"`) || !strings.Contains(out, "token composer-repo --service scramble-pro") {
		t.Errorf("no repositories hint:\n%s", out)
	}
	if strings.Contains(out, key) {
		t.Error("the license key was printed")
	}
}

func TestTheVendorSettingsTurnEachPartOff(t *testing.T) {
	b := tokenSandbox(t)
	b.env[envnames.TokensComposerRepository] = "off"
	out := b.ok(t, testcred.Secret("nova")+"\n", "set", "--service", "laravel-nova", "--username", "dev@example.com")
	if strings.Contains(out, "repositories") {
		t.Errorf("tokens.composer_repository off still printed the hint:\n%s", out)
	}
	b.env[envnames.TokensVendorPresets] = "false"
	if out, err := b.run(t, testcred.Secret("nova")+"\n", "set", "--service", "laravel-nova", "--username", "dev@example.com"); err == nil {
		t.Errorf("tokens.vendor_presets off still filled the server:\n%s", out)
	}
	b.env[envnames.TokensPaste] = "off"
	if out, err := b.run(t, authJSON("satis.dedoc.co", "u", testcred.Secret("off")), "paste"); err == nil || !strings.Contains(err.Error(), "tokens.paste") {
		t.Errorf("tokens.paste off did not refuse: %v\n%s", err, out)
	}
}

// TestTokenPasteSavesWhatThePasteNames: a pasted auth.json block that carries
// the password is saved under the vendor's host without asking anything.
func TestTokenPasteSavesWhatThePasteNames(t *testing.T) {
	b := tokenSandbox(t)
	key := testcred.Secret("pasted")
	paste := authJSON("satis.dedoc.co", "dev@example.com", key)
	out := b.ok(t, paste, "paste")
	if u, p := b.httpBasic(t, "satis.dedoc.co"); u != "dev@example.com" || p != key {
		t.Errorf("http-basic satis.dedoc.co = %q (password matches: %v)", u, p == key)
	}
	if strings.Contains(out, key) {
		t.Error("the pasted password was printed")
	}
	if !strings.Contains(out, "Scramble PRO also needs its repository") {
		t.Errorf("no repositories hint:\n%s", out)
	}
}

// TestTokenPasteWithoutAPasswordNamesTheCommand: a paste cut off before the
// password, piped (so nobody can be asked), saves nothing and names the
// token set command that asks for it.
func TestTokenPasteWithoutAPasswordNamesTheCommand(t *testing.T) {
	b := tokenSandbox(t)
	paste := "{\n  \"http-basic\": {\n    \"satis.dedoc.co\": {\n      \"username\": \"dev@example.com\",\n      \"password\":"
	_, err := b.run(t, paste, "paste")
	if err == nil || !strings.Contains(err.Error(), "token set --service scramble-pro --server satis.dedoc.co --username dev@example.com") {
		t.Fatalf("err = %v", err)
	}
	if got := b.inventory(t); len(got) != 0 {
		t.Errorf("saved without a password: %+v", got)
	}
}

func TestTokenComposerRepoDryRunNamesTheCommand(t *testing.T) {
	b := tokenSandbox(t)
	out := b.ok(t, "", "composer-repo", "--service", "scramble-pro", "--project", "app", "--dry-run")
	if !strings.Contains(out, "composer config --working-dir app repositories.scramble-pro composer https://satis.dedoc.co") {
		t.Errorf("dry run = %s", out)
	}
	if _, err := b.run(t, "", "composer-repo", "--service", "github"); err == nil {
		t.Error("a service that is not a vendor was accepted")
	}
}
