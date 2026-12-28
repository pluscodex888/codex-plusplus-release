//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Internal only. No main flag, model tool, capability or browser executable
// discovery calls this primitive. It provides pipe/process ownership, NOT
// network or filesystem isolation; that separate preflight remains required.
type teamRuntimePipeLaunch struct {
	Executable, Directory string
	Environment           []string
	Limits                teamRuntimePipeLimits
	Arguments             func(childRead, childWrite uint32) ([]string, error)
	Isolation             teamRuntimeProcessIsolation
	// Native-owned, noninteractive desktop only. Nil preserves existing callers.
	// This is not a tool argument or arbitrary STARTUPINFO string override.
	PrivateDesktop *teamRuntimePrivateDesktop
	// Internal fixed runners may use the same two private pipe handles as
	// stdin/stdout. Defaults false: Chrome's explicit HANDLE protocol is unchanged.
	// No additional ambient standard handles become inheritable.
	StandardIO bool
	// Optional caller-owned, newly created diagnostic file. Only a duplicated
	// write handle is inherited; this never replaces the private CDP endpoints.
	Diagnostic *os.File
}

type teamRuntimePrivateDesktop struct {
	station, desktop         windows.Handle
	stationName, desktopName string
	threadID                 uint32
}

func teamRuntimeUserObjectName(handle windows.Handle) (string, error) {
	if handle == 0 {
		return "", errors.New("missing private desktop object")
	}
	var name [256]uint16
	var needed uint32
	ok, _, err := windows.NewLazySystemDLL("user32.dll").NewProc("GetUserObjectInformationW").Call(uintptr(handle), 2,
		uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return "", err
	}
	if needed < 2 || needed > uint32(len(name)*2) || needed%2 != 0 {
		return "", errors.New("private desktop object name size")
	}
	return windows.UTF16ToString(name[:needed/2]), nil
}

// The fixed native owner creates these objects with CREATE_ONLY and holds them
// until the child Job is empty. Names come from the real handles, never a page.
func newTeamRuntimePrivateDesktop(station, desktop windows.Handle) (*teamRuntimePrivateDesktop, error) {
	b := &teamRuntimePrivateDesktop{station: station, desktop: desktop, threadID: windows.GetCurrentThreadId()}
	var err error
	if b.stationName, err = teamRuntimeUserObjectName(station); err != nil {
		return nil, err
	}
	if b.desktopName, err = teamRuntimeUserObjectName(desktop); err != nil {
		return nil, err
	}
	if _, err = b.startupName(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *teamRuntimePrivateDesktop) startupName() (*uint16, error) {
	if b == nil || b.threadID != windows.GetCurrentThreadId() || !strings.HasPrefix(b.stationName, "TeamRuntimePrivate_") ||
		len(b.stationName) < 24 || len(b.stationName) > 128 || b.desktopName != "Private" {
		return nil, errors.New("private desktop binding rejected")
	}
	for _, c := range b.stationName {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return nil, errors.New("private desktop object name rejected")
		}
	}
	u := windows.NewLazySystemDLL("user32.dll")
	currentStation, _, _ := u.NewProc("GetProcessWindowStation").Call()
	currentDesktop, _, _ := u.NewProc("GetThreadDesktop").Call(uintptr(b.threadID))
	for _, object := range []struct {
		handle windows.Handle
		want   string
	}{{b.station, b.stationName}, {b.desktop, b.desktopName}, {windows.Handle(currentStation), b.stationName}, {windows.Handle(currentDesktop), b.desktopName}} {
		name, err := teamRuntimeUserObjectName(object.handle)
		if err != nil {
			return nil, err
		}
		if name != object.want {
			return nil, errors.New("private desktop object binding changed")
		}
	}
	return windows.UTF16PtrFromString(b.stationName + "\\" + b.desktopName)
}

type teamRuntimePipeExit struct {
	PID, ExitCode   uint32
	Terminated      bool
	ActiveProcesses uint32
}

type teamRuntimePipeProcess struct {
	*teamRuntimePipeCodec
	reader, writer *os.File
	process, job   windows.Handle
	pid            uint32
	stop           chan struct{}
	done           chan struct{}
	stopOnce       sync.Once
	closeOnce      sync.Once
	inputCloseOnce sync.Once
	inputCloseErr  error
	exit           teamRuntimePipeExit
	exitErr        error
	networkFence   teamRuntimeOwnedNetworkFence
}

