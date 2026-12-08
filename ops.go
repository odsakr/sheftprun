package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type runner struct {
	g      *globals
	cl     *ssh.Client
	sf     rfs
	home   string
	failed int
}

func (r *runner) errf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "sheftprun: "+format+"\n", a...)
	r.failed++
}

// fsys opens the remote filesystem backend: SFTP if the server has it,
// otherwise (or with --no-sftp) plain shell commands.
func (r *runner) fsys() (rfs, error) {
	if r.sf != nil {
		return r.sf, nil
	}
	if !r.g.noSFTP {
		c, err := sftp.NewClient(r.cl,
			sftp.UseConcurrentWrites(true),
			sftp.UseConcurrentReads(true),
		)
		if err == nil {
			r.sf = sftpFS{c}
		} else {
			r.vlog("no SFTP subsystem (%v); using shell fallback", err)
		}
	}
	if r.sf == nil {
		r.sf = &shellFS{r.cl}
	}
	r.home, _ = r.sf.Getwd()
	r.vlog("file backend: %s", r.sf.Name())
	return r.sf, nil
}

func (r *runner) close() {
	if r.sf != nil {
		r.sf.Close()
	}
	if r.cl != nil {
		r.cl.Close()
	}
}

// ---------------------------------------------------------------- helpers

func hasMeta(p string) bool { return strings.ContainsAny(p, "*?[") }

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// rp resolves a user-supplied remote path: expands a leading ~ to the SFTP
// home directory.
func (r *runner) rp(p string) string {
	if p == "~" {
		return r.home
	}
	if strings.HasPrefix(p, "~/") && r.home != "" {
		return path.Join(r.home, p[2:])
	}
	return p
}

// sp makes a remote path safe to use as a command argument (no leading '-').
func sp(p string) string {
	if strings.HasPrefix(p, "-") {
		return "./" + p
	}
	return p
}

// expandRemote expands a remote mask. Paths without mask characters are
// returned as is (existence is checked by the caller).
func (r *runner) expandRemote(p string) ([]string, error) {
	p = r.rp(p)
	if !hasMeta(p) {
		return []string{p}, nil
	}
	m, err := r.sf.Glob(p)
	if err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, fmt.Errorf("no match: %s", p)
	}
	sort.Strings(m)
	return m, nil
}

func (r *runner) expandRemoteAll(ps []string) []string {
	var out []string
	for _, p := range ps {
		m, err := r.expandRemote(p)
		if err != nil {
			r.errf("%v", err)
			continue
		}
		out = append(out, m...)
	}
	return out
}

func (r *runner) vlog(format string, a ...any) { r.g.vlog(format, a...) }

// -------------------------------------------------------------------- exec

// run executes a command streaming stdout/stderr to ours; returns the remote
// exit code (255 on transport errors).
func (r *runner) execStream(cmd string, stdin bool) int {
	s, err := r.cl.NewSession()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sheftprun: %v\n", err)
		return 255
	}
	defer s.Close()
	s.Stdout = os.Stdout
	s.Stderr = os.Stderr
	if stdin {
		s.Stdin = os.Stdin
	}
	err = s.Run(cmd)
	if err == nil {
		return 0
	}
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return ee.ExitStatus()
	}
	fmt.Fprintf(os.Stderr, "sheftprun: %v\n", err)
	return 255
}

// execQuiet runs an internal helper command and returns combined output.
func (r *runner) execQuiet(cmd string) (string, error) {
	s, err := r.cl.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	out, err := s.CombinedOutput(cmd)
	return strings.TrimSpace(string(out)), err
}

// -------------------------------------------------------------------- put

func (r *runner) put(args []string) {
	if len(args) < 2 {
		r.errf("put: usage: put [-r] [-f] LOCAL... REMOTE")
		return
	}
	last := args[len(args)-1]
	dst := r.rp(last)

	var files []string
	for _, s := range args[:len(args)-1] {
		if _, err := os.Stat(s); err == nil {
			files = append(files, s)
			continue
		}
		if hasMeta(s) {
			m, _ := filepath.Glob(s)
			if len(m) > 0 {
				files = append(files, m...)
				continue
			}
		}
		r.errf("put: %s: no such file or directory", s)
	}
	if len(files) == 0 {
		return
	}
	dstIsDir := strings.HasSuffix(last, "/")
	if st, err := r.sf.Stat(dst); err == nil && st.IsDir() {
		dstIsDir = true
	}
	multi := len(files) > 1
	if multi || dstIsDir {
		if err := r.sf.MkdirAll(dst); err != nil {
			r.errf("put: mkdir %s: %v", dst, err)
			return
		}
	}
	for _, f := range files {
		target := dst
		if multi || dstIsDir {
			target = path.Join(dst, filepath.Base(f))
		}
		r.putPath(f, target)
	}
}

