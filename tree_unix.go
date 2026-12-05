//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"syscall"
)

// tree is the load tool with every process it starts, so the ceiling can stop all of them: on
// macOS and Linux a process group of its own.
type tree struct{ pgid int }

// prepareTree runs the tool in a process group of its own. The terminal's Ctrl-C then reaches
// pxlrun only, which passes it on (interrupt). The tool gets no terminal input: a process group
// in the background that reads the terminal would be stopped.
func prepareTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = nil
}

func newTree(cmd *exec.Cmd) (*tree, error) { return &tree{pgid: cmd.Process.Pid}, nil }

// kill stops every process of the tree at once.
func (t *tree) kill() error {
	if err := syscall.Kill(-t.pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// interrupt passes a Ctrl-C on to the tool.
func (t *tree) interrupt() { _ = syscall.Kill(-t.pgid, syscall.SIGINT) }

func (t *tree) close() {}
