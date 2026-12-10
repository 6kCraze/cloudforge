//go:build windows

package benchmark

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestListenerOwnershipTableParsing(t *testing.T) {
	for _, ipv6 := range []bool{false, true} {
		row, portOffset, pidOffset := 24, 8, 20
		if ipv6 {
			row, portOffset, pidOffset = 56, 20, 52
		}
		b := make([]byte, 4+row)
		binary.LittleEndian.PutUint32(b, 1)
		binary.BigEndian.PutUint16(b[4+portOffset:], 18080)
		binary.LittleEndian.PutUint32(b[4+pidOffset:], 42)
		if !listenerTableOwns(b, ipv6, 42, 18080) || listenerTableOwns(b, ipv6, 43, 18080) || listenerTableOwns(b, ipv6, 42, 8080) {
			t.Fatal("listener attributed to wrong process/port")
		}
		if listenerTableOwns(b[:len(b)-1], ipv6, 42, 18080) {
			t.Fatal("truncated table accepted")
		}
	}
}

// Read-only Windows API probe. Uses this test process, not a benchmark worker.
func TestWindowsNativeReadOnlyProbes(t *testing.T) {
	env, err := machineEnvironment(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if env.TotalMemoryBytes == 0 || env.FreeDiskBytes == 0 || env.AvailableMemoryBytes > env.TotalMemoryBytes {
		t.Fatal("invalid native machine observation")
	}
	sample, err := sampleProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if sample.PID != os.Getpid() || sample.WorkingSetBytes == 0 || sample.OSPeakWorkingSetBytes < sample.WorkingSetBytes {
		t.Fatal("invalid native process observation")
	}
	g, err := newProcessGroup()
	if err != nil {
		t.Fatal(err)
	}
	g.close() // Empty job only; no child is launched.
}