func (r *runner) putPath(local, remote string) {
	st, err := os.Stat(local)
	if err != nil {
		r.errf("put: %v", err)
		return
	}
	if st.IsDir() {
		if !r.g.rec {
			r.errf("put: %s is a directory (use -r)", local)
			return
		}
		if rst, err := r.sf.Lstat(remote); err == nil && !rst.IsDir() {
			if !r.g.force {
				r.errf("put: %s exists and is not a directory (use -f to overwrite)", remote)
				return
			}
			if err := r.sf.Remove(remote); err != nil {
				r.errf("put: remove %s: %v", remote, err)
				return
			}
		}
		if err := r.sf.MkdirAll(remote); err != nil {
			r.errf("put: mkdir %s: %v", remote, err)
			return
		}
		ents, err := os.ReadDir(local)
		if err != nil {
			r.errf("put: %v", err)
			return
		}
		for _, e := range ents {
			r.putPath(filepath.Join(local, e.Name()), path.Join(remote, e.Name()))
		}
		if runtime.GOOS != "windows" {
			_ = r.sf.Chmod(remote, st.Mode().Perm())
		}
		return
	}
	if !st.Mode().IsRegular() {
		r.errf("put: %s: not a regular file", local)
		return
	}
	if rst, err := r.sf.Lstat(remote); err == nil {
		if !r.g.force {
			r.errf("put: %s already exists (use -f to overwrite)", remote)
			return
		}
		if rst.IsDir() {
			if err := r.sf.RemoveAll(remote); err != nil {
				r.errf("put: remove dir %s: %v", remote, err)
				return
			}
		}
	}
	if dir := path.Dir(remote); dir != "." && dir != "/" {
		_ = r.sf.MkdirAll(dir)
	}
	in, err := os.Open(local)
	if err != nil {
		r.errf("put: %v", err)
		return
	}
	defer in.Close()
	out, err := r.sf.Create(remote)
	if err != nil {
		r.errf("put: %s: %v", remote, err)
		return
	}
	n, err := io.Copy(out, in)
	cerr := out.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		r.errf("put: %s: %v", remote, err)
		return
	}
	if runtime.GOOS != "windows" {
		_ = r.sf.Chmod(remote, st.Mode().Perm())
	}
	_ = r.sf.Chtimes(remote, time.Now(), st.ModTime())
	r.vlog("put %s -> %s (%d bytes)", local, remote, n)
}

// -------------------------------------------------------------------- get

func (r *runner) get(args []string) {
	if len(args) < 2 {
		r.errf("get: usage: get [-r] [-f] REMOTE... LOCAL")
		return
	}
	last := args[len(args)-1]
	srcs := r.expandRemoteAll(args[:len(args)-1])
	if len(srcs) == 0 {
		return
	}
	dstIsDir := strings.HasSuffix(last, "/") || strings.HasSuffix(last, string(os.PathSeparator))
	if st, err := os.Stat(last); err == nil && st.IsDir() {
		dstIsDir = true
	}
	multi := len(srcs) > 1
	if multi || dstIsDir {
		if err := os.MkdirAll(last, 0o755); err != nil {
			r.errf("get: %v", err)
			return
		}
	}
	for _, s := range srcs {
		target := last
		if multi || dstIsDir {
			target = filepath.Join(last, path.Base(s))
		}
		r.getPath(s, target)
	}
}