// Trusted native assembly only. A new profile must implement token identity
// checks and its own exact kernel fence; callers cannot substitute mere flags.
type teamRuntimeProcessIsolation interface {
	createToken() (windows.Token, error)
	verifyProcess(windows.Handle) error
	openNetworkFence(string) (teamRuntimeOwnedNetworkFence, error)
}

type teamRuntimeOwnedNetworkFence interface {
	Close() error
	FilterIDs() [4]uint64
	verifyActive() error
	verifyRemoved() error
}

type teamRuntimeJobAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

// Windows can signal the leader before its Job accounting count converges.
// Keep ownership and all fences during this short drain window. It is not an
// exit receipt: success still requires an observed empty Job and process exit.
type teamRuntimeJobDrain struct{ leaderExitedAt time.Time }

func (d *teamRuntimeJobDrain) mustTerminate(now time.Time, leaderExited bool, active uint32) bool {
	if !leaderExited || active == 0 {
		return false
	}
	if d.leaderExitedAt.IsZero() {
		d.leaderExitedAt = now
	}
	return now.Sub(d.leaderExitedAt) >= 50*time.Millisecond
}

func teamRuntimePipeEnvironment(values []string) ([]uint16, error) {
	// A nil environment would inherit ambient credentials/proxy/user profile.
	if values == nil {
		return nil, errTeamRuntimePipe
	}
	seen := map[string]bool{}
	copyValues := append([]string(nil), values...)
	for _, value := range copyValues {
		key, _, found := strings.Cut(value, "=")
		if !found || key == "" || !utf8.ValidString(value) || strings.ContainsRune(value, 0) || seen[strings.ToUpper(key)] {
			return nil, errTeamRuntimePipe
		}
		seen[strings.ToUpper(key)] = true
	}
	sort.Slice(copyValues, func(i, j int) bool { return strings.ToUpper(copyValues[i]) < strings.ToUpper(copyValues[j]) })
	return utf16.Encode([]rune(strings.Join(copyValues, "\x00") + "\x00\x00")), nil
}

