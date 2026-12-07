package change

import (
	"io"
	"os"
	"time"

	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/structure"
	"github.com/sangehq/authama/src/internal/util/paths"
)

// StructurePlan is `authama ssh structure approve`: an approved plan of key
// moves (see services/structure), never a suggestion carried out unasked.
// Moves within ~/.ssh happen in the preview's copy too - a private key's
// placeholder is renamed - so the preview shows each as a file removed and
// one created, beside the manifest and config diffs. A key taken from the
// config home is moved on apply only (the copy does not hold it), which the
// effects say.
func StructurePlan(moves []structure.Move) Change {
	args := make([]string, 0, len(moves))
	var subjects []history.Subject
	seen := map[string]bool{}
	for _, mv := range moves {
		args = append(args, mv.Line())
		for _, prof := range mv.Profiles() {
			if !seen[prof] {
				seen[prof] = true
				subjects = append(subjects, history.Subject{Kind: history.KindProfile, Name: prof})
			}
		}
	}
	return Change{
		Command: "ssh structure approve", Args: args, Subjects: subjects,
		Effects: func(p paths.Paths) ([]string, error) {
			out := structure.ConfigHomeEffects(p, moves)
			return append(out, "copies each key it moves (owner-only) to .state/moved/<time>/ in the state home "+
				"first, and records each move in history"), nil
		},
		OnApply: func(p paths.Paths, out io.Writer) error {
			return structure.MoveConfigHome(p, moves, out)
		},
		Run: func(p paths.Paths, out io.Writer) error {
			if _, err := structure.Apply(p, moves, out); err != nil {
				return err
			}
			if _, err := os.Stat(p.Manifest()); err == nil {
				return ApplyManifestEdit(out, p)
			}
			return nil
		},
	}
}

// StructureDismiss is `authama ssh structure dismiss <id> [--undo]`: hides a
// suggestion from the structure list (or shows it again). It moves nothing
// and is kept in the state home only.
func StructureDismiss(id string, undo bool) Change {
	args, verb := []string{id}, "hides"
	if undo {
		args, verb = append(args, "--undo"), "shows again"
	}
	return Change{
		Command: "ssh structure dismiss", Args: args, NoSnapshot: true,
		Effects: func(paths.Paths) ([]string, error) {
			return []string{verb + " suggestion " + id + " in the structure list; no file moves"}, nil
		},
		Run: func(p paths.Paths, out io.Writer) error {
			return structure.Dismiss(p, []string{id}, undo, time.Now())
		},
	}
}

// StructureRuleAdd is `ssh structure rules add`.
func StructureRuleAdd(r structure.Rule) Change {
	args := []string{"--tool", r.Tool}
	if r.Profile != "" {
		args = append(args, "--profile", r.Profile)
	}
	if r.NameGlob != "" {
		args = append(args, "--name", r.NameGlob)
	}
	if r.CommentRe != "" {
		args = append(args, "--comment", r.CommentRe)
	}
	if r.Fingerprint != "" {
		args = append(args, "--fingerprint", r.Fingerprint)
	}
	if r.ToolKind != "" {
		args = append(args, "--kind", r.ToolKind)
	}
	if r.AutoApply {
		args = append(args, "--auto")
	}
	return Change{
		Command: "ssh structure rules add", Args: args, NoSnapshot: true,
		Effects: func(paths.Paths) ([]string, error) {
			return []string{"stores a purpose-classification rule in the state home; no key files move"}, nil
		},
		Run: func(p paths.Paths, out io.Writer) error {
			id, err := structure.AddRule(p, r)
			if err != nil {
				return err
			}
			_, _ = io.WriteString(out, "added rule "+id+"\n")
			return nil
		},
	}
}

// StructureRuleAuto is `ssh structure rules set <id> --auto`.
func StructureRuleAuto(id string, auto bool) Change {
	args := []string{id, "--auto"}
	if !auto {
		args = []string{id, "--auto=false"}
	}
	return Change{
		Command: "ssh structure rules set", Args: args, NoSnapshot: true,
		Effects: func(p paths.Paths) ([]string, error) {
			r, err := structure.FindRule(p, id)
			if err != nil {
				return nil, err
			}
			verb := "disables"
			if auto {
				verb = "enables"
			}
			return []string{verb + " auto-apply for rule " + r.ID + " (still snapshotted when it runs)"}, nil
		},
		Run: func(p paths.Paths, out io.Writer) error {
			return structure.SetRuleAuto(p, id, auto)
		},
	}
}

// StructureRuleRemove is `ssh structure rules remove <id>`.
func StructureRuleRemove(id string) Change {
	return Change{
		Command: "ssh structure rules remove", Args: []string{id}, NoSnapshot: true,
		Effects: func(p paths.Paths) ([]string, error) {
			r, err := structure.FindRule(p, id)
			if err != nil {
				return nil, err
			}
			return []string{"removes purpose rule " + r.ID + "; keys already moved stay where they are"}, nil
		},
		Run: func(p paths.Paths, out io.Writer) error {
			return structure.RemoveRule(p, id)
		},
	}
}
