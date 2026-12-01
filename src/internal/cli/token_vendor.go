package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sangehq/authama/src/internal/brand"
	"github.com/sangehq/authama/src/internal/core/tokens"
	"github.com/sangehq/authama/src/internal/platform"
	"github.com/sangehq/authama/src/internal/services/mutation"
	"github.com/sangehq/authama/src/internal/services/tokensvc"
)

// readTokenLine asks for one value that is not a secret (a user name), with
// echo on.
func readTokenLine(c *cobra.Command, label string) (string, error) {
	_, _ = fmt.Fprintf(c.ErrOrStderr(), "%s: ", label)
	s, err := platform.ReadLine(c.InOrStdin())
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New(strings.ToLower(label) + " is empty; nothing saved")
	}
	return s, nil
}

// printRepositoryHint prints the composer.json repositories entry a vendor
// needs, unless tokens.composer_repository is off.
func printRepositoryHint(w io.Writer, label, key, url string) {
	if !tokensvc.ComposerRepositoryHintOn(tokenGetenv) || url == "" {
		return
	}
	_, _ = fmt.Fprintf(w, "\n%s also needs its repository in your project's composer.json:\n\n%s\n\n", label, tokensvc.RepositorySnippet(url))
	_, _ = fmt.Fprintf(w, "`%s token composer-repo --service %s` adds it to the project in this directory.\n", brand.Command, key)
}

// --- composer-repo ---------------------------------------------------------

func newTokenComposerRepoCmd() *cobra.Command {
	var service, url, name, project string
	var dryRun bool
	cmd := &cobra.Command{
		Use: "composer-repo",
		Example: "  " + brand.Command + " token composer-repo --service scramble-pro" + "\n" +
			"  " + brand.Command + " token composer-repo --url https://satis.example.org --name acme --project ../shop",
		Short: "Add a vendor's Composer repository to a project's composer.json (never a credential)",
		Long: "Adds the composer repository a vendor documents to the project's composer.json,\n" +
			"through `composer config repositories.<name> composer <url>`, so Composer edits its\n" +
			"own file and keeps its layout. --service names a vendor (see `token providers`)\n" +
			"and supplies the url and the name; --url and --name give any other repository.\n" +
			"A repository already listed with that url is left alone. The credential goes in\n" +
			"auth.json, through `token set` or `token paste`, never in composer.json.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if service != "" {
				v, ok := tokens.VendorFor(service)
				if !ok {
					return fmt.Errorf("%q is not a vendor service; give --url and --name (vendors: %s)", service, vendorKeys())
				}
				if url == "" {
					url = v.Repository
				}
				if name == "" {
					name = v.Key
				}
			}
			if url == "" || name == "" {
				return errors.New("give --service (a vendor), or --url and --name")
			}
			if project == "" {
				project = "."
			}
			if dryRun {
				_, _ = fmt.Fprintf(c.OutOrStdout(), "would run: composer config --working-dir %s repositories.%s composer %s\n", project, name, url)
				return nil
			}
			added, err := tokensvc.AddComposerRepository(project, name, url)
			if err != nil {
				return err
			}
			if added {
				_, _ = fmt.Fprintf(c.OutOrStdout(), "added repository %s (%s) to %s/composer.json\n", name, url, project)
			} else {
				_, _ = fmt.Fprintf(c.OutOrStdout(), "%s/composer.json already lists %s; nothing changed\n", project, url)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&service, "service", "", "a vendor service, e.g. scramble-pro or laravel-nova (see token providers)")
	cmd.Flags().StringVar(&url, "url", "", "the repository url, when it is not a vendor's")
	cmd.Flags().StringVar(&name, "name", "", "the repository's name in composer.json (default: the vendor's service name)")
	cmd.Flags().StringVar(&project, "project", "", "the project directory holding composer.json (default: this directory)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the composer config command and run nothing")
	return cmd
}

func vendorKeys() string {
	var keys []string
	for _, v := range tokens.Vendors() {
		keys = append(keys, v.Key)
	}
	return strings.Join(keys, ", ")
}

// --- paste -----------------------------------------------------------------

