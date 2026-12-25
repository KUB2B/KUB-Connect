//go:build windows

package privilege

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IsElevated reports whether the process token is elevated (Administrator).
func IsElevated() bool {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

var (
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecute = shell32.NewProc("ShellExecuteW")
)

// RelaunchElevated starts a new elevated instance of the current executable
// (same args plus the settings file) via the UAC "runas" verb. The caller quits the current instance
// after a nil return. Returns ErrElevationDeclined if the user dismisses UAC.
func RelaunchElevated(statePath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))

	var paramsPtr *uint16
	if params := joinArgs(relaunchArgs(os.Args[1:], os.Getpid(), statePath)); params != "" {
		paramsPtr, _ = syscall.UTF16PtrFromString(params)
	}

	const swShowNormal = 1
	ret, _, _ := procShellExecute.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(paramsPtr)),
		uintptr(unsafe.Pointer(dir)),
		uintptr(swShowNormal),
	)
	// ShellExecuteW returns a value > 32 on success; <= 32 is an SE_ERR_* code.
	if ret <= 32 {
		// Dismissing the UAC prompt surfaces as SE_ERR_ACCESSDENIED (5).
		if ret == 5 {
			return ErrElevationDeclined
		}
		return fmt.Errorf("ShellExecuteW failed (code %d)", ret)
	}
	return nil
}

// WaitForRelaunchParent runs in the newly elevated process before wails.Run.
// Waiting here is essential: Wails acquires its single-instance mutex before
// OnStartup, so a child that starts immediately is otherwise mistaken for an
// ordinary second launch and exits while the old process is still quitting.
func WaitForRelaunchParent() error {
	pid, args, err := takeRelaunchParent(os.Args[1:])
	if err != nil {
		return err
	}
	os.Args = append([]string{os.Args[0]}, args...)
	if pid == 0 {
		return nil
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// The parent may have exited between ShellExecuteW and OpenProcess.
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return fmt.Errorf("open elevation parent %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	const maxParentShutdown = 60 * time.Second
	status, err := windows.WaitForSingleObject(h, uint32(maxParentShutdown/time.Millisecond))
	if err != nil {
		return fmt.Errorf("wait for elevation parent %d: %w", pid, err)
	}
	if status == uint32(windows.WAIT_TIMEOUT) {
		return fmt.Errorf("timed out waiting for elevation parent %d", pid)
	}
	return nil
}

// RunElevated launches an arbitrary executable via the UAC "runas" verb. The
// installer carries an admin manifest, so a plain exec.Command (CreateProcess)
// would fail with ERROR_ELEVATION_REQUIRED; ShellExecuteW surfaces the prompt.
// Returns ErrElevationDeclined if the user dismisses UAC.
func RunElevated(path string) error {
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(path)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(path))

	const swShowNormal = 1
	ret, _, _ := procShellExecute.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		uintptr(unsafe.Pointer(dir)),
		uintptr(swShowNormal),
	)
	if ret <= 32 {
		if ret == 5 { // SE_ERR_ACCESSDENIED — UAC dismissed
			return ErrElevationDeclined
		}
		return fmt.Errorf("ShellExecuteW failed (code %d)", ret)
	}
	return nil
}

// joinArgs builds a Windows command-line parameter string, quoting args that
// contain whitespace or quotes. This build passes no runtime args, so the
// result is normally empty; quoting is defensive.
func joinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"") {
			out[i] = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		} else {
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}
