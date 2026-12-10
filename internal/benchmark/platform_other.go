//go:build !windows

package benchmark

import (
	"errors"
	"os"
	"os/exec"
)

func machineEnvironment(string) (Environment, error) {
	return Environment{}, errors.New("benchmark execution currently requires Windows resource probes")
}
func sampleProcess(int) (ResourceSample, error) {
	return ResourceSample{}, errors.New("Windows resource probes required")
}

type processGroup struct{}

func newProcessGroup() (*processGroup, error) {
	return nil, errors.New("Windows process ownership required")
}
func configureChild(*exec.Cmd) {}
func (*processGroup) attach(*os.Process) error {
	return errors.New("Windows process ownership required")
}
func (*processGroup) close()        {}
func interruptChild(*os.Process)    {}
func exclusiveRun() (func(), error) { return nil, errors.New("Windows required") }
func executionBusy() error          { return errors.New("Windows required") }
func ownsListener(int, int) bool    { return false }
