//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// attachPipe gives Chrome the DevTools pipe on Windows: two inheritable pipe handles named on the command line with
// --remote-debugging-io-pipes=<read>,<write> (Chrome adopts them as its pipe ends). It returns the launcher's ends.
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
	for _, f := range []*os.File{inR, outW} {
		if err := syscall.SetHandleInformation(syscall.Handle(f.Fd()), syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			return nil, nil, nil, err
		}
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles,
		syscall.Handle(inR.Fd()), syscall.Handle(outW.Fd()))
	cmd.Args = append(cmd.Args, "--remote-debugging-pipe",
		fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", inR.Fd(), outW.Fd()))
	return inW, outR, []*os.File{inR, outW}, nil
}
