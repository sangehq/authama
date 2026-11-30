package mutation

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sync"

	"github.com/sangehq/authama/src/internal/brand"
	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/snapshots"
	"github.com/sangehq/authama/src/internal/util/applog"
	"github.com/sangehq/authama/src/internal/util/envnames"
	"github.com/sangehq/authama/src/internal/util/log"
	"github.com/sangehq/authama/src/internal/util/paths"
	"github.com/sangehq/authama/src/internal/version"
)

// Scope is one command a person asked for. It becomes an operation in the
// history only if it mutates: the guard opens the operation the first time the
// command takes the lock, so a read-only command records nothing, and a
// mutating one is recorded without code of its own.
type Scope struct {
	Command  string   // "host add"
	Args     []string // already redacted
	Source   string   // history.SourceCLI or SourceWeb (SourceTUI: operations the removed menu recorded)
	DryRun   bool
	Subjects []history.Subject
	OpID     string // optional: the id to record under, so a caller can link to it
	// Paths is the layout the command runs against, when the caller knows it.
	// An audit event raised before the command takes the lock opens the
	// operation against it; without it, only the state home is known (from
	// the event's audit-log path), not the config home.
	Paths paths.Paths
}

// ErrDeclined marks an error that means the person, or the state, said no:
// a scope that ends with it is recorded as aborted, not as a failure.
var ErrDeclined = errors.New("declined")

// Outcome is how a scope ended.
type Outcome struct {
	Err     error
	Aborted bool // the person declined a confirmation
}

type frame struct {
	scope Scope
	op    *history.Op
	store *history.Store
	p     paths.Paths
	seal  sealState
	// snap is the snapshot the guard took for this scope, with the home it
	// covers and the manifest and inventory as they were then, so a scope
	// that fails having changed nothing can give the slot back (discardSnap).
	snap                    string
	snapHome                paths.Paths
	manifestAt, inventoryAt string
	// retain is the retention count to prune to once the scope ends with its
	// snapshot kept (audit A-BUG-04).
	retain int
}

var (
	recMu     sync.Mutex
	stack     []*frame
	warned    bool
	suspended int
	// Disabled turns recording off. The tests that are not about history set
	// it; $AUTHAMA_HISTORY=0 does too (see off), read at use rather than at
	// start-up so a value from .env or authama.json applies.
	Disabled = false
)

// off reports whether recording is turned off.
func off() bool { return Disabled || envnames.Get(nil, envnames.History) == "0" }

// Begin starts a scope. Scopes nest: an outer scope may hold several actions,
// each its own scope inside it, recorded separately. (The removed terminal
// menu was the outer scope that needed this.)
func Begin(s Scope) {
	recMu.Lock()
	defer recMu.Unlock()
	stack = append(stack, &frame{scope: s})
}

// End closes the innermost scope and, if it mutated, records how it ended and
// what the manifest and inventory were afterwards.
func End(o Outcome) {
	recMu.Lock()
	defer recMu.Unlock()
	if len(stack) == 0 {
		return
	}
	f := stack[len(stack)-1]
	stack = stack[:len(stack)-1]
	resealAfter(f)
	discarded := (o.Err != nil || o.Aborted) && discardSnap(f)
	if f.snap != "" && !discarded {
		// The snapshot is a restore point now, so make room for it.
		snapshots.Prune(f.snapHome.SnapshotsDir(), f.retain)
	}
	if f.op == nil || f.store == nil {
		return
	}
	if discarded {
		f.op.Snapshot = ""
		if err := f.store.SetSnapshot(f.op.OpID, ""); err != nil {
			warn(err)
		}
	}
	defer func() { _ = f.store.Close() }()
	op := f.op
	switch {
	case o.Aborted:
		op.Result = history.ResultAborted
	case o.Err != nil:
		op.Result = history.ResultError
		op.Error = o.Err.Error()
	case f.scope.DryRun:
		op.Result = history.ResultDryRun
	default:
		op.Result = history.ResultOK
	}
	op.ManifestAfter = putManifest(f.store, f.p.Manifest())
	op.InventoryAfter = hashFile(f.p.Inventory())
	if err := f.store.Finish(op); err != nil {
		warn(err)
	}
}

