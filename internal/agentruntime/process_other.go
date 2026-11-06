//go:build !unix

package agentruntime

import "os/exec"

func configureProcess(cmd *exec.Cmd) {}
