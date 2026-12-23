package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/change"
	"github.com/sangehq/authama/src/internal/services/editor"
	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/mutation"
)

// The Keys page offers a profile's unused key for reserving, takes it as
// profile/key, and then lists it by that name with an Unreserve form.
func TestKeysPageReservesAManagedKey(t *testing.T) {
	s, p, _ := newTestServer(t)
	t.Cleanup(mutation.Release)
	add := change.KeyAdd("work", "spare", "", "")
	plan, err := change.Preview(p, add)
	if err != nil || plan.Err != "" {
		t.Fatalf("%v %s", err, plan.Err)
	}
	if _, _, err := change.Apply(p, add, plan.Hash, 10, history.SourceWeb); err != nil {
		t.Fatal(err)
	}
	c := signIn(t, s)
	if body := c.get("/keys").Body.String(); !strings.Contains(body, `<option value="work/spare">`) {
		t.Fatal("the reserve form does not offer work/spare")
	}
	ch, err := buildChange(url.Values{"action": {"key-reserve"}, "key": {"work/spare"}, "for": {"the CI runner"}}, home{p: p})
	if err != nil || strings.Join(ch.Args, " ") != "work/spare --for=the CI runner --yes" {
		t.Fatalf("%v %q", err, ch.Args)
	}
	for _, bad := range []string{"work/", "/spare", "work/../spare", "work/a/b", "work/a b"} {
		if _, err := buildChange(url.Values{"action": {"key-reserve"}, "key": {bad}}, home{p: p}); err == nil {
			t.Errorf("accepted key %q", bad)
		}
	}
	if err := editor.New(p).ReserveManagedKey(manifest.KeyRef{Profile: "work", KeyName: "spare"}, manifest.KeyReservation{For: "the CI runner"}); err != nil {
		t.Fatal(err)
	}
	body := c.get("/keys").Body.String()
	if strings.Contains(body, `<option value="work/spare">`) || !strings.Contains(body, `name="key" value="work/spare"`) || strings.Contains(body, "~/.ssh/work/spare") {
		t.Error("a reserved managed key should be listed as work/spare, with an unreserve form and no reserve option")
	}
}