// opening is called by the guard each time a command takes the lock. The
// first call in a scope opens its operation; later ones do nothing.
func opening(p paths.Paths) {
	if off() {
		return
	}
	recMu.Lock()
	defer recMu.Unlock()
	if suspended > 0 {
		return
	}
	f := top()
	if f == nil || f.op != nil {
		return
	}
	openLocked(f, p)
}

// Depth is how many scopes are open: 0 outside any command or change.
func Depth() int {
	recMu.Lock()
	defer recMu.Unlock()
	return len(stack)
}

func top() *frame {
	if len(stack) == 0 {
		return nil
	}
	return stack[len(stack)-1]
}

func openLocked(f *frame, p paths.Paths) {
	s, err := openStore(p)
	if err != nil {
		warn(err)
		return
	}
	op := &history.Op{
		OpID:            f.scope.OpID,
		Command:         f.scope.Command,
		Args:            f.scope.Args,
		Source:          f.scope.Source,
		Version:         version.Version,
		Subjects:        f.scope.Subjects,
		ManifestBefore:  putManifest(s, p.Manifest()),
		InventoryBefore: hashFile(p.Inventory()),
	}
	if u, err := user.Current(); err == nil {
		op.OSUser = u.Username
	}
	op.Machine, _ = os.Hostname()
	if err := s.Begin(op); err != nil {
		_ = s.Close()
		warn(err)
		return
	}
	f.op, f.store, f.p = op, s, p
}

// openStore opens the history and, the first time, imports what was on disk.
// The caller holds the advisory lock, which is what makes the import safe.
func openStore(p paths.Paths) (*history.Store, error) {
	s, err := history.Open(p.HistoryDB())
	if err != nil {
		if s != nil {
			_ = s.Close()
		}
		return nil, err
	}
	if s.NeedsBackfill() {
		if _, err := s.Backfill(SourcesFor(p)); err != nil {
			warn(fmt.Errorf("importing the earlier audit log: %w", err))
		}
	}
	return s, nil
}

// SourcesFor names what a backfill reads for the config home p.
func SourcesFor(p paths.Paths) history.Sources {
	return history.Sources{AuditLog: p.AuditLog(), Inventory: p.Inventory(),
		SnapshotsDir: p.SnapshotsDir(), Manifest: p.Manifest()}
}

// recordSnapshot attaches the guard's snapshot, or the reason there is none,
// to the open operation. A snapshot that failed used to vanish without a
// trace; it is now on the record, though the command still runs. It reports
// whether the scope took the snapshot as its own, in which case End prunes.
func recordSnapshot(p paths.Paths, snap string, retain int, snapErr error) (owned bool) {
	recMu.Lock()
	defer recMu.Unlock()
	f := top()
	if f == nil {
		return false
	}
	if snap != "" && f.snap == "" {
		f.snap, f.snapHome, f.retain = snap, p, retain
		f.manifestAt, f.inventoryAt = hashFile(p.Manifest()), hashFile(p.Inventory())
		owned = true
	}
	if f.op == nil {
		return owned
	}
	if snap != "" {
		f.op.Snapshot = filepath.Base(snap)
		if err := f.store.SetSnapshot(f.op.OpID, f.op.Snapshot); err != nil {
			warn(err)
		}
	}
	if snapErr != nil {
		if err := f.store.AddEvent(f.op.OpID, history.Now(), "snapshot.failed",
			[]log.Field{{Key: "error", Value: snapErr.Error()}}, f.op.Source, ""); err != nil {
			warn(err)
		}
	}
	return owned
}

// sinkEvent files an audit event under the operation that raised it. An
// event outside any scope, or from another config home, is left to audit.log.
func sinkEvent(e log.Event) {
	if e.Err != nil {
		auditWriteFailed(e)
	}
	if off() {
		return
	}
	recMu.Lock()
	defer recMu.Unlock()
	if suspended > 0 {
		return
	}
	f := top()
	if f == nil {
		return
	}
	if f.op == nil {
		// An event means the scope changed something even if it never took
		// the lock (W6, W8); open its operation so the event has a home.
		openLocked(f, eventHome(f.scope, e.AuditLog))
		if f.op == nil {
			return
		}
	}
	// Compare the audit logs, not a home derived from one: the log is under
	// the state home, which is not the config home in the default layout, so
	// comparing it with ConfigDir dropped every event there (audit B-01).
	if filepath.Clean(f.p.AuditLog()) != filepath.Clean(e.AuditLog) {
		return
	}
	if err := f.store.AddEvent(f.op.OpID, e.TS, e.Name, e.Fields, f.op.Source, ""); err != nil {
		warn(err)
	}
}

