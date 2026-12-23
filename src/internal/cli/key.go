package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/sangehq/authama/src/internal/core/inventory"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/core/recency"
	"github.com/sangehq/authama/src/internal/platform"
	"github.com/sangehq/authama/src/internal/services/editor"
	"github.com/sangehq/authama/src/internal/services/exports"
	"github.com/sangehq/authama/src/internal/services/keyaudit"
	"github.com/sangehq/authama/src/internal/services/keysvc"
	"github.com/sangehq/authama/src/internal/services/lifecycle"
	"github.com/sangehq/authama/src/internal/services/pubkeys"
	"github.com/sangehq/authama/src/internal/services/reconciler"
	"github.com/sangehq/authama/src/internal/util/csvout"
)

// newKeyCmd is the key lifecycle verb. A key used to exist only as a property of
// a host; these subcommands manage it in its own right - declare and mint one,
// see what state every key is in, and take one away.
func newKeyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "key", Short: "Manage a profile's keys (add/list/delete)"}
	cmd.AddCommand(newKeyAddCmd())
	cmd.AddCommand(newKeyListCmd())
	cmd.AddCommand(newKeyDeleteCmd())
	cmd.AddCommand(newKeyRegenPubCmd())
	cmd.AddCommand(newKeyReserveCmd())
	cmd.AddCommand(newKeyUnreserveCmd())
	cmd.AddCommand(newKeyLifetimeCmd())
	cmd.AddCommand(withDirectRoute(newKeyRevokeCmd()))
	cmd.AddCommand(newKeyAckCmd())
	cmd.AddCommand(newKeyAdoptCmd())
	cmd.AddCommand(newKeyRootCmd())
	return cmd
}

