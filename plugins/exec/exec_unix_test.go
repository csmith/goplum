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

func TestCommandCheck_KillsChildrenWhenCancelled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	require.NoError(t, syscall.Mkfifo(path, 0o600))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan goplum.Result, 1)
	go func() {
		finished <- CommandCheck{
			Name:      "sh",
			Arguments: []string{"-c", `sleep 20 > "$0" & wait`, path},
		}.Execute(ctx)
	}()

	// Opening the FIFO waits for the child to do the same, and reading it then waits for the child to exit.
	fifo, err := os.Open(path)
	require.NoError(t, err)
	defer fifo.Close()

	start := time.Now()
	cancel()
	_, err = io.ReadAll(fifo)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 10*time.Second, "child process wasn't killed")
	assert.Equal(t, goplum.StateFailing, (<-finished).State)
}

func TestCommandCheck_SaysWhenCommandTimedOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	result := CommandCheck{
		Name:      "sleep",
		Arguments: []string{"20"},
	}.Execute(ctx)
	assert.Equal(t, goplum.StateFailing, result.State)
	assert.Equal(t, "command timed out", result.Detail)
	assert.Empty(t, result.Facts)
}
