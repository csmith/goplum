package goplum

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupAlertThrottling(t *testing.T) {
	t.Run(
		"NoLimit",
		func(t *testing.T) {
			group := &Group{
				Name:        "test",
				AlertLimit:  0, // No limit
				AlertWindow: time.Minute,
			}

			// Should always allow alerts when no limit set
			assert.True(t, group.canSendAlert())
			assert.False(t, group.recordAlert(time.Now()))
			assert.True(t, group.canSendAlert())
		},
	)

	t.Run(
		"SingleAlertLimit",
		func(t *testing.T) {
			group := &Group{
				Name:        "test",
				AlertLimit:  1,
				AlertWindow: time.Minute,
			}

			// First alert should be allowed and marked as last
			assert.True(t, group.canSendAlert())
			assert.True(t, group.recordAlert(time.Now()))

			// Second alert should be blocked
			assert.False(t, group.canSendAlert())
		},
	)

	t.Run(
		"MultipleAlertLimit",
		func(t *testing.T) {
			group := &Group{
				Name:        "test",
				AlertLimit:  3,
				AlertWindow: time.Minute,
			}

			// First two alerts should be normal
			for i := range 2 {
				assert.True(t, group.canSendAlert(), "alert %d", i+1)
				assert.False(t, group.recordAlert(time.Now()), "alert %d", i+1)
			}

			// Third alert should be last
			assert.True(t, group.canSendAlert())
			assert.True(t, group.recordAlert(time.Now()))

			// Fourth alert should be blocked
			assert.False(t, group.canSendAlert())
		},
	)

	t.Run(
		"CheckingDoesNotUseQuota",
		func(t *testing.T) {
			group := &Group{
				Name:        "test",
				AlertLimit:  1,
				AlertWindow: time.Minute,
			}

			for range 3 {
				assert.True(t, group.canSendAlert())
			}
			assert.True(t, group.recordAlert(time.Now()))
		},
	)

	t.Run(
		"AlertsExpireAfterWindow",
		func(t *testing.T) {
			group := &Group{
				Name:         "test",
				AlertLimit:   1,
				AlertWindow:  time.Minute,
				alertHistory: []time.Time{time.Now().Add(-2 * time.Minute)},
			}

			assert.True(t, group.canSendAlert())
			assert.True(t, group.recordAlert(time.Now()))
			assert.Len(t, group.alertHistory, 1)
		},
	)
}

func TestReserveAlert(t *testing.T) {
	newPlum := func() *Plum {
		p := NewPlum()
		p.Groups["ga"] = &Group{Name: "ga", AlertLimit: 3, AlertWindow: time.Hour}
		p.Groups["gb"] = &Group{Name: "gb", AlertLimit: 1, AlertWindow: time.Hour}
		return p
	}

	t.Run(
		"SuppressedAlertsDoNotUseOtherGroupsQuota",
		func(t *testing.T) {
			p := newPlum()
			p.Groups["gb"].recordAlert(time.Now())

			for range 10 {
				reservation, suppressor := p.reserveAlert([]string{"ga", "gb"})
				assert.Nil(t, reservation)
				assert.Equal(t, "gb", suppressor)
			}

			assert.Empty(t, p.Groups["ga"].alertHistory)
			reservation, _ := p.reserveAlert([]string{"ga"})
			require.NotNil(t, reservation)
			assert.Empty(t, reservation.warning)
		},
	)

	t.Run(
		"RecordsInEveryGroupWhenSent",
		func(t *testing.T) {
			p := newPlum()

			reservation, _ := p.reserveAlert([]string{"ga", "gb"})
			require.NotNil(t, reservation)
			assert.Equal(t, " [GROUP ALERT LIMIT REACHED: gb]", reservation.warning)
			assert.Len(t, p.Groups["ga"].alertHistory, 1)
			assert.Len(t, p.Groups["gb"].alertHistory, 1)
		},
	)

	t.Run(
		"DuplicateGroupUsesOneSlot",
		func(t *testing.T) {
			p := newPlum()

			reservation, _ := p.reserveAlert([]string{"ga", "ga"})
			require.NotNil(t, reservation)
			assert.Len(t, p.Groups["ga"].alertHistory, 1)
		},
	)

	t.Run(
		"ReleasesOnlyItsOwnSlots",
		func(t *testing.T) {
			synctest.Test(
				t,
				func(t *testing.T) {
					p := newPlum()
					start := time.Now()

					first, _ := p.reserveAlert([]string{"ga", "gb"})
					require.NotNil(t, first)
					time.Sleep(time.Minute)
					second, _ := p.reserveAlert([]string{"ga"})
					require.NotNil(t, second)

					first.release()
					assert.Equal(t, []time.Time{start.Add(time.Minute)}, p.Groups["ga"].alertHistory)
					assert.Empty(t, p.Groups["gb"].alertHistory)
				},
			)
		},
	)

	t.Run(
		"ReleasingExpiredSlotKeepsOthers",
		func(t *testing.T) {
			synctest.Test(
				t,
				func(t *testing.T) {
					p := newPlum()

					first, _ := p.reserveAlert([]string{"gb"})
					require.NotNil(t, first)
					time.Sleep(time.Hour)
					second, _ := p.reserveAlert([]string{"gb"})
					require.NotNil(t, second)

					first.release()
					assert.Len(t, p.Groups["gb"].alertHistory, 1)
				},
			)
		},
	)

	t.Run(
		"NoGroups",
		func(t *testing.T) {
			reservation, suppressor := newPlum().reserveAlert(nil)
			require.NotNil(t, reservation)
			assert.Empty(t, reservation.warning)
			assert.Empty(t, suppressor)
		},
	)
}
