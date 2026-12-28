package index

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os/exec"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/proc"
)

// Runner abstracts command execution so backends can be tested without shelling
// out to real binaries. Inject ExecRunner{} for production use.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (stdout []byte, err error)
}

// ExecRunner is the production Runner that shells out via exec.CommandContext.
// stdout is captured and returned; stderr is discarded (index tools write
// diagnostic output to stderr and meaningful results to stdout).
type ExecRunner struct{}

// Run executes name with the given args and returns its stdout.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	proc.Hide(cmd)
	return cmd.Output()
}

// RunCapped executes name with the given args and returns at most maxRecords
// sep-terminated records of its stdout. Once that many records have been read
// the process is killed, so a tool with no result-limit flag (mdfind) cannot
// stream an unbounded result set. Hitting the cap is not an error.
func (ExecRunner) RunCapped(ctx context.Context, maxRecords int, sep byte, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	proc.Hide(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	rd := bufio.NewReader(stdout)
	capped := false
	for n := 0; n < maxRecords; {
		rec, rerr := rd.ReadBytes(sep)
		buf.Write(rec)
		if rerr != nil {
			if rerr != io.EOF {
				cancel()
				cmd.Wait() //nolint:errcheck
				return nil, rerr
			}
			break
		}
		n++
		capped = n == maxRecords
	}
	if capped {
		// Enough records: stop the tool. Its exit status is then "killed",
		// which is expected and not reported.
		cancel()
		cmd.Wait() //nolint:errcheck
		return buf.Bytes(), nil
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// LookPath reports whether name is resolvable on PATH and returns the full
// binary path. It wraps exec.LookPath so callers do not import os/exec.
func LookPath(name string) (string, bool) {
	path, err := exec.LookPath(name)
	return path, err == nil
}
