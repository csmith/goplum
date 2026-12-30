//go:build linux || darwin || freebsd

package disk

import (
	"context"
	"errors"
	"math"

	"chameth.com/goplum"
	"golang.org/x/sys/unix"
)

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	return nil
}

func (p Plugin) Check(kind string) goplum.Check {
	switch kind {
	case "space":
		return Check{}
	case "inodes":
		return Check{inodes: true}
	default:
		return nil
	}
}

// AvailablePercent is the percentage of space or inodes available on the filesystem, as a float64.
const AvailablePercent goplum.Fact = "chameth.com/goplum/plugins/disk#available_percent"

type Check struct {
	Path           string
	AtLeastPercent float64 `config:"at_least_percent"`

	inodes bool
}

func (c Check) Validate() error {
	if c.Path == "" {
		return errors.New("missing required argument: path")
	}
	if math.IsNaN(c.AtLeastPercent) || c.AtLeastPercent <= 0 || c.AtLeastPercent > 100 {
		return errors.New("at_least_percent must be greater than 0 and at most 100")
	}
	return nil
}

func (c Check) Execute(ctx context.Context) goplum.Result {
	if err := ctx.Err(); err != nil {
		return goplum.FailingResult("unable to check %s: %v", c.Path, err)
	}
	var stats unix.Statfs_t
	if err := unix.Statfs(c.Path, &stats); err != nil {
		return goplum.FailingResult("unable to check %s: %v", c.Path, err)
	}
	// Statfs can't be interrupted by the context. Discard a late reading.
	if err := ctx.Err(); err != nil {
		return goplum.FailingResult("unable to check %s: %v", c.Path, err)
	}
	return c.evaluate(stats)
}

func (c Check) evaluate(stats unix.Statfs_t) goplum.Result {
	// Bavail excludes blocks reserved for privileged users, unlike Bfree.
	resource := "space"
	available, total := float64(stats.Bavail), float64(stats.Blocks)
	if c.inodes {
		resource = "inodes"
		available, total = float64(stats.Ffree), float64(stats.Files)
	}
	if total == 0 || available > total {
		return goplum.FailingResult("unable to determine available %s on %s", resource, c.Path)
	}

	// FreeBSD can report a negative count when reserved space is in use.
	percent := 100 * max(available, 0) / total
	result := goplum.GoodResult()
	if percent < c.AtLeastPercent {
		result = goplum.FailingResult(
			"Only %g%% of %s available on %s (must be at least %g%%)",
			percent, resource, c.Path, c.AtLeastPercent,
		)
	}
	result.Facts = map[goplum.Fact]any{AvailablePercent: percent}
	return result
}
