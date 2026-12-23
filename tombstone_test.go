package goplum_test

import (
	"encoding/json"
	"math"
	"path/filepath"
	"testing"
	"time"

	"chameth.com/goplum"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTombStone_Restore(t *testing.T) {
	tests := map[string]struct {
		age      time.Duration
		restored bool
	}{
		"recent":      {age: time.Minute, restored: true},
		"too old":     {age: time.Hour, restored: false},
		"from future": {age: -time.Hour, restored: false},
	}

	for name, tt := range tests {
		t.Run(
			name,
			func(t *testing.T) {
				saved := time.Now().Add(-tt.age)
				ts := goplum.TombStone{
					Time: saved,
					Checks: map[string]goplum.CheckTombStone{
						"site": {LastRun: saved, State: goplum.StateFailing},
					},
				}
				check := &goplum.ScheduledCheck{Name: "site", State: goplum.StateIndeterminate}

				err := ts.Restore(map[string]*goplum.ScheduledCheck{"site": check})

				if tt.restored {
					require.NoError(t, err)
					assert.Equal(t, goplum.StateFailing, check.State)
					assert.True(t, saved.Equal(check.LastRun))
				} else {
					require.Error(t, err)
					assert.Equal(t, goplum.StateIndeterminate, check.State)
					assert.True(t, check.LastRun.IsZero())
				}
			},
		)
	}
}

func TestTombStone_PreservesFacts(t *testing.T) {
	facts := map[goplum.Fact]any{
		"duration":  3 * time.Second,
		"int":       int64(math.MaxInt64),
		"whole":     float64(2),
		"fraction":  0.1,
		"infinite":  math.Inf(-1),
		"string":    "12",
		"lookalike": `{"type":"int","value":"1"}`,
	}
	check := &goplum.ScheduledCheck{Name: "site"}
	check.AddResult(&goplum.Result{State: goplum.StateGood, Time: time.Unix(100, 0)})
	check.AddResult(&goplum.Result{State: goplum.StateFailing, Time: time.Unix(200, 0), Detail: "slow", Facts: facts})

	path := filepath.Join(t.TempDir(), "tombstone")
	require.NoError(t, goplum.NewTombStone(map[string]*goplum.ScheduledCheck{"site": check}).Save(path))
	ts, err := goplum.LoadTombStone(path)
	require.NoError(t, err)
	restored := &goplum.ScheduledCheck{Name: "site"}
	require.NoError(t, ts.Restore(map[string]*goplum.ScheduledCheck{"site": restored}))

	require.NotNil(t, restored.History[0])
	assert.Equal(t, facts, restored.History[0].Facts)
	assert.Equal(t, goplum.StateFailing, restored.History[0].State)
	assert.Equal(t, "slow", restored.History[0].Detail)
	assert.True(t, restored.History[0].Time.Equal(time.Unix(200, 0)))
	require.NotNil(t, restored.History[1])
	assert.Equal(t, goplum.StateGood, restored.History[1].State)
	assert.Nil(t, restored.History[2])
}

func TestTombStone_PreservesNaNFacts(t *testing.T) {
	b, err := json.Marshal(goplum.ResultHistory{
		{
			Facts: map[goplum.Fact]any{"value": math.NaN()},
		},
	})
	require.NoError(t, err)

	var history goplum.ResultHistory
	require.NoError(t, json.Unmarshal(b, &history))

	require.IsType(t, float64(0), history[0].Facts["value"])
	assert.True(t, math.IsNaN(history[0].Facts["value"].(float64)))
}

func TestResultHistory_ReadsUntypedFacts(t *testing.T) {
	var history goplum.ResultHistory
	require.NoError(
		t,
		json.Unmarshal([]byte(`[{"state":"good","facts":{"time":212264,"load":0.5,"name":"a"}},null]`), &history),
	)

	assert.Equal(t, map[goplum.Fact]any{"time": int64(212264), "load": 0.5, "name": "a"}, history[0].Facts)
}
