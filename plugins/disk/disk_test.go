//go:build linux || darwin || freebsd

package disk

import (
	"math"
	"testing"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestCheck_Validate(t *testing.T) {
	assert.ErrorContains(t, Check{AtLeastPercent: 10}.Validate(), "path")
	for _, value := range []float64{-1, 0, 100.1, math.NaN()} {
		assert.ErrorContains(t, Check{Path: "/", AtLeastPercent: value}.Validate(), "at_least_percent")
	}
	assert.NoError(t, Check{Path: "/", AtLeastPercent: 0.1}.Validate())
	assert.NoError(t, Check{Path: "/", AtLeastPercent: 100}.Validate())
}

func TestCheck_AvailablePercent(t *testing.T) {
	// Some free blocks are reserved for privileged users.
	stats := unix.Statfs_t{Blocks: 1000, Bfree: 150, Bavail: 125, Files: 100, Ffree: 3}
	tests := []struct {
		kind      string
		threshold float64
		percent   float64
		state     goplum.CheckState
	}{
		{"space", 12, 12.5, goplum.StateGood},
		{"space", 12.5, 12.5, goplum.StateGood},
		{"space", 12.51, 12.5, goplum.StateFailing},
		{"inodes", 3, 3, goplum.StateGood},
		{"inodes", 4, 3, goplum.StateFailing},
	}
	for _, tt := range tests {
		check := Plugin{}.Check(tt.kind).(Check)
		check.Path = "/data"
		check.AtLeastPercent = tt.threshold
		result := check.evaluate(stats)
		assert.Equal(t, tt.state, result.State, result.Detail)
		assert.Equal(t, tt.percent, result.Facts[AvailablePercent])
		if tt.state == goplum.StateFailing {
			assert.Contains(t, result.Detail, check.Path)
			assert.Contains(t, result.Detail, "%")
		}
	}
}

func TestCheck_DetailDoesNotRoundUpToThreshold(t *testing.T) {
	check := Check{Path: "/data", AtLeastPercent: 10}
	result := check.evaluate(unix.Statfs_t{Blocks: 100000, Bavail: 9999})
	require.Equal(t, goplum.StateFailing, result.State)
	assert.Contains(t, result.Detail, "9.999%")
}

func TestCheck_FullAndUnknownSize(t *testing.T) {
	check := Check{Path: "/", AtLeastPercent: 5}
	full := check.evaluate(unix.Statfs_t{Blocks: 100})
	assert.Equal(t, goplum.StateFailing, full.State)
	assert.Equal(t, 0.0, full.Facts[AvailablePercent])

	invalid := check.evaluate(unix.Statfs_t{Blocks: 100, Bavail: 101})
	assert.Equal(t, goplum.StateFailing, invalid.State)
	assert.Empty(t, invalid.Facts)

	for _, kind := range []string{"space", "inodes"} {
		check := Plugin{}.Check(kind).(Check)
		check.Path = "/data"
		check.AtLeastPercent = 5
		result := check.evaluate(unix.Statfs_t{})
		require.Equal(t, goplum.StateFailing, result.State)
		assert.Empty(t, result.Facts)
	}
}
