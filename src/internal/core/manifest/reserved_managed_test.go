package manifest

import (
	"encoding/json"
	"strings"
	"testing"
)

const managedReserveJSON = `{"version":1,"profiles":{"work":{"key_scope":"per_service",
  "keys":[{"name":"ci","reserved":{"for":"the CI runner","since":"2026-12-23"}},{"name":"plain"}],
  "hosts":[{"alias":"web","hostname":"web.example","user":"me","key_name":"web"}]}}}`

func loadManaged(t *testing.T, body string) (*Manifest, error) {
	t.Helper()
	var m Manifest
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		return nil, err
	}
	return &m, m.Validate()
}

func TestManagedReservationRoundTrips(t *testing.T) {
	m, err := loadManaged(t, managedReserveJSON)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil || !strings.Contains(string(b), `"reserved":{"for":"the CI runner","since":"2026-12-23"}`) {
		t.Fatalf("%v\n%s", err, b)
	}
	if strings.Count(string(b), `"reserved"`) != 1 {
		t.Errorf("a key without a reservation should not mention one:\n%s", b)
	}
	if !IsReserved(m, "work/ci") || IsReserved(m, "ci") || IsReserved(m, "work/plain") || IsReserved(m, "work/absent") {
		t.Error("only work/ci is reserved, and only by that name")
	}
	if Unreserve(m, "work/plain") || !Unreserve(m, "work/ci") || IsReserved(m, "work/ci") {
		t.Error("unreserve should drop work/ci's reservation and nothing else")
	}
}

func TestReleaseUsedKeepsOnlyKeysWithoutAHost(t *testing.T) {
	m, err := loadManaged(t, managedReserveJSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := ReleaseUsed(m); err != nil || !IsReserved(m, "work/ci") {
		t.Fatalf("no host uses work/ci, so it stays reserved (%v)", err)
	}
	ci := "ci"
	p := m.Profiles["work"]
	p.Hosts[0].KeyName = &ci
	m.SetProfile("work", p)
	if err := ReleaseUsed(m); err != nil || IsReserved(m, "work/ci") {
		t.Fatalf("a host uses work/ci, so its reservation goes (%v)", err)
	}
}

func TestManagedReservationIsChecked(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, want string }{
		"too long": {`the CI runner`, strings.Repeat("x", 201), "at most 200"},
		"control":  {`the CI runner`, `a\u0007b`, "control"},
		"unknown":  {`"since"`, `"sinse"`, "sinse"},
		"tool key": {`{"name":"ci",`, `{"name":"ci","role":"tool","tool":"git",`, "never reserved"},
	} {
		body := strings.Replace(managedReserveJSON, tc.from, tc.to, 1)
		if _, err := loadManaged(t, body); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want one naming %q", name, err, tc.want)
		}
	}
}
