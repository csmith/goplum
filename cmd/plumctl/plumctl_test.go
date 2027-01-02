package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runMainEnv makes the test binary behave as plumctl, so that its output and exit status can be tested.
const runMainEnv = "PLUMCTL_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestMain_Output(t *testing.T) {
	tests := map[string]struct {
		args   []string
		failed bool
		stdout string
		stderr string
		usage  bool
	}{
		"missing config": {
			[]string{"checks"},
			true,
			"",
			"Error: unable to load config: ",
			false,
		},
		"invalid argument": {
			[]string{"init", "no-port"},
			true,
			"",
			"Error: invalid host: ",
			false,
		},
		"missing argument": {
			[]string{"suspend"},
			true,
			"",
			"Error: accepts 1 arg(s), received 0",
			true,
		},
		"help": {
			[]string{"checks", "--help"},
			false,
			"Usage:",
			"",
			false,
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				var stdout, stderr strings.Builder
				cmd := exec.CommandContext(t.Context(), os.Args[0], tt.args...)
				cmd.Env = append(os.Environ(), runMainEnv+"=1", "XDG_CONFIG_HOME="+t.TempDir())
				cmd.Stdout, cmd.Stderr = &stdout, &stderr

				err := cmd.Run()
				if tt.failed {
					var exitErr *exec.ExitError
					require.ErrorAs(t, err, &exitErr)
					assert.Equal(t, 1, exitErr.ExitCode())
					assert.Empty(t, stdout.String())
					assert.Equal(t, 1, strings.Count(stderr.String(), "Error"), stderr.String())
				} else {
					require.NoError(t, err)
					assert.Empty(t, stderr.String())
				}

				assert.Contains(t, stdout.String(), tt.stdout)
				assert.Contains(t, stderr.String(), tt.stderr)
				assert.Equal(t, tt.usage, strings.Contains(stderr.String(), "Usage:"))
			},
		)
	}
}
