package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/sangehq/authama/src/internal/brand"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/bundler"
	"github.com/sangehq/authama/src/internal/services/keystore"
	"github.com/sangehq/authama/src/internal/util/envnames"
	"github.com/sangehq/authama/src/internal/util/paths"
)

func newBundleCmd() *cobra.Command {
	var recipient, output, signKey string
	var keep int
	cmd := &cobra.Command{
		Use:   "bundle",
		Short: "Write an encrypted backup of keys + state (read back with restore)",
		Long: "Encrypted backup of keys + state.\n\n" +
			"Old bundles are kept, not pruned: they are encrypted, and silently deleting the\n" +
			"only copy of a key would be worse than letting them accumulate. Pass --keep to\n" +
			"trim the destination once the new bundle is written.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := resolvePaths(c)
			if err != nil {
				return err
			}
			// The bundle has to be of one consistent state, not of a manifest
			// and inventory another command is halfway through writing.
			lockForMutation(p)
			recip := recipient
			if recip == "" {
				recip = envnames.Get(nil, envnames.AgeRecipient)
			}
			dest := output
			if dest == "" {
				dest = p.DistDir()
			}
			stamp := time.Now().Format("20060102-150405")
			res, err := bundler.New(p.SSHDir, p.ConfigDir, bundler.AgeCipher{}).WithKeyRoot(manifest.KeyRootAt(p.Manifest())).Bundle(recip, dest, stamp)
			if err != nil {
				return err
			}
			out := c.OutOrStdout()
			_, _ = fmt.Fprintln(out, res.Format())
			if signKey != "" {
				if err := signWritten(c, p, res.AgePath, signKey); err != nil {
					return fmt.Errorf("the bundle is written, but not signed: %w", err)
				}
			}
			if keep > 0 {
				for _, pruned := range pruneBundles(dest, keep) {
					_, _ = fmt.Fprintf(out, "pruned %s\n", pruned)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&recipient, "recipient", "r", "", "age recipient (else $AUTHAMA_AGE_RECIPIENT)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "destination dir (else dist/ in the state home)")
	cmd.Flags().IntVar(&keep, "keep", 0, "after bundling, keep only the newest N bundles (0 keeps all)")
	signFlag(cmd, &signKey)
	return cmd
}

// backupKeysBeforeDestroying is bundler.BackupBeforeDestroying, which the web
// UI's purge shares.
func backupKeysBeforeDestroying(p paths.Paths, out io.Writer, skip bool) error {
	return bundler.BackupBeforeDestroying(p, out, skip)
}

// pruneBundles is bundler.Prune.
func pruneBundles(dir string, keep int) []string { return bundler.Prune(dir, keep) }

func newRestoreCmd() *cobra.Command {
	var identity, signers string
	var yes, allowRisky, requireSig bool
	cmd := &cobra.Command{
		Use:   "restore <bundle.age>",
		Short: "Restore keys + state from an encrypted bundle (see bundle)",
		Long: "Restore keys + state from an encrypted bundle (see bundle).\n\n" +
			"The bundle is decrypted and checked before anything is written. A bundle whose\n" +
			"manifest sets SSH options that could redirect or weaken connections (a ControlPath\n" +
			"or IdentityAgent outside ~/.ssh and $XDG_RUNTIME_DIR, ForwardAgent or\n" +
			"StrictHostKeyChecking no for every host), or whose providers.json sends a token to a host\n" +
			"this build's catalog does not, is refused, naming each one: a bundle does\n" +
			"not prove who made it. Pass --allow-risky-options to restore one you made yourself.\n\n" +
			"A bundle written with --sign-key has a signature, <bundle>.sig, next to it. It is\n" +
			"checked first: a bundle changed after it was signed is refused. An unsigned bundle, or\n" +
			"one signed by a key bundle_signers does not trust, is restored with a warning, which\n" +
			"the question repeats; --require-signature refuses it instead.",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			p, err := resolvePaths(c)
			if err != nil {
				return err
			}
			if agepassIsPassphraseFile(args[0]) {
				return fmt.Errorf("%s is a full setup export, encrypted with a passphrase: import it with `%s setup import %s`",
					args[0], brand.Command, args[0])
			}
			// A signature next to the bundle is checked before it is
			// decrypted: a changed bundle is refused, always.
			sig, err := checkSignature(c, p, args[0], signers, requireSig, true)
			if err != nil {
				return err
			}
			lockForMutation(p)
			ident := identity
			if ident == "" {
				if env := envnames.Get(nil, envnames.AgeIdentityFile); env != "" {
					ident = env
				}
			}
			b := bundler.New(p.SSHDir, p.ConfigDir, bundler.AgeCipher{}).WithKeyRoot(manifest.KeyRootAt(p.Manifest())).
				WithReplacedDir(bundler.ReplacedDir(p, time.Now()))
			if allowRisky {
				b = b.AllowRiskyOptions()
			}
			// Decrypted and read first, writing nothing, so the question
			// below can say what the bundle would set (audit A-SEC-13).
			opened, err := b.Open(args[0], ident)
			if err != nil {
				return err
			}
			question := "Restore ~/.ssh from this bundle? Every file it replaces with different content, private keys included, is kept first in the state home's replaced/ folder"
			if w := sig.Warning(args[0]); w != "" {
				question += "\n" + w
			}
			if risky := opened.Risky(); len(risky) > 0 {
				if !allowRisky {
					return bundler.RiskyError(risky)
				}
				question += "\nIt sets these options, which you allowed with --allow-risky-options:"
				for _, r := range risky {
					question += "\n  " + r.String()
				}
			}
			if err := confirmOrAbort(c, question, yes); err != nil {
				return err
			}
			snapshotBeforeMutation(p)
			ks := keystore.New()
			res, err := b.LayDown(opened, ks.Fingerprint)
			if err != nil {
				return err
			}
			finishErr := finishRestore(p)
			_, _ = fmt.Fprintln(c.OutOrStdout(), res.Format())
			if finishErr != nil {
				return fmt.Errorf("keys restored, but ~/.ssh is not usable yet: %w", finishErr)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&identity, "identity", "i", "", "age identity file (else $AUTHAMA_AGE_IDENTITY_FILE)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	cmd.Flags().BoolVar(&allowRisky, "allow-risky-options", false, "restore a bundle that sets SSH options that could redirect or weaken connections, or sends a token to another host (you made it yourself)")
	verifyFlags(cmd, &requireSig, &signers)
	return cmd
}

// finishRestore is bundler.FinishRestore, which the web UI's restore shares.
func finishRestore(p paths.Paths) error { return bundler.FinishRestore(p) }
