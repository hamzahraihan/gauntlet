//go:build windows

package proc

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// newShell builds cmd.exe with an explicit raw command line. Passing the
// command as an argv element would make os/exec escape its quotes the way C
// runtimes expect, which cmd.exe does not, so a template containing a quoted
// path such as "{{prompt_file}}" would fail to start.
//
// The command is wrapped in one extra pair of quotes and run with /s: without
// that, cmd.exe mangles a command whose first token is quoted but which also
// carries later quoted arguments, e.g. `"agent.exe" -flag=1 "prompt path"`.
func newShell(ctx context.Context, command string) *exec.Cmd {
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	cmd := exec.CommandContext(ctx, comspec, "/s", "/c", `"`+command+`"`)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + comspec + `" /s /c "` + command + `"`}
	return cmd
}

func prepare(cmd *exec.Cmd) {}

// killTree kills the shell and everything it started. Killing only cmd.exe
// would leave a test binary or an agent's child process running with the
// trial's checkout still open.
func killTree(pid int) {
	killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	_ = killer.Run()
}

// A Job Object is the only Windows mechanism that still reaches descendants
// after the direct child exited: taskkill /T needs a live parent pid, and a
// grandchild whose parent already exited is no longer in that tree. The job is
// inherited by every descendant, so terminating it reaps them all.
const (
	jobObjectBasicAccountingInformationClass = 1
	jobObjectExtendedLimitInformationClass   = 9
	jobObjectLimitKillOnJobClose             = 0x2000
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	createJobObject           = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject   = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject  = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject        = kernel32.NewProc("TerminateJobObject")
	queryInformationJobObject = kernel32.NewProc("QueryInformationJobObject")
)

// The structs mirror the Win32 layouts (see golang.org/x/sys/windows, which is
// not a direct dependency of this module).

type jobObjectBasicLimitInformation struct {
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

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IOInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type jobObjectBasicAccountingInformation struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// newJob creates a job that kills whatever is still in it when the handle
// closes, so a missed path cannot leave descendants behind.
func newJob() syscall.Handle {
	h, _, _ := createJobObject.Call(0, 0)
	if h == 0 {
		return 0
	}
	job := syscall.Handle(h)
	var info jobObjectExtendedLimitInformation
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	r, _, _ := setInformationJobObject.Call(uintptr(job), jobObjectExtendedLimitInformationClass, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		_ = syscall.CloseHandle(job)
		return 0
	}
	return job
}

// reapGuard holds the job the shell and its descendants belong to.
type reapGuard struct {
	job      syscall.Handle
	pid      int
	assigned bool
}

func newReapGuard() *reapGuard { return &reapGuard{job: newJob()} }

func (g *reapGuard) attach(p *os.Process) {
	if p == nil {
		return
	}
	g.pid = p.Pid
	if g.job == 0 {
		return
	}
	// WithHandle keeps the process handle valid for the callback; after it
	// returns, job membership (not the handle) keeps the descendants tracked.
	err := p.WithHandle(func(handle uintptr) {
		r, _, _ := assignProcessToJobObject.Call(uintptr(g.job), handle)
		g.assigned = r != 0
	})
	if err != nil {
		g.assigned = false
	}
}

func (g *reapGuard) reap() {
	if g.assigned {
		_, _, _ = terminateJobObject.Call(uintptr(g.job), 0)
		waitJobEmpty(g.job)
		return
	}
	// The job could not be set up: fall back to the tree kill. It needs a live
	// parent pid, so it is best effort once the shell has exited.
	if g.pid > 0 {
		killTree(g.pid)
	}
}

func (g *reapGuard) close() {
	if g.job != 0 {
		_ = syscall.CloseHandle(g.job)
		g.job = 0
	}
}

// waitJobEmpty waits until the job has no active process, so Run returns only
// after the descendants are really gone rather than merely signalled.
func waitJobEmpty(job syscall.Handle) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		var info jobObjectBasicAccountingInformation
		r, _, _ := queryInformationJobObject.Call(uintptr(job), jobObjectBasicAccountingInformationClass, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
		if r == 0 || info.ActiveProcesses == 0 || time.Now().After(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
