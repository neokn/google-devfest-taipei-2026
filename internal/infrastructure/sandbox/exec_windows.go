//go:build windows

package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"mvdan.cc/sh/v3/interp"
)

const (
	hrAlreadyExists                         uintptr = 0x800700B7
	procThreadAttributeSecurityCapabilities uintptr = 0x00020009
)

var (
	modUserenv                        = windows.NewLazySystemDLL("userenv.dll")
	procCreateAppContainerProfile     = modUserenv.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSidFromName = modUserenv.NewProc("DeriveAppContainerSidFromAppContainerName")
)

type securityCapabilities struct {
	AppContainerSid *windows.SID
	Capabilities    *windows.SIDAndAttributes
	CapabilityCount uint32
	Reserved        uint32
}

func appContainerNameForRoot(rootDir string) string {
	sum := sha256.Sum256([]byte(rootDir))
	return "goost.sandbox." + hex.EncodeToString(sum[:8])
}

func ensureAppContainerSID(profileName string) (*windows.SID, error) {
	namePtr, err := windows.UTF16PtrFromString(profileName)
	if err != nil {
		return nil, err
	}
	displayPtr, err := windows.UTF16PtrFromString("goost sandbox")
	if err != nil {
		return nil, err
	}
	descPtr, err := windows.UTF16PtrFromString("Isolated sandbox AppContainer profile")
	if err != nil {
		return nil, err
	}

	var sid *windows.SID
	hr, _, _ := procCreateAppContainerProfile.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(displayPtr)),
		uintptr(unsafe.Pointer(descPtr)),
		0,
		0,
		uintptr(unsafe.Pointer(&sid)),
	)
	if hr == hrAlreadyExists {
		hr, _, _ = procDeriveAppContainerSidFromName.Call(
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&sid)),
		)
	}
	if hr != 0 {
		return nil, fmt.Errorf("create/derive AppContainer SID failed: HRESULT 0x%08x", uint32(hr))
	}
	if sid == nil {
		return nil, fmt.Errorf("AppContainer SID is nil")
	}
	return sid, nil
}

// grantAppContainerAccess gives the AppContainer full, inherited access to the
// workspace.
func grantAppContainerAccess(rootDir string, sid *windows.SID) error {
	return applyAppContainerACE(rootDir, sid, windows.GENERIC_ALL, windows.GRANT_ACCESS, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
}

// grantedAllow records HomeDotAllow paths already granted in this process, so
// a large tree such as ~/.nvm is re-propagated once, not on every command.
var grantedAllow sync.Map

// applyPolicyACEs grants read access to the existing HomeDotAllow paths and
// denies all access to blocked workspace secrets.
//
// Windows does not implement Policy's "read anywhere" part. Per Microsoft's
// AppContainer documentation, access requires an ACE naming the AppContainer
// SID or ALL APPLICATION PACKAGES; whether a user profile carries the latter
// by default has not been verified on a machine. Granting reads across the
// profile would mean persistent ACEs on the user's files, so it is not done.
// The ACEs added here are persistent too: a deny ACE on a secret stays after
// the file stops being ignored.
func applyPolicyACEs(policy Policy, sid *windows.SID) error {
	for _, a := range policy.HomeDotAllow {
		full := filepath.Join(policy.Home, a)
		if _, err := os.Stat(full); err != nil {
			continue
		}
		key := full + "|" + sid.String()
		if _, done := grantedAllow.Load(key); done {
			continue
		}
		if err := applyAppContainerACE(full, sid, windows.GENERIC_READ|windows.GENERIC_EXECUTE, windows.GRANT_ACCESS, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT); err != nil {
			return err
		}
		grantedAllow.Store(key, true)
	}
	secrets, err := policy.blockedSecrets()
	if err != nil {
		return err
	}
	for _, s := range secrets {
		if err := applyAppContainerACE(s, sid, windows.GENERIC_ALL, windows.DENY_ACCESS, windows.NO_INHERITANCE); err != nil {
			return err
		}
	}
	// Protected files stay readable but not writable or deletable. The specific
	// write rights are denied, not GENERIC_WRITE: that maps to FILE_GENERIC_WRITE,
	// which includes SYNCHRONIZE and READ_CONTROL and would also block reads. A deny ACE
	// needs an existing file, so one that does not exist yet stays creatable.
	for _, f := range policy.ProtectedFiles {
		full := filepath.Join(policy.Workspace, f)
		if _, err := os.Stat(full); err != nil {
			continue
		}
		if err := applyAppContainerACE(full, sid, windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA|windows.FILE_WRITE_EA|windows.FILE_WRITE_ATTRIBUTES|windows.DELETE, windows.DENY_ACCESS, windows.NO_INHERITANCE); err != nil {
			return err
		}
	}
	return nil
}

// applyAppContainerACE merges one ACE for sid into the DACL of path.
func applyAppContainerACE(path string, sid *windows.SID, perms windows.ACCESS_MASK, mode windows.ACCESS_MODE, inherit uint32) error {
	rootDir := path
	sd, err := windows.GetNamedSecurityInfo(
		rootDir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("get security info for %q: %w", rootDir, err)
	}
	existingDACL, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read existing DACL for %q: %w", rootDir, err)
	}

	var pinner runtime.Pinner
	pinner.Pin(sid)
	defer pinner.Unpin()

	entries := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: perms,
			AccessMode:        mode,
			Inheritance:       inherit,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		},
	}

	newDACL, err := windows.ACLFromEntries(entries, existingDACL)
	if err != nil {
		return fmt.Errorf("build ACL for %q: %w", rootDir, err)
	}
	if err := windows.SetNamedSecurityInfo(
		rootDir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		newDACL,
		nil,
	); err != nil {
		return fmt.Errorf("apply AppContainer ACL on %q: %w", rootDir, err)
	}
	return nil
}

