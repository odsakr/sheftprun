//go:build !windows

package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const binName = "sheftprun"

func isAndroid() bool {
	return os.Getenv("ANDROID_ROOT") != "" || fileExists("/system/build.prop")
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func dirOnPath(dir string) bool {
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Clean(p) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// installCandidates returns directories to try, most preferred first.
func installCandidates(custom string) []string {
	if custom != "" {
		return []string{custom}
	}
	var c []string
	if prefix := os.Getenv("PREFIX"); prefix != "" && fileExists(filepath.Join(prefix, "bin")) {
		c = append(c, filepath.Join(prefix, "bin")) // Termux
	}
	root := os.Geteuid() == 0
	if isAndroid() {
		if root {
			c = append(c, "/system/xbin", "/system/bin")
		}
		c = append(c, "/data/local/tmp")
		return c
	}
	if root {
		c = append(c, "/usr/local/bin")
	}
	if home, err := os.UserHomeDir(); err == nil {
		c = append(c, filepath.Join(home, ".local", "bin"))
	}
	return c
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
	tmp, err := os.CreateTemp(dstDir, ".sheftprun-*")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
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
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	var errs []string
	for i, dir := range installCandidates(custom) {
		dst, err := copyExe(exe, dir)
		if err != nil {
			errs = append(errs, fmt.Sprintf("  %s: %v", dir, err))
			continue
		}
		fmt.Printf("installed: %s\n", dst)
		if !dirOnPath(dir) {
			fmt.Printf("note: %s is not in your PATH. Add it for this session / profile:\n  export PATH=\"%s:$PATH\"\n", dir, dir)
		}
		if i > 0 && custom == "" && os.Geteuid() != 0 && !isAndroid() {
			fmt.Println("note: for a system-wide install run it as root (sudo sheftprun --install)")
		}
		return 0
	}
	fmt.Fprintf(os.Stderr, "sheftprun: install failed:\n%s\n", strings.Join(errs, "\n"))
	return 1
}

func doUninstall(custom string) int {
	removed := 0
	for _, dir := range installCandidates(custom) {
		p := filepath.Join(dir, binName)
		if !fileExists(p) {
			continue
		}
		if err := os.Remove(p); err != nil {
			fmt.Fprintf(os.Stderr, "sheftprun: cannot remove %s: %v\n", p, err)
			continue
		}
		fmt.Printf("removed: %s\n", p)
		removed++
	}
	if removed == 0 {
		fmt.Println("nothing to remove")
	}
	return 0
}