// Chromium Windows AdoptPipes accepts unsigned decimal HANDLE values, not
// POSIX fd3/fd4. Keep this fixed builder separate from any model arguments.
func teamRuntimeBrowserPipeArguments(profile string, childRead, childWrite uint32) ([]string, error) {
	if !utf8.ValidString(profile) || !teamDirectoryAbsolute(profile) || filepath.Clean(profile) != profile || childRead == 0 || childWrite == 0 || childRead == childWrite {
		return nil, errTeamRuntimePipe
	}
	return []string{"--headless=new", "--remote-debugging-pipe", "--remote-debugging-io-pipes=" + strconv.FormatUint(uint64(childRead), 10) + "," + strconv.FormatUint(uint64(childWrite), 10),
		"--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "about:blank"}, nil
}

func startTeamRuntimePipeProcess(ctx context.Context, spec teamRuntimePipeLaunch) (_ *teamRuntimePipeProcess, err error) {
	if ctx == nil {
		return nil, errTeamRuntimePipe
	}
	deadline, bounded := ctx.Deadline()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !bounded || time.Until(deadline) <= 0 || time.Until(deadline) > 120*time.Second || !spec.Limits.valid() || spec.Arguments == nil ||
		!utf8.ValidString(spec.Executable) || !utf8.ValidString(spec.Directory) || !teamDirectoryAbsolute(spec.Executable) || !teamDirectoryAbsolute(spec.Directory) {
		return nil, errTeamRuntimePipe
	}
	for _, entry := range []struct {
		path      string
		directory bool
	}{{spec.Executable, false}, {spec.Directory, true}} {
		info, e := os.Lstat(entry.path)
		if e != nil || info.Mode()&os.ModeSymlink != 0 || info.IsDir() != entry.directory || !entry.directory && !info.Mode().IsRegular() {
			return nil, errTeamRuntimePipe
		}
	}
	environment, err := teamRuntimePipeEnvironment(spec.Environment)
	if err != nil {
		return nil, err
	}
	var childRead, parentWrite, parentRead, childWrite windows.Handle
	closeHandle := func(h *windows.Handle) {
		if *h != 0 {
			windows.CloseHandle(*h)
			*h = 0
		}
	}
	defer closeHandle(&childRead)
	defer closeHandle(&childWrite)
	defer closeHandle(&parentRead)
	defer closeHandle(&parentWrite)
	if err = windows.CreatePipe(&childRead, &parentWrite, nil, 0); err != nil {
		return nil, err
	}
	if err = windows.CreatePipe(&parentRead, &childWrite, nil, 0); err != nil {
		return nil, err
	}
	// Only the child's two endpoints can cross CreateProcess. A HANDLE_LIST
	// prevents unrelated inheritable handles in the host from leaking.
	inherited := []windows.Handle{childRead, childWrite}
	var diagnostic windows.Handle
	defer closeHandle(&diagnostic)
	if spec.Diagnostic != nil {
		info, statErr := spec.Diagnostic.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			return nil, errTeamRuntimePipe
		}
		if err = windows.DuplicateHandle(windows.CurrentProcess(), windows.Handle(spec.Diagnostic.Fd()), windows.CurrentProcess(), &diagnostic, windows.FILE_GENERIC_WRITE, true, 0); err != nil {
			return nil, err
		}
		inherited = append(inherited, diagnostic)
	}
	for _, h := range inherited {
		if uint64(h) > uint64(^uint32(0)) {
			return nil, errTeamRuntimePipe
		}
		if err = windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return nil, err
		}
	}
	var isolatedToken windows.Token
	var networkFence teamRuntimeOwnedNetworkFence
	if spec.Isolation != nil {
		isolatedToken, err = spec.Isolation.createToken()
		if err != nil {
			return nil, err
		}
		defer isolatedToken.Close()
		networkFence, err = spec.Isolation.openNetworkFence(spec.Executable)
		defer func() {
			if networkFence != nil {
				err = errors.Join(err, networkFence.Close())
			}
		}()
		if err != nil {
			return nil, err
		}
		if networkFence == nil {
			return nil, errors.New("isolation profile returned no network fence")
		}
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attributes.Delete()
	if err = attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
		return nil, err
	}
	arguments, err := spec.Arguments(uint32(childRead), uint32(childWrite))
	if err != nil {
		return nil, err
	}
	for _, arg := range arguments {
		if !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return nil, errTeamRuntimePipe
		}
	}
	application, err := windows.UTF16PtrFromString(spec.Executable)
	if err != nil {
		return nil, err
	}
	command, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{spec.Executable}, arguments...)))
	if err != nil || len(command) > 32767 {
		return nil, errTeamRuntimePipe
	}
	directory, err := windows.UTF16PtrFromString(spec.Directory)
	if err != nil {
		return nil, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	defer closeHandle(&job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
	limits.BasicLimitInformation.ActiveProcessLimit = spec.Limits.Processes
	limits.JobMemoryLimit = spec.Limits.JobMemoryBytes
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, err
	}
	startup := windows.StartupInfoEx{StartupInfo: windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})), Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}, ProcThreadAttributeList: attributes.List()}
	if spec.PrivateDesktop != nil {
		startup.Desktop, err = spec.PrivateDesktop.startupName()
		if err != nil {
			return nil, err
		}
	}
	if spec.StandardIO {
		startup.Flags |= windows.STARTF_USESTDHANDLES
		startup.StdInput, startup.StdOutput, startup.StdErr = childRead, childWrite, childWrite
		if diagnostic != 0 {
			startup.StdErr = diagnostic
		}
	} else if diagnostic != 0 {
		startup.Flags |= windows.STARTF_USESTDHANDLES
		startup.StdInput, startup.StdOutput, startup.StdErr = childRead, diagnostic, diagnostic
	}
	var process windows.ProcessInformation
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT)
	if spec.Isolation != nil {
		err = windows.CreateProcessAsUser(isolatedToken, application, &command[0], nil, nil, true, flags, &environment[0], directory, &startup.StartupInfo, &process)
	} else {
		err = windows.CreateProcess(application, &command[0], nil, nil, true, flags, &environment[0], directory, &startup.StartupInfo, &process)
	}
	if err != nil {
		return nil, err
	}
	runtime.KeepAlive(inherited)
	runtime.KeepAlive(environment)
	runtime.KeepAlive(spec.Isolation)
	runtime.KeepAlive(spec.PrivateDesktop)
	defer closeHandle(&process.Thread)
	defer func() {
		if process.Process != 0 {
			windows.TerminateProcess(process.Process, 125)
			windows.WaitForSingleObject(process.Process, 2000)
			closeHandle(&process.Process)
		}
	}()
	if err = windows.AssignProcessToJobObject(job, process.Process); err != nil {
		return nil, err
	}
	if spec.Isolation != nil {
		if err = spec.Isolation.verifyProcess(process.Process); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if _, err = windows.ResumeThread(process.Thread); err != nil {
		return nil, err
	}
	closeHandle(&childRead)
	closeHandle(&childWrite)
	p := &teamRuntimePipeProcess{reader: os.NewFile(uintptr(parentRead), "team-runtime-pipe-read"), writer: os.NewFile(uintptr(parentWrite), "team-runtime-pipe-write"),
		process: process.Process, job: job, pid: process.ProcessId, stop: make(chan struct{}), done: make(chan struct{}), networkFence: networkFence}
	networkFence = nil
	parentRead, parentWrite, process.Process, job = 0, 0, 0, 0
	p.teamRuntimePipeCodec, _ = newTeamRuntimePipeCodec(p.reader, p.writer, spec.Limits, p.requestStop)
	go p.observe(ctx)
	return p, nil
}

