//go:build !unix

package exec

import "os/exec"

func killChildrenOnCancel(*exec.Cmd) {}