// eventHome is the layout an event written to auditLog belongs to: the
// scope's own when it writes that log, else one rebuilt from the log's path,
// which knows the state home and nothing else.
func eventHome(s Scope, auditLog string) paths.Paths {
	if s.Paths.ConfigDir != "" && filepath.Clean(s.Paths.AuditLog()) == filepath.Clean(auditLog) {
		return s.Paths
	}
	return paths.Paths{ConfigDir: filepath.Dir(filepath.Dir(auditLog))}
}

// Suspend stops recording until the returned function is called. A preview
// runs a change against a throwaway copy of the home, and what it does there
// is not something that happened. The caller must keep anything real from
// running meanwhile; change does, by previewing and applying one at a time.
func Suspend() func() {
	recMu.Lock()
	suspended++
	recMu.Unlock()
	return func() {
		recMu.Lock()
		suspended--
		recMu.Unlock()
	}
}

// InstallSink routes audit events into the history. The command layer calls it
// once at start-up; util/log cannot import the store itself.
func InstallSink() { log.SetSink(sinkEvent) }

func putManifest(s *history.Store, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sha, err := s.PutManifest(b)
	if err != nil {
		warn(err)
	}
	return sha
}

func hashFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return history.Hash(b)
}

// warn says once per process that history is not being recorded. The command
// itself carries on: audit.log still has the events, and `authama history`
// reports the shortfall.
// auditWarned is set once the user has been told audit.log cannot be
// written, so a run of failures says so once.
var auditWarned bool

// auditWriteFailed reports an audit record that did not reach audit.log: once
// on stderr, and every time in authama.log (review F6). Until then a full disk
// or a wrong permission dropped token.write and setup.export records silently.
func auditWriteFailed(e log.Event) {
	applog.Warn("audit log write failed", "path", e.AuditLog, "event", e.Name, "error", e.Err.Error())
	recMu.Lock()
	first := !auditWarned
	auditWarned = true
	recMu.Unlock()
	if first {
		_, _ = fmt.Fprintf(os.Stderr, brand.Command+": WARNING: could not write the audit log %s (%v); this operation is not in it\n", e.AuditLog, e.Err)
	}
}

func warn(err error) {
	if warned {
		return
	}
	warned = true
	_, _ = fmt.Fprintf(os.Stderr, brand.Command+": WARNING: the operation history was not recorded (%v); audit.log still was\n", err)
}

// FinishEarly records the current scope's operation as done now and closes the
// history database, so nothing in the state home stays open. A factory reset
// needs it: Windows will not rename a folder holding an open file, and the
// database is inside the folder being moved. End then has nothing to record.
func FinishEarly() {
	recMu.Lock()
	defer recMu.Unlock()
	f := top()
	if f == nil || f.op == nil || f.store == nil {
		return
	}
	f.op.Result = history.ResultOK
	f.op.ManifestAfter = putManifest(f.store, f.p.Manifest())
	f.op.InventoryAfter = hashFile(f.p.Inventory())
	if err := f.store.Finish(f.op); err != nil {
		warn(err)
	}
	_ = f.store.Close()
	f.op, f.store = nil, nil
	f.seal = sealState{} // the home is going; nothing to reseal
}

// discardSnap removes the snapshot a failed or declined scope took, when the
// scope changed nothing it covers: the manifest and inventory are as they were
// when it was taken, and ~/.ssh still matches it. Each refused command (a
// typo, a name already taken) used to keep one, and with a handful kept, a few
// typos pushed every real restore point out (review R-BUG-06). A scope that
// failed after changing something keeps its snapshot.
func discardSnap(f *frame) bool {
	if f.snap == "" {
		return false
	}
	p := f.snapHome
	if hashFile(p.Manifest()) != f.manifestAt || hashFile(p.Inventory()) != f.inventoryAt {
		return false
	}
	if !snapshots.MatchesTree(f.snap, p.SSHDir) {
		return false
	}
	return os.Remove(f.snap) == nil
}
