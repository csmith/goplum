//go:build unix

package exec

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// endedContext ends with the given error when done is closed, so a deadline can pass at a known point in a test.
type endedContext struct {
	context.Context
	done chan struct{}
	err  error
}

func (c endedContext) Done() <-chan struct{} {
	return c.done
}

func (c endedContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func TestCommandCheck_KillsChildrenWhenInterrupted(t *testing.T) {
	tests := map[string]struct {
		err    error
		detail string
	}{
		"timed out": {context.DeadlineExceeded, "command timed out"},
		"cancelled": {context.Canceled, "command failed: "},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				dir := t.TempDir()
				ready, release := filepath.Join(dir, "ready"), filepath.Join(dir, "release")
				require.NoError(t, syscall.Mkfifo(ready, 0o600))
				require.NoError(t, syscall.Mkfifo(release, 0o600))

				// Opening a FIFO for reading and writing doesn't block, and closing it ends any child that's still reading.
				t.Cleanup(
					func() {
						if f, err := os.OpenFile(release, os.O_RDWR, 0); assert.NoError(t, err) {
							_ = f.Close()
						}
					},
				)

				ctx := endedContext{Context: t.Context(), done: make(chan struct{}), err: tt.err}
				finished := make(chan goplum.Result, 1)
				go func() {
					finished <- CommandCheck{
						Name:      "sh",
						Arguments: []string{"-c", `cat "$1" > "$0" & wait`, ready, release},
					}.Execute(ctx)
				}()

				// Opening this FIFO waits for the child to do the same, and reading it waits for the child to exit.
				started := make(chan struct{})
				exited := make(chan error, 1)
				go func() {
					f, err := os.Open(ready)
					close(started)
					if err == nil {
						_, err = io.ReadAll(f)
						_ = f.Close()
					}
					exited <- err
				}()

				receive(t, started, "child to start")
				close(ctx.done)
				require.NoError(t, receive(t, exited, "child to be killed"))
				result := receive(t, finished, "check to finish")
				assert.Equal(t, goplum.StateFailing, result.State)
				assert.Contains(t, result.Detail, tt.detail)
				assert.Empty(t, result.Facts)
			},
		)
	}
}

// receive only times out if something's broken, so that the test fails instead of hanging.
func receive[T any](t *testing.T, c <-chan T, waitingFor string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(3 * time.Second):
		require.FailNow(t, "timed out waiting for "+waitingFor)
		panic("unreachable")
	}
}