func newTokenPasteCmd() *cobra.Command {
	var file, service, project string
	var dryRun bool
	cmd := &cobra.Command{
		Use: "paste",
		Example: "  pbpaste | " + brand.Command + " token paste" + "\n" +
			"  " + brand.Command + " token paste --file vendor-instructions.txt",
		Short: "Save the http-basic credential a vendor's pasted auth.json or install instructions name",
		Long: "Reads a vendor's auth.json http-basic block, or the install instructions that hold\n" +
			"one, from --file or standard input, and saves that credential to Composer's\n" +
			"auth.json. It takes the host and user name from the paste, and the password too\n" +
			"when the paste carries one; what the paste leaves out is asked for at a\n" +
			"terminal, the password without echo. A host the catalog knows (see `token\n" +
			"providers`) is saved under its vendor service; any other under --service,\n" +
			"satis by default. tokens.paste turns this command off.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if !tokensvc.PasteOn(tokenGetenv) {
				return errors.New("token paste is off (tokens.paste); use `" + brand.Command + " token set`")
			}
			var text []byte
			var err error
			if file != "" {
				text, err = os.ReadFile(file)
			} else {
				if stdinIsTerminal() {
					_, _ = fmt.Fprintln(c.ErrOrStderr(), "Paste the vendor's auth.json or instructions, then press Ctrl-D:")
				}
				text, err = io.ReadAll(c.InOrStdin())
			}
			if err != nil {
				return err
			}
			p, err := tokensvc.ParsePaste(string(text))
			if err != nil {
				return err
			}
			svc := service
			if p.Vendor != nil && svc == "" {
				svc = p.Vendor.Key
			}
			if svc == "" {
				svc = "satis"
			}
			if m := tokens.LoadCatalogServices()[svc]; m != "http-basic" {
				return fmt.Errorf("--service %s is not an http-basic Composer service", svc)
			}
			spec := tokensvc.SetSpec{Service: svc, Server: p.Host, Username: p.Username, Presets: tokensvc.PresetsOn(tokenGetenv)}
			usernameLabel, passwordLabel := "User name", "Password / token"
			if p.Vendor != nil {
				usernameLabel, passwordLabel = tokensvc.Capitalise(p.Vendor.Username), tokensvc.Capitalise(p.Vendor.Password)
			}
			_, _ = fmt.Fprintf(c.ErrOrStderr(), "host %s, service %s, user %s\n", p.Host, svc, orDash(p.Username))
			if dryRun {
				from := "asked for"
				if p.Password != "" {
					from = "taken from the paste"
				}
				_, _ = fmt.Fprintf(c.OutOrStdout(), "would save http-basic for %s (user %s; password %s)\n", p.Host, orDash(p.Username), from)
				return nil
			}
			interactive := stdinIsTerminal()
			if spec.Username == "" {
				if !interactive {
					return fmt.Errorf("the paste names no user name; add it, or run `%s token set --service %s --server %s --username <%s>`",
						brand.Command, svc, p.Host, strings.ToLower(usernameLabel))
				}
				if spec.Username, err = readTokenLine(c, usernameLabel); err != nil {
					return err
				}
			}
			plan, err := spec.Check()
			if err != nil {
				return err
			}
			secret := p.Password
			if secret == "" {
				if !interactive {
					return fmt.Errorf("the paste holds no password; run `%s token set --service %s --server %s --username %s` and type it at the prompt",
						brand.Command, svc, p.Host, spec.Username)
				}
				s, err := platform.ReadSecret(passwordLabel + ": ")
				if err != nil {
					return err
				}
				if secret = strings.TrimSpace(s); secret == "" {
					return errors.New(strings.ToLower(passwordLabel) + " is empty; nothing saved")
				}
			} else {
				_, _ = fmt.Fprintln(c.ErrOrStderr(), "the password came from the paste; it is saved and not shown")
			}
			env, err := tokenEnv(c)
			if err != nil {
				return err
			}
			set, err := plan.Credential(secret)
			if err != nil {
				return err
			}
			mutation.LockForMutation(env.Paths)
			if err := writeTokenTargets(cliTokenIO(c), env, set, []string{tokens.Composer}, project, "", nil); err != nil {
				return err
			}
			label, key := p.Host, svc
			if p.Vendor != nil {
				label = p.Vendor.Label
			}
			printRepositoryHint(c.OutOrStdout(), label, key, p.Repository)
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "read the paste from this file instead of standard input")
	cmd.Flags().StringVar(&service, "service", "", "the http-basic Composer service to save it under, when the host is not a known vendor (default satis)")
	cmd.Flags().StringVar(&project, "project", "", "write the project's auth.json instead of the user one")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "say what would be saved and save nothing")
	return cmd
}
