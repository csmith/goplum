package exec

import (
	"context"
	"errors"
	"os/exec"

	"chameth.com/goplum"
)

type Plugin struct{}

func (p Plugin) Alert(kind string) goplum.Alert {
	return nil
}

func (p Plugin) Check(kind string) goplum.Check {
	switch kind {
	case "command":
		return CommandCheck{}
	default:
		return nil
	}
}

// ExitCode is the status the command exited with, as an int64. It's absent if the command didn't start, or was killed
// by a signal.
const ExitCode goplum.Fact = "chameth.com/goplum/plugins/exec#exit_code"

type CommandCheck struct {
	Name      string
	Arguments []string `redact:"true"`
}

func (c CommandCheck) Execute(ctx context.Context) goplum.Result {
	cmd := exec.CommandContext(ctx, c.Name, c.Arguments...)
	killChildrenOnCancel(cmd)
	err := cmd.Run()

	exited := cmd.ProcessState != nil && cmd.ProcessState.Exited()
	result := goplum.GoodResult()
	if cmd.ProcessState != nil && !exited && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result = goplum.FailingResult("command timed out")
	} else if err != nil {
		result = goplum.FailingResult("command failed: %v", err)
	}
	if exited {
		result.Facts = map[goplum.Fact]any{ExitCode: int64(cmd.ProcessState.ExitCode())}
	}
	return result
}

func (c CommandCheck) Validate() error {
	if len(c.Name) == 0 {
		return errors.New("missing required argument: name")
	}
	return nil
}