func (r *runner) getPath(remote, local string) {
	st, err := r.sf.Stat(remote)
	if err != nil {
		r.errf("get: %s: %v", remote, err)
		return
	}
	if st.IsDir() {
		if !r.g.rec {
			r.errf("get: %s is a directory (use -r)", remote)
			return
		}
		if lst, err := os.Lstat(local); err == nil && !lst.IsDir() {
			if !r.g.force {
				r.errf("get: %s exists and is not a directory (use -f to overwrite)", local)
				return
			}
			if err := os.Remove(local); err != nil {
				r.errf("get: %v", err)
				return
			}
		}
		if err := os.MkdirAll(local, 0o755); err != nil {
			r.errf("get: %v", err)
			return
		}
		ents, err := r.sf.ReadDir(remote)
		if err != nil {
			r.errf("get: %s: %v", remote, err)
			return
		}
		for _, e := range ents {
			r.getPath(path.Join(remote, e.Name()), filepath.Join(local, e.Name()))
		}
		return
	}
	if !st.Mode().IsRegular() {
		r.errf("get: %s: not a regular file", remote)
		return
	}
	if lst, err := os.Lstat(local); err == nil {
		if !r.g.force {
			r.errf("get: %s already exists (use -f to overwrite)", local)
			return
		}
		if lst.IsDir() {
			if err := os.RemoveAll(local); err != nil {
				r.errf("get: %v", err)
				return
			}
		}
	}
	in, err := r.sf.Open(remote)
	if err != nil {
		r.errf("get: %s: %v", remote, err)
		return
	}
	defer in.Close()
	out, err := os.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		r.errf("get: %v", err)
		return
	}
	n, err := io.Copy(out, in)
	cerr := out.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		r.errf("get: %s: %v", remote, err)
		return
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(local, st.Mode().Perm())
	}
	if !st.ModTime().IsZero() {
		_ = os.Chtimes(local, time.Now(), st.ModTime())
	}
	r.vlog("get %s -> %s (%d bytes)", remote, local, n)
}

// --------------------------------------------------------------------- rm

func (r *runner) rm(args []string) {
	if len(args) == 0 {
		r.errf("rm: usage: rm [-r] [-f] REMOTE...")
		return
	}
	for _, a := range args {
		paths, err := r.expandRemote(a)
		if err != nil {
			if !r.g.force {
				r.errf("rm: %v", err)
			}
			continue
		}
		for _, p := range paths {
			clean := path.Clean(p)
			if clean == "/" || clean == "." || clean == ".." || (r.home != "" && clean == path.Clean(r.home)) {
				r.errf("rm: refusing to remove %q", p)
				continue
			}
			st, err := r.sf.Lstat(p)
			if err != nil {
				if !(r.g.force && errors.Is(err, fs.ErrNotExist)) {
					r.errf("rm: %s: %v", p, err)
				}
				continue
			}
			if st.IsDir() {
				if !r.g.rec {
					r.errf("rm: %s is a directory (use -r)", p)
					continue
				}
				err = r.sf.RemoveAll(p)
			} else {
				err = r.sf.Remove(p)
			}
			if err != nil {
				r.errf("rm: %s: %v", p, err)
				continue
			}
			r.vlog("removed %s", p)
		}
	}
}

// ------------------------------------------------------------------ mv/cp

// mvcp moves/copies files on the server itself (nothing is downloaded).
func (r *runner) mvcp(op string, args []string) {
	if len(args) < 2 {
		r.errf("%s: usage: %s [-f] SRC... DST", op, op)
		return
	}
	last := args[len(args)-1]
	dst := r.rp(last)
	srcs := r.expandRemoteAll(args[:len(args)-1])
	if len(srcs) == 0 {
		return
	}
	dstIsDir := strings.HasSuffix(last, "/")
	if st, err := r.sf.Stat(dst); err == nil && st.IsDir() {
		dstIsDir = true
	}
	if len(srcs) > 1 && !dstIsDir {
		r.errf("%s: target %s is not a directory", op, dst)
		return
	}
	if dstIsDir {
		if err := r.sf.MkdirAll(dst); err != nil {
			r.errf("%s: mkdir %s: %v", op, dst, err)
			return
		}
	}
	for _, s := range srcs {
		target := dst
		if dstIsDir {
			target = path.Join(dst, path.Base(s))
		}
		if _, err := r.sf.Lstat(s); err != nil {
			r.errf("%s: %s: %v", op, s, err)
			continue
		}
		if path.Clean(s) == path.Clean(target) {
			r.errf("%s: %s and %s are the same", op, s, target)
			continue
		}
		if tst, err := r.sf.Lstat(target); err == nil {
			if !r.g.force {
				r.errf("%s: %s already exists (use -f to overwrite)", op, target)
				continue
			}
			if tst.IsDir() {
				if err := r.sf.RemoveAll(target); err != nil {
					r.errf("%s: remove %s: %v", op, target, err)
					continue
				}
			}
		}
		var cmd string
		if op == "mv" {
			cmd = "mv -f " + shq(sp(s)) + " " + shq(sp(target))
		} else {
			cmd = "cp -a -f " + shq(sp(s)) + " " + shq(sp(target))
		}
		if out, err := r.execQuiet(cmd); err != nil {
			r.errf("%s: %s -> %s: %v %s", op, s, target, err, out)
			continue
		}
		r.vlog("%s %s -> %s", op, s, target)
	}
}

