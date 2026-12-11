//go:build windows

package benchmark

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var memoryInfo = syscall.NewLazyDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

func machineEnvironment(path string) (Environment, error) {
	var mem struct {
		Length, Load                                                                         uint32
		Total, Available, PageTotal, PageAvailable, VirtualTotal, VirtualAvailable, Extended uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	ok, _, _ := kernel.NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&mem)))
	if ok == 0 {
		return Environment{}, errors.New("cannot inspect available physical memory")
	}
	var free, total, totalFree uint64
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return Environment{}, err
	}
	ok, _, _ = kernel.NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&totalFree)))
	if ok == 0 {
		return Environment{}, errors.New("cannot inspect temporary-drive free space")
	}
	cpu := "unavailable"
	var key syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, syscall.StringToUTF16Ptr(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`), 0, syscall.KEY_READ, &key) == nil {
		var data [512]uint16
		size := uint32(unsafe.Sizeof(data))
		if syscall.RegQueryValueEx(key, syscall.StringToUTF16Ptr("ProcessorNameString"), nil, nil, (*byte)(unsafe.Pointer(&data[0])), &size) == nil {
			cpu = syscall.UTF16ToString(data[:])
		}
		_ = syscall.RegCloseKey(key)
	}
	var version struct {
		Size, Major, Minor, Build, Platform uint32
		ServicePack                         [128]uint16
	}
	version.Size = uint32(unsafe.Sizeof(version))
	osVersion := "unavailable"
	status, _, _ := syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion").Call(uintptr(unsafe.Pointer(&version)))
	if status == 0 {
		osVersion = fmt.Sprintf("%d.%d.%d", version.Major, version.Minor, version.Build)
	}
	return Environment{OS: runtime.GOOS, Architecture: runtime.GOARCH, OSVersion: osVersion, CPUModel: cpu, LogicalCPUs: runtime.NumCPU(), TotalMemoryBytes: mem.Total, AvailableMemoryBytes: mem.Available, FreeDiskBytes: free}, nil
}

func sampleProcess(pid int) (ResourceSample, error) {
	h, err := syscall.OpenProcess(0x0400|0x0010, false, uint32(pid))
	if err != nil {
		return ResourceSample{}, errors.New("owned process resource query failed")
	}
	defer syscall.CloseHandle(h)
	var creation, exit, kernelTime, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &creation, &exit, &kernelTime, &user); err != nil {
		return ResourceSample{}, errors.New("owned process CPU query failed")
	}
	var mem struct {
		Size, PageFaults                                                                uint32
		Peak, Working, PagedPeak, Paged, NonpagedPeak, Nonpaged, Pagefile, PagefilePeak uintptr
	}
	mem.Size = uint32(unsafe.Sizeof(mem))
	ok, _, _ := memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mem)), uintptr(mem.Size))
	if ok == 0 {
		return ResourceSample{}, errors.New("owned process memory query failed")
	}
	cpu := func(t syscall.Filetime) float64 {
		return float64(uint64(t.HighDateTime)<<32|uint64(t.LowDateTime)) / 1e7
	}
	return ResourceSample{PID: pid, CPUSeconds: cpu(kernelTime) + cpu(user), WorkingSetBytes: uint64(mem.Working), OSPeakWorkingSetBytes: uint64(mem.Peak)}, nil
}

// A per-invocation Windows job closes only harness children if the parent exits.
// Nested jobs are supported by the targeted Windows 11 environment. Fail closed
// if assignment is unavailable; never kill by executable name or recycled PID.
type processGroup struct{ handle syscall.Handle }

func newProcessGroup() (*processGroup, error) {
	h, _, _ := kernel.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		return nil, errors.New("cannot create owned-process job")
	}
	var limits struct {
		Basic struct {
			ProcessTime, JobTime   int64
			Flags                  uint32
			MinWorking, MaxWorking uintptr
			Active                 uint32
			Affinity               uintptr
			Priority, Scheduling   uint32
		}
		IO                                                         [6]uint64
		ProcessMemory, JobMemory, PeakProcessMemory, PeakJobMemory uintptr
	}
	limits.Basic.Flags = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	ok, _, _ := kernel.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return nil, errors.New("cannot configure owned-process job")
	}
	return &processGroup{syscall.Handle(h)}, nil
}

func configureChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200}
}
func (g *processGroup) attach(p *os.Process) error {
	h, err := syscall.OpenProcess(0x0100|0x0001, false, uint32(p.Pid))
	if err != nil {
		return errors.New("cannot acquire owned child handle")
	}
	defer syscall.CloseHandle(h)
	ok, _, _ := kernel.NewProc("AssignProcessToJobObject").Call(uintptr(g.handle), uintptr(h))
	if ok == 0 {
		return errors.New("cannot assign child to cleanup job")
	}
	return nil
}
func (g *processGroup) close() { _ = syscall.CloseHandle(g.handle) }
func interruptChild(p *os.Process) {
	_, _, _ = kernel.NewProc("GenerateConsoleCtrlEvent").Call(1, uintptr(p.Pid))
}

func exclusiveRun() (func(), error) {
	name, _ := syscall.UTF16PtrFromString(`Local\CloudForgeBenchmark`)
	h, _, err := kernel.NewProc("CreateMutexW").Call(0, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 || err == syscall.Errno(183) {
		if h != 0 {
			_ = syscall.CloseHandle(syscall.Handle(h))
		}
		return nil, errors.New("another benchmark invocation owns the namespace")
	}
	return func() { _ = syscall.CloseHandle(syscall.Handle(h)) }, nil
}

func executionBusy() error {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return errors.New("cannot verify idle Go tooling")
	}
	defer syscall.CloseHandle(h)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = syscall.Process32First(h, &entry); err == nil; err = syscall.Process32Next(h, &entry) {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if (name == "go.exe" && int(entry.ProcessID) != os.Getppid()) || name == "api.exe" || name == "worker.exe" || name == "dispatcher.exe" || strings.HasSuffix(name, ".test.exe") {
			return errors.New("stop development Go processes and test/build commands before benchmarking; nothing was stopped automatically")
		}
	}
	if err != syscall.ERROR_NO_MORE_FILES {
		return errors.New("process inventory could not be verified")
	}
	return nil
}

func listenerTableOwns(data []byte, ipv6 bool, pid, port int) bool {
	row, portOffset, pidOffset := 24, 8, 20
	if ipv6 {
		row, portOffset, pidOffset = 56, 20, 52
	}
	if len(data) < 4 {
		return false
	}
	count := int(binary.LittleEndian.Uint32(data[:4]))
	if count > (len(data)-4)/row {
		return false
	}
	found := false
	for i := 0; i < count; i++ {
		r := data[4+i*row : 4+(i+1)*row]
		if int(binary.BigEndian.Uint16(r[portOffset:portOffset+2])) == port {
			if int(binary.LittleEndian.Uint32(r[pidOffset:pidOffset+4])) != pid {
				return false
			}
			found = true
		}
	}
	return found
}

func ownsListener(pid, port int) bool {
	proc := syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	for _, family := range []uintptr{2, 23} {
		var size uint32
		_, _, _ = proc.Call(0, uintptr(unsafe.Pointer(&size)), 1, family, 3, 0)
		if size < 4 || size > 1<<20 {
			continue
		}
		data := make([]byte, size)
		status, _, _ := proc.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)), 1, family, 3, 0)
		if status == 0 && listenerTableOwns(data, family == 23, pid, port) {
			return true
		}
	}
	return false
}