func createUnicodeEnvBlock(env []string) *uint16 {
	if len(env) == 0 {
		block := []uint16{0, 0}
		return &block[0]
	}
	var block []uint16
	for _, entry := range env {
		block = append(block, utf16.Encode([]rune(entry))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return &block[0]
}

func execSandboxedBinary(
	ctx context.Context,
	policy Policy,
	workDir string,
	envList []string,
	cmdArgs []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
) error {
	if len(cmdArgs) == 0 {
		return fmt.Errorf("empty command")
	}

	binPath, err := exec.LookPath(cmdArgs[0])
	if err != nil {
		return fmt.Errorf("lookup binary %q: %w", cmdArgs[0], err)
	}

	rootDir := policy.Workspace
	profileName := appContainerNameForRoot(rootDir)
	sid, err := ensureAppContainerSID(profileName)
	if err != nil {
		return err
	}
	defer windows.FreeSid(sid)

	if err := grantAppContainerAccess(rootDir, sid); err != nil {
		return err
	}
	if err := applyPolicyACEs(policy, sid); err != nil {
		return err
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return fmt.Errorf("create stdout pipe: %w", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return fmt.Errorf("create stderr pipe: %w", err)
	}

	childClosed := false
	closeChildPipes := func() {
		if childClosed {
			return
		}
		childClosed = true
		_ = stdinR.Close()
		_ = stdoutW.Close()
		_ = stderrW.Close()
	}
	defer closeChildPipes()
	defer stdinW.Close()
	defer stdoutR.Close()
	defer stderrR.Close()

	childHandles := []windows.Handle{
		windows.Handle(stdinR.Fd()),
		windows.Handle(stdoutW.Fd()),
		windows.Handle(stderrW.Fd()),
	}
	for _, h := range childHandles {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return fmt.Errorf("mark stdio handle inheritable: %w", err)
		}
	}

	attrList, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return fmt.Errorf("new proc thread attribute list: %w", err)
	}
	defer attrList.Delete()

	secCaps := &securityCapabilities{
		AppContainerSid: sid,
	}
	if err := attrList.Update(
		procThreadAttributeSecurityCapabilities,
		unsafe.Pointer(secCaps),
		unsafe.Sizeof(*secCaps),
	); err != nil {
		return fmt.Errorf("set security capabilities attribute: %w", err)
	}
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&childHandles[0]),
		uintptr(len(childHandles))*unsafe.Sizeof(childHandles[0]),
	); err != nil {
		return fmt.Errorf("set handle list attribute: %w", err)
	}

	appPtr, err := windows.UTF16PtrFromString(binPath)
	if err != nil {
		return err
	}
	fullArgs := make([]string, len(cmdArgs))
	copy(fullArgs, cmdArgs)
	fullArgs[0] = binPath
	cmdLinePtr, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(fullArgs))
	if err != nil {
		return err
	}
	workDirPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return err
	}
	envPtr := createUnicodeEnvBlock(envList)

	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:        uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Flags:     windows.STARTF_USESTDHANDLES,
			StdInput:  childHandles[0],
			StdOutput: childHandles[1],
			StdErr:    childHandles[2],
		},
		ProcThreadAttributeList: attrList.List(),
	}

	var pi windows.ProcessInformation
	creationFlags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW)
	err = windows.CreateProcess(
		appPtr,
		cmdLinePtr,
		nil,
		nil,
		true,
		creationFlags,
		envPtr,
		workDirPtr,
		&si.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(secCaps)
	runtime.KeepAlive(childHandles)
	if err != nil {
		return fmt.Errorf("CreateProcess in AppContainer failed: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)

	// Immediately close child-side pipe ends in the parent so EOF propagates cleanly.
	closeChildPipes()

	var ioWG sync.WaitGroup
	if stdin != nil {
		go func() {
			_, _ = io.Copy(stdinW, stdin)
			_ = stdinW.Close()
		}()
	} else {
		_ = stdinW.Close()
	}

	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		if stdout != nil {
			_, _ = io.Copy(stdout, stdoutR)
		} else {
			_, _ = io.Copy(io.Discard, stdoutR)
		}
	}()
	go func() {
		defer ioWG.Done()
		if stderr != nil {
			_, _ = io.Copy(stderr, stderrR)
		} else {
			_, _ = io.Copy(io.Discard, stderrR)
		}
	}()

	waitDone := make(chan error, 1)
	go func() {
		event, werr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		if werr != nil {
			waitDone <- werr
			return
		}
		if event != windows.WAIT_OBJECT_0 {
			waitDone <- fmt.Errorf("WaitForSingleObject returned %d", event)
			return
		}
		waitDone <- nil
	}()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-ctx.Done():
		_ = windows.TerminateProcess(pi.Process, 1)
		<-waitDone
		ioWG.Wait()
		return ctx.Err()
	}

	ioWG.Wait()
	if waitErr != nil {
		return waitErr
	}

	var exitCode uint32
	if err := windows.GetExitCodeProcess(pi.Process, &exitCode); err != nil {
		return fmt.Errorf("get exit code: %w", err)
	}
	if exitCode != 0 {
		return interp.ExitStatus(exitCode)
	}
	return nil
}