func (p *teamRuntimePipeProcess) requestStop() { p.stopOnce.Do(func() { close(p.stop) }) }

func (p *teamRuntimePipeProcess) closePipes() {
	p.closeOnce.Do(func() { p.reader.Close(); p.CloseInput() })
}

// CloseInput completes the owner-to-child stream after its final protocol
// receipt. It does not cancel the Job or discard remaining child output.
// A paused child ReadFile may still be pending during native host shutdown;
// waiting while retaining this writer can otherwise deadlock both owners.
func (p *teamRuntimePipeProcess) CloseInput() error {
	if p == nil || p.writer == nil {
		return errors.New("team_runtime_pipe_missing")
	}
	p.inputCloseOnce.Do(func() { p.inputCloseErr = p.writer.Close() })
	return p.inputCloseErr
}

func (p *teamRuntimePipeProcess) observe(ctx context.Context) {
	defer close(p.done)
	// Keep per-SID network rules until after the owned job/process handles are
	// closed. The dynamic WFP session is owned only by this launch lifecycle.
	defer func() {
		if p.networkFence != nil {
			if err := p.networkFence.Close(); err != nil {
				p.exitErr = errors.Join(p.exitErr, err)
			}
		}
	}()
	// Keep successful final output readable even when the child exits before
	// its consumer reads. Callers must defer Close; failed/cancelled processes
	// close both pipes here, interrupting concurrent Go pipe I/O via CancelIoEx.
	defer func() {
		if p.exit.Terminated || p.exitErr != nil {
			p.closePipes()
		}
	}()
	// Close the kill-on-close job before pipe cleanup even when the bounded
	// exit observation failed, so that cleanup cannot precede the final kill.
	defer windows.CloseHandle(p.process)
	defer windows.CloseHandle(p.job)
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	var stopping time.Time
	var drain teamRuntimeJobDrain
	terminate := func() {
		if stopping.IsZero() {
			stopping = time.Now()
			p.exit.Terminated = true
			if windows.TerminateJobObject(p.job, 125) != nil {
				p.exitErr = errTeamRuntimePipeExit
			}
		}
	}
	p.exit.PID = p.pid
	for {
		status, err := windows.WaitForSingleObject(p.process, 0)
		var accounting teamRuntimeJobAccounting
		query := windows.QueryInformationJobObject(p.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil)
		if err != nil || query != nil {
			p.exitErr = errTeamRuntimePipeExit
			terminate()
		}
		if err == nil && query == nil && status == windows.WAIT_OBJECT_0 && accounting.ActiveProcesses == 0 {
			p.exit.ActiveProcesses = 0
			if windows.GetExitCodeProcess(p.process, &p.exit.ExitCode) != nil {
				p.exitErr = errTeamRuntimePipeExit
			}
			return
		}
		// A dead leader cannot leave running grandchildren behind. No process
		// escapes this job and no successful receipt precedes ActiveProcesses=0.
		if drain.mustTerminate(time.Now(), status == windows.WAIT_OBJECT_0, accounting.ActiveProcesses) {
			terminate()
		}
		if !stopping.IsZero() && time.Since(stopping) >= 2*time.Second {
			p.exitErr = errTeamRuntimePipeExit
			return
		}
		if stopping.IsZero() {
			select {
			case <-ctx.Done():
				terminate()
			case <-p.stop:
				terminate()
			case <-timer.C:
			}
		} else {
			<-timer.C
		}
	}
}

func (p *teamRuntimePipeProcess) Wait() (teamRuntimePipeExit, error) {
	<-p.done
	if p.exitErr != nil {
		return teamRuntimePipeExit{}, p.exitErr
	}
	return p.exit, nil
}

func (p *teamRuntimePipeProcess) Close() error {
	if p == nil {
		return errors.New("team_runtime_pipe_missing")
	}
	p.requestStop()
	p.closePipes()
	_, err := p.Wait()
	return err
}
