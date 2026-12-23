package exec

import (
	"context"
	"testing"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
)

func TestCommandCheck_Facts(t *testing.T) {
	tests := map[string]struct {
		check CommandCheck
		state goplum.CheckState
		facts map[goplum.Fact]any
	}{
		"success": {
			check: CommandCheck{
				Name:      "sh",
				Arguments: []string{"-c", "exit 0"},
			},
			state: goplum.StateGood,
			facts: map[goplum.Fact]any{ExitCode: int64(0)},
		},
		"failure": {
			check: CommandCheck{
				Name:      "sh",
				Arguments: []string{"-c", "exit 3"},
			},
			state: goplum.StateFailing,
			facts: map[goplum.Fact]any{ExitCode: int64(3)},
		},
		"killed": {
			check: CommandCheck{
				Name:      "sh",
				Arguments: []string{"-c", "kill -9 $$"},
			},
			state: goplum.StateFailing,
		},
		"not started": {
			check: CommandCheck{Name: "/nonexistent/command"},
			state: goplum.StateFailing,
		},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				result := tt.check.Execute(context.Background())
				assert.Equal(t, tt.state, result.State, result.Detail)
				assert.Equal(t, tt.facts, result.Facts)
			},
		)
	}
}
