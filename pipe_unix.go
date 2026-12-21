//go:build !windows

package main

import (
	"os"
	"os/exec"
)

// attachPipe gives Chrome the DevTools pipe it expects with --remote-debugging-pipe: it reads commands on fd 3 and
// writes replies on fd 4. It returns the launcher's ends.
func attachPipe(cmd *exec.Cmd) (toChrome, fromChrome *os.File, childEnds []*os.File, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, nil, nil, err
	}
	cmd.ExtraFiles = []*os.File{inR, outW} // fd 3, fd 4
	cmd.Args = append(cmd.Args, "--remote-debugging-pipe")
	return inW, outR, []*os.File{inR, outW}, nil
}
