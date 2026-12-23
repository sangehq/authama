package keyaudit

import (
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/manifest"
)

// A declared key no host uses fails the audit until it is reserved; then it is
// information, even under --strict. A host taking it makes the note stale.
func TestReservedManagedKeyIsNotUnwired(t *testing.T) {
	f := newFixture(t)
	if rep := audit(t, f, false); rep.OK() || len(rep.ByState(Unwired)) != 1 ||
		!strings.Contains(rep.ByState(Unwired)[0].Fix, "key reserve work/work_spare-ed25519") {
		t.Fatalf("before reserving, the key should fail as unwired and say how to keep it: %+v", rep.Findings)
	}
	ref := manifest.KeyRef{Profile: "work", KeyName: "work_spare-ed25519"}
	if !manifest.ReserveManaged(f.svc.m, ref, &manifest.KeyReservation{For: "the CI runner", Note: "not made yet"}) {
		t.Fatal("the key is declared, so it can be reserved")
	}
	rep := audit(t, f, true)
	if !rep.OK() || len(rep.Findings) != 0 {
		t.Fatalf("a reserved key should not be a finding: %+v", rep.Findings)
	}
	if len(rep.Reserved) != 1 || rep.Reserved[0].State != ReservedKept || rep.Reserved[0].Place() != ref.String() {
		t.Fatalf("reserved = %+v", rep.Reserved)
	}
	if l := strings.Join(rep.ReservedLines(), "\n"); !strings.Contains(l, ref.String()+" - reserved for the CI runner: not made yet") {
		t.Errorf("lines:\n%s", l)
	}

	p := f.svc.m.Profiles["work"]
	p.Hosts[0].KeyName = &ref.KeyName
	f.svc.m.SetProfile("work", p)
	if bad := audit(t, f, false).ReservedProblems(); len(bad) != 1 || bad[0].State != ReservedAdopted {
		t.Errorf("a reservation on a key a host uses should be flagged: %+v", bad)
	}
}
