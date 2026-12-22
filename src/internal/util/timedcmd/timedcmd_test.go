//go:build !windows

package timedcmd

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// ways runs a command through each method and returns its output.
var ways = map[string]func(*Cmd) (string, error){
	"Run": func(c *Cmd) (string, error) {
		var b bytes.Buffer
		c.Stdout = &b
		err := c.Run()
		return b.String(), err
	},
	"Output":         func(c *Cmd) (string, error) { b, err := c.Output(); return string(b), err },
	"CombinedOutput": func(c *Cmd) (string, error) { b, err := c.CombinedOutput(); return string(b), err },
}

func TestTheTimeLimitHoldsWhenAChildKeepsTheOutputOpen(t *testing.T) {
	for name, run := range ways {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err := run(Command(ctx, "sh", "-c", "sleep 12 & sleep 12"))
			if err == nil {
				t.Error("a program killed at its limit reported success")
			}
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("a 300ms limit returned after %s", d)
			}
		})
	}
}

func TestASuccessStaysOneWhenAChildLingers(t *testing.T) {
	for name, run := range ways {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			out, err := run(Command(context.Background(), "sh", "-c", "echo answer; sleep 12 & exit 0"))
			if err != nil || strings.TrimSpace(out) != "answer" {
				t.Errorf("got %q, %v; want %q and no error", out, err, "answer")
			}
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("waited %s for a child that outlived the program", d)
			}
		})
	}
}

func TestAFailureStaysOneWhenAChildLingers(t *testing.T) {
	for name, run := range ways {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := run(Command(context.Background(), "sh", "-c", "sleep 12 & exit 3"))
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 3 {
				t.Errorf("got %v, want exit status 3", err)
			}
		})
	}
}

// A child still writing when the wait ends would leave half an answer.
func TestWholeOutputRefusesOutputThatMayBeCutShort(t *testing.T) {
	t.Parallel()
	out, err := Command(context.Background(), "sh", "-c", "(printf par; sleep 12; printf tial) & exit 0").WholeOutput()
	if err == nil {
		t.Errorf("accepted %q while the output was still open", out)
	}
}