func newKeyDeleteCmd() *cobra.Command {
	var purge, revoke, yes, noKeyBackup, all bool
	var category string
	cmd := &cobra.Command{
		Use:   "delete [<profile/key>|profile|alias ...] [--category <name>] [--all]",
		Short: "Delete a key (refuses while a host uses it)",
		Long: "Delete a key (refuses while a host uses it).\n\n" +
			"Without --purge the manifest declaration and the inventory record go away\n" +
			"and the key files stay on disk, so an accidental delete costs nothing.\n" +
			"--purge deletes the files too, after writing an encrypted backup.\n\n" +
			"Name several keys, profiles or host aliases, a --category or --all to delete\n" +
			"each key among them that no host uses; the ones a host uses are named and kept.",
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if err := needsSelection(args, all, category); err != nil {
				return err
			}
			if !oneKey(c, args, all, category) {
				return deleteMany(c, keysvc.Selection{Selectors: args, Category: category, All: all},
					lifecycle.Options{Purge: purge, Revoke: revoke}, yes, noKeyBackup)
			}
			p, err := resolvePaths(c)
			if err != nil {
				return err
			}
			if yes {
				lockForMutation(p) // nobody is asked, so lock before reading, as ever
			}
			resolve := func() (manifest.KeyRef, error) {
				m, err := manifest.Load(p.Manifest())
				if err != nil {
					return manifest.KeyRef{}, err
				}
				return m.ResolveKeySelector(args[0])
			}
			ref, err := resolve()
			if err != nil {
				return err
			}
			out := c.OutOrStdout()
			what := fmt.Sprintf("Delete key %s?", ref)
			if purge {
				what = fmt.Sprintf("Delete key %s AND its files on disk?", ref)
			}
			if err := confirmOrAbort(c, what, yes); err != nil {
				return err
			}
			if !yes {
				if err := recheck(p, ref.String(), func() (string, error) {
					r, err := resolve()
					return r.String(), err
				}); err != nil {
					return err
				}
			}
			if purge {
				if err := backupKeysBeforeDestroying(p, out, noKeyBackup); err != nil {
					return err
				}
			}
			snapshotBeforeMutation(p)
			res, err := lifecycle.New(p, platform.EmitUseKeychain()).
				DeleteKey(ref, lifecycle.Options{Purge: purge, Revoke: revoke})
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintln(out, res.Format())
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also delete the key files from disk")
	cmd.Flags().BoolVar(&revoke, "revoke", false, "revoke the deployed public key from its targets first")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	cmd.Flags().BoolVar(&all, "all", false, "delete every key no host uses")
	cmd.Flags().StringVar(&category, "category", "", "delete every key no host uses in profiles of this category")
	cmd.Flags().BoolVar(&noKeyBackup, "no-key-backup", false,
		"purge without writing an encrypted backup first (the key is then unrecoverable)")
	return cmd
}

func newKeyAddCmd() *cobra.Command {
	var host, keyType string
	var rotateAfterDays int
	var passphrase bool
	cmd := &cobra.Command{
		Use:   "add <profile> <name>",
		Short: "Declare a key on a profile and mint it",
		Long: "Declare a key on a profile and mint it.\n\n" +
			"--host wires the key to an existing host in the same profile, which is\n" +
			"what makes it a rendered IdentityFile. Without it the key is minted but\n" +
			"UNWIRED: it exists on disk and nothing uses it.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			profile, name := args[0], args[1]
			p, err := resolvePaths(c)
			if err != nil {
				return err
			}
			lockForMutation(p)
			out := c.OutOrStdout()

			// Prompt before mutating anything, so an abandoned prompt leaves the
			// manifest untouched.
			pw := ""
			if passphrase {
				secret, err := readPassphrase(c.InOrStdin())
				if err != nil {
					return err
				}
				pw = secret
			}

			snapshotBeforeMutation(p)
			ed := editor.New(p)
			if err := ed.AddKey(profile, name,
				strPtrIf(c, "type", keyType), intPtrIf(c, "rotate-after-days", rotateAfterDays),
				host); err != nil {
				return err
			}

			m, err := manifest.Load(p.Manifest())
			if err != nil {
				return err
			}
			inv, err := inventory.Load(p.Inventory())
			if err != nil {
				return err
			}
			ref := manifest.KeyRef{Profile: profile, KeyName: name}
			minted, err := reconciler.New(p, m, inv, platform.EmitUseKeychain()).MintRef(ref, pw)
			if err != nil {
				return err
			}
			switch {
			case minted != nil:
				_, _ = fmt.Fprintf(out, "minted %s  %s  (not-deployed)\n", ref, minted.Fingerprint)
			default:
				_, _ = fmt.Fprintf(out, "declared %s (a key already exists at that path; left untouched)\n", ref)
			}
			if host != "" {
				_, _ = fmt.Fprintf(out, "wired to host %s\n", host)
			} else {
				_, _ = fmt.Fprintf(out, "UNWIRED: no host uses %s yet. Wire it with:\n"+
					"  authama ssh host edit %s <alias> --key-name %s\n"+
					"or keep it for later: authama ssh key reserve %s --for <what>\n", ref, profile, name, ref)
			}
			return applyManifestEdit(c, p)
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "wire an existing host in this profile to the key")
	cmd.Flags().StringVar(&keyType, "type", "", "key algorithm (default: the manifest's defaults.key_type)")
	cmd.Flags().IntVar(&rotateAfterDays, "rotate-after-days", 0,
		"rotation interval for this key (default: the manifest's defaults.rotate_after_days)")
	cmd.Flags().BoolVar(&passphrase, "passphrase", false, "protect the new key (prompts without echo)")
	return cmd
}

func newKeyListCmd() *cobra.Command {
	var asCSV, asJSON, onlyNew bool
	var since string
	cmd := &cobra.Command{
		Use:   "list [profile|alias|key]",
		Short: "Every key with its fingerprint, expiry, hosts and state",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			selector := ""
			if len(args) > 0 {
				selector = args[0]
			}
			p, err := resolvePaths(c)
			if err != nil {
				return err
			}
			m, err := manifest.Load(p.Manifest())
			if err != nil {
				return err
			}
			inv, err := inventory.Load(p.Inventory())
			if err != nil {
				return err
			}
			rows, err := keysvc.New(m, inv, p.SSHDir).Rows(selector)
			if err != nil {
				return err
			}
			now := time.Now()
			rec := keysvc.Recency(m, inv, p.Inventory(), rows, recency.FromEnv(nil), now)
			if onlyNew {
				rows = slices.DeleteFunc(rows, func(r keysvc.Row) bool { return !rec[r.Ref.String()].IsNew })
			}
			if since != "" {
				cutoff, err := recency.ParseSince(since, now)
				if err != nil {
					return err
				}
				rows = slices.DeleteFunc(rows, func(r keysvc.Row) bool { return !rec[r.Ref.String()].ChangedSince(cutoff) })
			}
			if asCSV {
				return csvout.Write(c.OutOrStdout(), exports.Keys(rows))
			}
			if asJSON {
				return writeKeyJSON(c.OutOrStdout(), rows, rec)
			}
			writeKeyTable(c.OutOrStdout(), rows, rec)
			if selector == "" && !onlyNew && since == "" {
				writeReserved(c.OutOrStdout(), m, inv, p.SSHDir, vmConfig(p).PlannedKeys())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asCSV, "csv", false, "print the keys as CSV, one row each, header first")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the keys as JSON, each with its recency: events, ages, is_new and pill")
	cmd.Flags().BoolVar(&onlyNew, "new", false, "only the keys labelled new (see keys.new_window_days)")
	cmd.Flags().StringVar(&since, "since", "",
		"only the keys created, added, deployed, rotated, restored, retired or revoked since a duration ago (36h, 7d) or a date (2026-11-01)")
	cmd.MarkFlagsMutuallyExclusive("csv", "json")
	return cmd
}

// keyJSON is one key as `key list --json` prints it.
type keyJSON struct {
	Key         string         `json:"key"`
	Type        string         `json:"type"`
	Fingerprint string         `json:"fingerprint"`
	Created     string         `json:"created"`
	ExpiresOn   string         `json:"expires_on"`
	Hosts       []string       `json:"hosts"`
	State       string         `json:"state"`
	Recency     recency.Status `json:"recency"`
}

func writeKeyJSON(out io.Writer, rows []keysvc.Row, rec map[string]recency.Status) error {
	list := make([]keyJSON, 0, len(rows))
	for _, r := range rows {
		hosts := r.Hosts
		if hosts == nil {
			hosts = []string{}
		}
		list = append(list, keyJSON{Key: r.Ref.String(), Type: r.Type, Fingerprint: r.Fingerprint, Created: r.Created,
			ExpiresOn: r.ExpiresOn, Hosts: hosts, State: r.Status, Recency: rec[r.Ref.String()]})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(list)
}

// writeKeyTable renders the key table. AGE is how long ago the key was
// created, added or rotated in, and STATUS its recency pill (new, current, old,
// ageing, due soon, overdue, revoked, retired), as words: no colour.
func writeKeyTable(out io.Writer, rows []keysvc.Row, rec map[string]recency.Status) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(out, "no keys in the manifest (add one with `authama ssh key add`)")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KEY\tTYPE\tFINGERPRINT\tEXPIRES\tAGE\tSTATUS\tHOSTS\tSTATE")
	for _, r := range rows {
		state := r.Status
		if notes := keyaudit.Notes(r); len(notes) > 0 {
			state += "  " + strings.Join(notes, ",")
		}
		st := rec[r.Ref.String()]
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.Ref, r.Type, dash(r.Fingerprint), dash(r.ExpiresOn), dash(st.Age), dash(st.Pill.Label),
			dash(strings.Join(r.Hosts, ",")), state)
	}
	_ = tw.Flush()
}

// writeReserved lists the keys kept on purpose under the key table.
func writeReserved(out io.Writer, m *manifest.Manifest, inv *inventory.Inventory, sshDir string,
	planned map[string]manifest.ReservedKey) {
	rep, err := keyaudit.New(m, inv, sshDir).WithPlanned(planned).Audit(false)
	if err != nil || len(rep.Reserved) == 0 {
		return
	}
	_, _ = fmt.Fprintln(out, "\nreserved (kept on purpose; `authama ssh key unreserve` drops one):")
	for _, r := range rep.Reserved {
		_, _ = fmt.Fprintln(out, "  "+r.Line())
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func newKeyRegenPubCmd() *cobra.Command {
	var all, dryRun, yes bool
	var category string
	cmd := &cobra.Command{
		Use:   "regen-pub [<[profile/]key>|profile|alias ...] [--category <name>] [--all]",
		Short: "Rebuild public keys from their private key or 1Password item",
		Long: "Rebuild each selected key's .pub from the key it belongs to: the private key\n" +
			"file (ssh-keygen -y), or the vault item for a profile whose key_store is\n" +
			"1password. Repairs a missing or wrong .pub; never changes a private key.\n\n" +
			"A .pub that was a different key is reported as rewritten, with a reminder to\n" +
			"redeploy. A private key with a passphrase is skipped, with the command to\n" +
			"derive it by hand.",
		RunE: func(c *cobra.Command, args []string) error {
			p, err := resolvePaths(c)
			if err != nil {
				return err
			}
			willAsk := !dryRun && asks(yes)
			if !willAsk {
				lockForMutation(p)
			}
			load := func() (*inventory.Inventory, []keysvc.Row, *pubkeys.Service, error) {
				m, err := manifest.Load(p.Manifest())
				if err != nil {
					return nil, nil, nil, err
				}
				inv, err := inventory.Load(p.Inventory())
				if err != nil {
					return nil, nil, nil, err
				}
				rows, err := keysvc.New(m, inv, p.SSHDir).Select(keysvc.Selection{Selectors: args, Category: category, All: all})
				if err != nil {
					return nil, nil, nil, err
				}
				return inv, rows, pubkeys.New(m, inv), nil
			}
			inv, rows, svc, err := load()
			if err != nil {
				return err
			}
			if !dryRun {
				if err := confirmChange(c, fmt.Sprintf("Regenerate the .pub of %d key(s).", len(rows)), yes); err != nil {
					return err
				}
				if willAsk {
					// Asked unlocked; the keys it named must still be the keys it does.
					shown := refsOf(rows)
					if err := recheck(p, shown, func() (string, error) {
						var err error
						inv, rows, svc, err = load()
						return refsOf(rows), err
					}); err != nil {
						return err
					}
				}
				snapshotBeforeMutation(p)
			}
			results := svc.Regenerate(rows, dryRun)
			_, _ = fmt.Fprintln(c.OutOrStdout(), pubkeys.Format(results, dryRun))
			failed := false
			for _, r := range results {
				failed = failed || r.Action == pubkeys.Failed
			}
			if !dryRun {
				if err := inv.Save(p.Inventory()); err != nil {
					return err
				}
			}
			if failed {
				return errNotClean
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "every key in the manifest")
	cmd.Flags().StringVar(&category, "category", "", "every key in profiles of this category")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "report what would change, and change nothing")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}

// refsOf names a selection's keys, in order, for recheck to compare.
func refsOf(rows []keysvc.Row) string {
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Ref.String())
	}
	return strings.Join(names, ",")
}
