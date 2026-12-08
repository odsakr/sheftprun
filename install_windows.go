//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const (
	binName       = "sheftprun.exe"
	machineEnvKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	userEnvKey    = `Environment`
)

func normDir(s string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(s), `\/`))
}

// setPath adds (add=true) or removes dir in the Path value of the machine or
// user environment, preserving REG_EXPAND_SZ.
func setPath(machine, add bool, dir string) error {
	root, sub := registry.CURRENT_USER, userEnvKey
	if machine {
		root, sub = registry.LOCAL_MACHINE, machineEnvKey
	}
	k, err := registry.OpenKey(root, sub, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	cur, typ, err := k.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		return err
	}
	if err == registry.ErrNotExist {
		typ = registry.EXPAND_SZ
	}
	var parts []string
	found := false
	for _, p := range strings.Split(cur, ";") {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if normDir(p) == normDir(dir) {
			found = true
			if !add {
				continue
			}
		}
		parts = append(parts, p)
	}
	if add && !found {
		parts = append(parts, dir)
	} else if add && found || (!add && !found) {
		return nil // nothing to change
	}
	val := strings.Join(parts, ";")
	if typ == registry.SZ {
		return k.SetStringValue("Path", val)
	}
	return k.SetExpandStringValue("Path", val)
}

func broadcastEnvChange() {
	user32 := syscall.NewLazyDLL("user32.dll")
	proc := user32.NewProc("SendMessageTimeoutW")
	env, _ := syscall.UTF16PtrFromString("Environment")
	var res uintptr
	// HWND_BROADCAST, WM_SETTINGCHANGE, 0, "Environment", SMTO_ABORTIFHUNG, 5000ms
	proc.Call(0xFFFF, 0x001A, 0, uintptr(unsafe.Pointer(env)), 2, 5000, uintptr(unsafe.Pointer(&res)))
}

func canWriteMachine() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, machineEnvKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

func defaultDir(machine bool) string {
	if machine {
		pf := os.Getenv("ProgramW6432")
		if pf == "" {
			pf = os.Getenv("ProgramFiles")
		}
		if pf == "" {
			pf = `C:\Program Files`
		}
		return filepath.Join(pf, "sheftprun")
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		return filepath.Join(la, "sheftprun")
	}
	return filepath.Join(os.Getenv("USERPROFILE"), "sheftprun")
}

func copyExe(src, dstDir string) (string, error) {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dstDir, binName)
	if a, e1 := os.Stat(src); e1 == nil {
		if b, e2 := os.Stat(dst); e2 == nil && os.SameFile(a, b) {
			return dst, nil
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	os.Remove(dst + ".old")
	if _, err := os.Stat(dst); err == nil {
		// a running copy cannot be overwritten but can be renamed
		if err := os.Rename(dst, dst+".old"); err != nil {
			os.Remove(tmp)
			return "", err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return dst, nil
}

func doInstall(custom string) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sheftprun: cannot locate myself: %v\n", err)
		return 1
	}
	machine := canWriteMachine()
	dir := custom
	if dir == "" {
		dir = defaultDir(machine)
	}
	dst, err := copyExe(exe, dir)
	if err != nil && machine && custom == "" {
		fmt.Printf("note: cannot write to %s (%v); falling back to a per-user install\n", dir, err)
		machine = false
		dir = defaultDir(false)
		dst, err = copyExe(exe, dir)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "sheftprun: install failed: %v\n", err)
		return 1
	}
	if err := setPath(machine, true, dir); err != nil {
		fmt.Fprintf(os.Stderr, "sheftprun: copied to %s but could not update PATH: %v\n", dst, err)
		return 1
	}
	broadcastEnvChange()
	scope := "user"
	if machine {
		scope = "system (all users)"
	}
	fmt.Printf("installed: %s\nadded to %s PATH\n", dst, scope)
	if !machine {
		fmt.Println("note: for a system-wide install run this from an elevated (Administrator) prompt")
	}
	fmt.Println("open a NEW terminal window for PATH to take effect")
	return 0
}

func doUninstall(custom string) int {
	dirs := []struct {
		machine bool
		dir     string
	}{{true, defaultDir(true)}, {false, defaultDir(false)}}
	if custom != "" {
		dirs = append(dirs, struct {
			machine bool
			dir     string
		}{canWriteMachine(), custom})
	}
	did := false
	for _, d := range dirs {
		p := filepath.Join(d.dir, binName)
		if _, err := os.Stat(p); err == nil {
			if err := os.Remove(p); err != nil {
				// the running copy cannot be deleted; rename it out of the way
				if err2 := os.Rename(p, p+".old"); err2 != nil {
					fmt.Fprintf(os.Stderr, "sheftprun: cannot remove %s: %v\n", p, err)
					continue
				}
				fmt.Printf("renamed %s to .old (delete the folder %s after this process exits)\n", p, d.dir)
			} else {
				fmt.Printf("removed: %s\n", p)
				os.Remove(d.dir) // only if empty
			}
			did = true
		}
		if err := setPath(d.machine, false, d.dir); err == nil {
			did = true
		}
	}
	broadcastEnvChange()
	if !did {
		fmt.Println("nothing to remove")
	}
	return 0
}
