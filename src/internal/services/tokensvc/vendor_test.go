package tokensvc

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/util/testcred"
)

// vendorPaste is the shape a vendor's install page gives: a repositories
// entry, then an auth.json block cut off after "password": because the page
// shows the license key elsewhere.
func vendorPaste(user, password string) string {
	pw := ""
	if password != "" {
		pw = ` "` + password + `"`
	}
	return "Add the private repository to composer.json\n\n" +
		"\"repositories\": [\n    {\n        \"type\": \"composer\",\n        \"url\": \"https://satis.dedoc.co\"\n    }\n],\n\n" +
		"```json\n{\n    \"http-basic\": {\n        \"satis.dedoc.co\": {\n            \"username\": \"" + user + "\",\n            \"password\":" + pw + "\n"
}

func TestParsePasteReadsACutOffVendorBlock(t *testing.T) {
	p, err := ParsePaste(vendorPaste("dev@example.com", ""))
	if err != nil {
		t.Fatal(err)
	}
	if p.Host != "satis.dedoc.co" || p.Username != "dev@example.com" || p.Password != "" || p.Repository != "https://satis.dedoc.co" {
		t.Errorf("parsed %+v", p)
	}
	if p.Vendor == nil || p.Vendor.Key != "scramble-pro" {
		t.Errorf("vendor = %+v, want scramble-pro", p.Vendor)
	}
}

func TestParsePasteTakesAPasswordThePasteCarries(t *testing.T) {
	key := testcred.Secret("license")
	p, err := ParsePaste(vendorPaste("dev@example.com", key) + "        }\n    }\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Password != key {
		t.Errorf("password not taken from the paste: %+v", p)
	}
}

func TestParsePasteFallsBackToTheRepositoryHost(t *testing.T) {
	p, err := ParsePaste(`{"type": "composer", "url": "https://repo.example.org/composer/"}`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Host != "repo.example.org" || p.Vendor != nil || p.Repository != "https://repo.example.org/composer/" {
		t.Errorf("parsed %+v", p)
	}
	if _, err := ParsePaste("nothing to see here"); err == nil {
		t.Error("a paste naming no host was accepted")
	}
}

func TestHasComposerRepository(t *testing.T) {
	for name, tc := range map[string]struct {
		json string
		want bool
	}{
		"none":          {`{"name":"a/b"}`, false},
		"list":          {`{"repositories":[{"type":"composer","url":"https://satis.dedoc.co"}]}`, true},
		"list, slash":   {`{"repositories":[{"type":"composer","url":"https://satis.dedoc.co/"}]}`, true},
		"object":        {`{"repositories":{"scramble":{"type":"composer","url":"https://satis.dedoc.co"}}}`, true},
		"another url":   {`{"repositories":[{"type":"vcs","url":"https://github.com/a/b"}]}`, false},
		"packagist off": {`{"repositories":[{"packagist.org":false}]}`, false},
	} {
		got, err := HasComposerRepository([]byte(tc.json), "https://satis.dedoc.co")
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v", name, got, err, tc.want)
		}
	}
	if _, err := HasComposerRepository([]byte(`{"repositories": 3}`), "https://x"); err == nil {
		t.Error("a repositories value that is neither a list nor an object was accepted")
	}
}

func TestAddComposerRepositoryRunsComposerConfigOnlyWhenMissing(t *testing.T) {
	dir := t.TempDir()
	var calls [][]string
	prev := ComposerConfigRunner
	t.Cleanup(func() { ComposerConfigRunner = prev })
	ComposerConfigRunner = func(d string, args ...string) error {
		calls = append(calls, append([]string{d}, args...))
		return nil
	}
	if _, err := AddComposerRepository(dir, "scramble-pro", "https://satis.dedoc.co"); err == nil {
		t.Error("a directory with no composer.json was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{"require":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	added, err := AddComposerRepository(dir, "scramble-pro", "https://satis.dedoc.co")
	if err != nil || !added {
		t.Fatalf("added %v, %v", added, err)
	}
	want := [][]string{{dir, "repositories.scramble-pro", "composer", "https://satis.dedoc.co"}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("composer config calls = %v, want %v", calls, want)
	}
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{"repositories":[{"type":"composer","url":"https://satis.dedoc.co"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if added, err := AddComposerRepository(dir, "scramble-pro", "https://satis.dedoc.co"); err != nil || added || len(calls) != 1 {
		t.Errorf("a listed repository ran composer again: added %v, %v, %d calls", added, err, len(calls))
	}
}

func TestVendorPresetsFillTheHostAndNameTheValues(t *testing.T) {
	pl, err := SetSpec{Service: "scramble-pro", Username: "dev@example.com", Presets: true}.Check()
	if err != nil {
		t.Fatal(err)
	}
	if pl.Spec.Server != "satis.dedoc.co" || pl.SecretLabel() != "License key" || pl.UsernameLabel() != "Account email" {
		t.Errorf("plan %+v, labels %q %q", pl.Spec, pl.SecretLabel(), pl.UsernameLabel())
	}
	if _, err := (SetSpec{Service: "scramble-pro", Username: "dev@example.com"}).Check(); err == nil || !strings.Contains(err.Error(), "--server") {
		t.Errorf("presets off still filled the server: %v", err)
	}
	_, err = SetSpec{Service: "laravel-nova", Presets: true}.Check()
	if err == nil || !strings.Contains(err.Error(), "account email") {
		t.Errorf("a missing user name did not say what the vendor calls it: %v", err)
	}
	// An explicit --server wins over the preset.
	pl, err = SetSpec{Service: "scramble-pro", Server: "mirror.example.org", Username: "u", Presets: true}.Check()
	if err != nil || pl.Spec.Server != "mirror.example.org" {
		t.Errorf("explicit server replaced: %+v %v", pl.Spec, err)
	}
}

func TestTheVendorSettingsDefaultOn(t *testing.T) {
	none := func(string) string { return "" }
	if !PresetsOn(none) || !PasteOn(none) || !ComposerRepositoryHintOn(none) {
		t.Error("a vendor setting defaults off")
	}
	off := func(k string) string {
		return map[string]string{"AUTHAMA_TOKENS_VENDOR_PRESETS": "false", "AUTHAMA_TOKENS_PASTE": "0", "AUTHAMA_TOKENS_COMPOSER_REPOSITORY": "off"}[k]
	}
	if PresetsOn(off) || PasteOn(off) || ComposerRepositoryHintOn(off) {
		t.Error("a vendor setting ignores off")
	}
}
