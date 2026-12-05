//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

// tree is the load tool with every process it starts, so the ceiling can stop all of them: on
// Windows a job object. mvn.cmd starts java, and locust.exe starts python: killing the process
// that pxlrun started would leave those running.
type tree struct{ job syscall.Handle }

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
)

// JOBOBJECT_EXTENDED_LIMIT_INFORMATION, laid out as in winnt.h for 64-bit Windows.
type jobBasicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobExtendedLimit struct {
	Basic                                    jobBasicLimit
	IO                                       [6]uint64
	ProcessMemoryLimit, JobMemoryLimit       uintptr
	PeakProcessMemoryUsed, PeakJobMemoryUsed uintptr
}

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

// prepareTree changes nothing before the start on Windows: the console's Ctrl-C still reaches the
// tool directly.
func prepareTree(*exec.Cmd) {}

// newTree puts the started tool in a job object; the processes it starts from then on join the
// job. When pxlrun ends, Windows closes the job and stops what is left of the tool.
func newTree(cmd *exec.Cmd) (*tree, error) {
	h, _, err := procCreateJobObjectW.Call(0, 0)
	if h == 0 {
		return nil, err
	}
	job := syscall.Handle(h)
	var info jobExtendedLimit
	info.Basic.LimitFlags = jobObjectLimitKillOnJobClose
	if r, _, err := procSetInformationJobObject.Call(h, jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); r == 0 {
		syscall.CloseHandle(job)
		return nil, err
	}
	ph, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		syscall.CloseHandle(job)
		return nil, err
	}
	defer syscall.CloseHandle(ph)
	if r, _, err := procAssignProcessToJobObject.Call(h, uintptr(ph)); r == 0 {
		syscall.CloseHandle(job)
		return nil, err
	}
	return &tree{job: job}, nil
}

// kill stops every process of the job at once.
func (t *tree) kill() error {
	if r, _, err := procTerminateJobObject.Call(uintptr(t.job), 1); r == 0 {
		return err
	}
	return nil
}

// interrupt does nothing on Windows: the console's Ctrl-C reaches the tool itself.
func (t *tree) interrupt() {}

func (t *tree) close() { syscall.CloseHandle(t.job) }
