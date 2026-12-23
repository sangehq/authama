// Package inventory is the deployment-tracking model. Keyed by SHA256
// fingerprint, it turns
// rotation into a checklist and is persisted atomically.
package inventory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/sangehq/authama/src/internal/util/strictjson"
)

const schemaVersion = 1

const dateLayout = "2006-01-02"

func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Deployment records a key installed on one target.
type Deployment struct {
	Target   string  `json:"target"`
	Method   string  `json:"method"` // ssh-copy-id | web-panel | manual | <adapter>
	Date     *string `json:"date"`
	Verified bool    `json:"verified"` // all false == needs-redeploy
}

func (d *Deployment) UnmarshalJSON(b []byte) error {
	type alias Deployment
	var aux alias
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*d = Deployment(aux)
	return nil
}

// KeyRecord is one managed key and where it is deployed. All fields serialize
// unconditionally (null for an unset pointer, [] for no deployments) to match
// the serializer v1 and v2 used, byte-for-byte.
type KeyRecord struct {
	Profile         string       `json:"profile"`
	Path            string       `json:"path"`
	Type            string       `json:"type"`
	Comment         *string      `json:"comment"`
	Created         *string      `json:"created"`
	RotateAfterDays int          `json:"rotate_after_days"`
	ExpiresOn       *string      `json:"expires_on"`
	Deployments     []Deployment `json:"deployments"`
}

func (r *KeyRecord) UnmarshalJSON(b []byte) error {
	type alias KeyRecord
	aux := alias{Type: "ed25519", RotateAfterDays: 365}
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*r = KeyRecord(aux)
	return nil
}

// MarshalJSON emits a nil Deployments slice as [] (not null), matching the
// default_factory=list. The pointer fields already emit null when unset.
func (r KeyRecord) MarshalJSON() ([]byte, error) {
	type alias KeyRecord
	a := alias(r)
	if a.Deployments == nil {
		a.Deployments = []Deployment{}
	}
	return json.Marshal(a)
}

// Deployment status values, as list, audit, export and the web show them.
const (
	StatusNotDeployed   = "not-deployed"   // no deployment recorded: a fresh or regenerated key
	StatusNeedsRedeploy = "needs-redeploy" // deployments recorded, none verified
	StatusDeployed      = "deployed"       // at least one verified deployment
)

// DeployStatus names the key's state: not-deployed when nothing is recorded,
// needs-redeploy when deployments are recorded but none is verified, deployed
// otherwise.
func (r KeyRecord) DeployStatus() string {
	if len(r.Deployments) == 0 {
		return StatusNotDeployed
	}
	if r.NeedsRedeploy() {
		return StatusNeedsRedeploy
	}
	return StatusDeployed
}

// NeedsRedeploy is true when no deployment is verified (e.g. a fresh key).
// It is true for not-deployed keys too; DeployStatus tells the two apart.
func (r KeyRecord) NeedsRedeploy() bool {
	for _, d := range r.Deployments {
		if d.Verified {
			return false
		}
	}
	return true
}

// Inventory is the whole inventory, keyed by fingerprint.
type Inventory struct {
	Version int                  `json:"version"`
	Keys    map[string]KeyRecord `json:"keys"`
	// Events are the key events, by fingerprint. They live in key-events.json
	// beside the inventory (EventsPath), never in it: Load reads them and Save
	// writes them, so a writer that notes one saves it with its records.
	Events map[string]KeyEvents `json:"-"`
}

func (inv *Inventory) UnmarshalJSON(b []byte) error {
	type alias Inventory
	aux := alias{Version: schemaVersion, Keys: map[string]KeyRecord{}}
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*inv = Inventory(aux)
	return nil
}

// New returns an empty inventory.
func New() *Inventory { return &Inventory{Version: schemaVersion, Keys: map[string]KeyRecord{}} }

// Load reads an inventory; a missing file yields an empty inventory (matching v1).
func Load(path string) (*Inventory, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return New(), nil
		}
		return nil, fmt.Errorf("inventory could not be read: %s: %w", path, err)
	}
	var inv Inventory
	if err := json.Unmarshal(data, &inv); err != nil {
		return nil, fmt.Errorf("inventory failed validation: %s: %w", path, strictjson.Explain(err))
	}
	if inv.Keys == nil {
		inv.Keys = map[string]KeyRecord{}
	}
	if inv.Events, err = loadEvents(path, data); err != nil {
		return nil, err
	}
	return &inv, nil
}

// Save writes the inventory as indented JSON, atomically, with its events.
//
// Via a temp file and a rename, not os.WriteFile: WriteFile truncates the target
// and then writes, so a crash or a full disk mid-write leaves a truncated
// inventory - the record of every key's expiry and deployments, lost to a
// partial write. It also keeps whatever mode the file already had, so an
// inventory that had somehow become group-readable stayed that way.
//
// The inventory and key-events.json are two files, so the pair is written
// through a journal (saveEvents): the inventory's rename is the commit point,
// and Load reads whichever events go with the inventory on disk.
func (inv *Inventory) Save(path string) error {
	b, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	text := string(b) + "\n"
	if len(inv.Events) == 0 {
		return writeAtomic(path, text, 0o600)
	}
	return saveEvents(path, text, inv.Events)
}

// FingerprintsByPath returns the inventory's fingerprints ordered by the key's
// path, then by fingerprint, so a report lists keys the same way every run (a
// Go map has no order of its own).
func (inv *Inventory) FingerprintsByPath() []string {
	fps := make([]string, 0, len(inv.Keys))
	for fp := range inv.Keys {
		fps = append(fps, fp)
	}
	sort.Slice(fps, func(i, j int) bool {
		a, b := inv.Keys[fps[i]], inv.Keys[fps[j]]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return fps[i] < fps[j]
	})
	return fps
}

// Record stores a key record under its fingerprint.
func (inv *Inventory) Record(fingerprint string, rec KeyRecord) {
	if inv.Keys == nil {
		inv.Keys = map[string]KeyRecord{}
	}
	inv.Keys[fingerprint] = rec
}

// IsArchivedPathIn reports whether path is a rotation's /old/ predecessor
// slot under the key root, i.e. .../<root>/[<category>/]<profile>/old/<key_name>
// (by structure, so a profile literally named "old" is not mistaken for an
// archived key).
func IsArchivedPathIn(path, root string) bool {
	parts := strings.Split(path, "/")
	n := len(parts)
	if n < 4 || parts[n-2] != "old" {
		return false
	}
	// Flat: .../<root>/<profile>/old/<key>. Categorized:
	// .../<root>/<category>/<profile>/old/<key>.
	return parts[n-4] == root || (n >= 5 && parts[n-5] == root)
}

// ComputeExpiry returns created (YYYY-MM-DD) + rotateAfterDays as YYYY-MM-DD.
func ComputeExpiry(created string, rotateAfterDays int) (string, error) {
	base, err := time.Parse(dateLayout, created)
	if err != nil {
		return "", err
	}
	return base.AddDate(0, 0, rotateAfterDays).Format(dateLayout), nil
}

// Today returns today's date as YYYY-MM-DD.
func Today() string { return time.Now().Format(dateLayout) }
