// Package timedcmd runs a program whose time limit holds.
//
// A context kills only the program itself. A child of it (an ssh master, a
// credential helper, a daemon) can hold the output open, and os/exec then waits
// on the pipe for as long as that child lives, limit or no limit. A Cmd stops
// waiting shortly after the program is gone.
//
// authama makes every command that has a context here; a test in this package
// fails on an exec.CommandContext anywhere else.
package timedcmd

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

// Delay is how long after the program is gone its output may stay open.
const Delay = 2 * time.Second

// Cmd is an exec.Cmd for which a program that exited 0 is a success even when a
// child it left behind still held the output open (exec.ErrWaitDelay).
type Cmd struct{ *exec.Cmd }

// Command is exec.CommandContext with the time limit held.
func Command(ctx context.Context, name string, args ...string) *Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = Delay
	return &Cmd{cmd}
}

func settle(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

// Run is exec.Cmd.Run.
func (c *Cmd) Run() error { return settle(c.Cmd.Run()) }

// Output is exec.Cmd.Output. A child still writing when the wait ends has its
// output cut short; where that would matter, use WholeOutput.
func (c *Cmd) Output() ([]byte, error) {
	out, err := c.Cmd.Output()
	return out, settle(err)
}

// CombinedOutput is exec.Cmd.CombinedOutput.
func (c *Cmd) CombinedOutput() ([]byte, error) {
	out, err := c.Cmd.CombinedOutput()
	return out, settle(err)
}

// WholeOutput is Output for an answer that must not be cut short, such as a
// secret: output still open when the wait ends is an error.
func (c *Cmd) WholeOutput() ([]byte, error) { return c.Cmd.Output() }