// ------------------------------------------------------------ chmod/chown

var (
	reMode  = regexp.MustCompile(`^[0-7]{1,4}$|^[ugoa]*([-+=]([rwxXst]*|[ugo]))+(,[ugoa]*([-+=]([rwxXst]*|[ugo]))+)*$`)
	reOwner = regexp.MustCompile(`^[A-Za-z0-9_.\-]*(:[A-Za-z0-9_.\-]*)?$`)
)

func (r *runner) chperm(op string, args []string) {
	if len(args) < 2 {
		if op == "chmod" {
			r.errf("chmod: usage: chmod [-r] MODE REMOTE...")
		} else {
			r.errf("chown: usage: chown [-r] OWNER[:GROUP] REMOTE...")
		}
		return
	}
	spec := args[0]
	if op == "chmod" && !reMode.MatchString(spec) {
		r.errf("chmod: invalid mode %q", spec)
		return
	}
	if op == "chown" && (spec == "" || !reOwner.MatchString(spec)) {
		r.errf("chown: invalid owner %q", spec)
		return
	}
	paths := r.expandRemoteAll(args[1:])
	if len(paths) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString(op)
	if r.g.rec {
		b.WriteString(" -R")
	}
	b.WriteString(" " + shq(spec))
	for _, p := range paths {
		b.WriteString(" " + shq(sp(p)))
	}
	if out, err := r.execQuiet(b.String()); err != nil {
		r.errf("%s: %v %s", op, err, out)
		return
	}
	r.vlog("%s %s %s", op, spec, strings.Join(paths, " "))
}

// ---------------------------------------------------------- mkdir/ls/exists

func (r *runner) mkdir(args []string) {
	if len(args) == 0 {
		r.errf("mkdir: usage: mkdir REMOTE...")
		return
	}
	for _, a := range args {
		if err := r.sf.MkdirAll(r.rp(a)); err != nil {
			r.errf("mkdir: %s: %v", a, err)
		}
	}
}

func (r *runner) ls(args []string) {
	if len(args) == 0 {
		args = []string{"."}
	}
	paths := r.expandRemoteAll(args)
	for _, p := range paths {
		st, err := r.sf.Stat(p)
		if err != nil {
			r.errf("ls: %s: %v", p, err)
			continue
		}
		if !st.IsDir() {
			r.lsLine(p, st)
			continue
		}
		ents, err := r.sf.ReadDir(p)
		if err != nil {
			r.errf("ls: %s: %v", p, err)
			continue
		}
		if len(paths) > 1 {
			fmt.Printf("%s:\n", p)
		}
		for _, e := range ents {
			r.lsLine(e.Name(), e)
		}
	}
}

func (r *runner) lsLine(name string, st fs.FileInfo) {
	if !r.g.long {
		fmt.Println(name)
		return
	}
	fmt.Printf("%s %10d %s %s\n", st.Mode().String(), st.Size(), st.ModTime().Format("2006-01-02 15:04"), name)
}

// exists exits 0 only if every path exists.
func (r *runner) exists(args []string) {
	if len(args) == 0 {
		r.errf("exists: usage: exists REMOTE...")
		return
	}
	for _, a := range args {
		paths, err := r.expandRemote(a)
		if err != nil {
			r.failed++
			continue
		}
		for _, p := range paths {
			if _, err := r.sf.Lstat(p); err != nil {
				r.failed++
			}
		}
	}
}
