//go:build !nodisk && (linux || darwin || freebsd)

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"chameth.com/goplum"
	"chameth.com/goplum/plugins/disk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiskSpaceCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data")
	config := fmt.Sprintf(`check disk.space "data" {
  path = %q
  at_least_percent = 0.1
  alerts = ["-"]
}`, path)
	file := filepath.Join(dir, "goplum.conf")
	require.NoError(t, os.WriteFile(file, []byte(config), 0600))

	plum := goplum.NewPlum()
	plum.RegisterPlugins(plugins)
	require.NoError(t, plum.ReadConfig(file))

	check := plum.Checks["data"].Check
	missing := check.Execute(t.Context())
	assert.Equal(t, goplum.StateFailing, missing.State)
	assert.Contains(t, missing.Detail, path)
	assert.Empty(t, missing.Facts)

	require.NoError(t, os.Mkdir(path, 0700))
	result := check.Execute(t.Context())
	percent, ok := result.Facts[disk.AvailablePercent].(float64)
	require.True(t, ok, result.Detail)
	assert.GreaterOrEqual(t, percent, 0.0)
	assert.LessOrEqual(t, percent, 100.0)
	if percent >= 0.1 {
		assert.Equal(t, goplum.StateGood, result.State)
	} else {
		assert.Equal(t, goplum.StateFailing, result.State)
	}
}
