package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// rfs is the small remote-filesystem surface sheftprun needs. It has two
// backends: SFTP (fast, default) and plain shell commands (works on servers
// without an SFTP subsystem: dropbear/busybox routers, restricted boxes).
type rfs interface {
	Getwd() (string, error)
	Stat(p string) (fs.FileInfo, error)
	Lstat(p string) (fs.FileInfo, error)
	ReadDir(p string) ([]fs.FileInfo, error)
	MkdirAll(p string) error
	Remove(p string) error
	RemoveAll(p string) error
	Glob(pattern string) ([]string, error)
	Chmod(p string, m fs.FileMode) error
	Chtimes(p string, atime, mtime time.Time) error
	Open(p string) (io.ReadCloser, error)
	Create(p string) (io.WriteCloser, error)
	Close() error
	Name() string
}

// ------------------------------------------------------------------- SFTP

type sftpFS struct{ *sftp.Client }

func (s sftpFS) Name() string { return "sftp" }
func (s sftpFS) Open(p string) (io.ReadCloser, error) {
	return s.Client.Open(p)
}
func (s sftpFS) Create(p string) (io.WriteCloser, error) {
	return s.Client.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
}

// ------------------------------------------------------------------ shell

type shellFS struct{ cl *ssh.Client }

func (s *shellFS) Name() string { return "shell" }
func (s *shellFS) Close() error { return nil }

func (s *shellFS) out(cmd string) (string, error) {
	sess, err := s.cl.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var so, se bytes.Buffer
	sess.Stdout, sess.Stderr = &so, &se
	err = sess.Run(cmd)
	if err != nil {
		if m := strings.TrimSpace(se.String()); m != "" {
			err = fmt.Errorf("%v: %s", err, m)
		}
		return so.String(), err
	}
	return so.String(), nil
}

func exitStatus(err error) int {
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return ee.ExitStatus()
	}
	return -1
}

type shellInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i shellInfo) Name() string       { return i.name }
func (i shellInfo) Size() int64        { return i.size }
func (i shellInfo) Mode() fs.FileMode  { return i.mode }
func (i shellInfo) ModTime() time.Time { return time.Time{} }
func (i shellInfo) IsDir() bool        { return i.mode.IsDir() }
func (i shellInfo) Sys() any           { return nil }

func parsePerm(s string) fs.FileMode {
	var m fs.FileMode
	if len(s) < 9 {
		return 0o644
	}
	for i := 0; i < 9; i++ {
		m <<= 1
		if s[i] != '-' && s[i] != 'S' && s[i] != 'T' {
			m |= 1
		}
	}
	return m
}

func (s *shellFS) stat(p string, follow bool) (fs.FileInfo, error) {
	q := shq(sp(p))
	lsOpt := "-ld"
	if follow {
		lsOpt = "-ldL"
	}
	script := `p=` + q + `; if [ ! -e "$p" ] && [ ! -L "$p" ]; then exit 44; fi
if [ -L "$p" ] && [ "` + fmt.Sprint(!follow) + `" = true ]; then t=l; elif [ -d "$p" ]; then t=d; elif [ -f "$p" ]; then t=f; else t=o; fi
z=0; [ "$t" = f ] && z=$(wc -c < "$p" | tr -d ' ')
m=$(ls ` + lsOpt + ` "$p" 2>/dev/null | cut -c2-10)
echo "$t $z $m"`
	out, err := s.out(script)
	if err != nil {
		if exitStatus(err) == 44 {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		}
		return nil, err
	}
	f := strings.Fields(out)
	if len(f) < 2 {
		return nil, fmt.Errorf("stat %s: unexpected output %q", p, out)
	}
	var size int64
	fmt.Sscan(f[1], &size)
	perm := fs.FileMode(0o644)
	if len(f) >= 3 {
		perm = parsePerm(f[2])
	}
	mode := perm
	switch f[0] {
	case "d":
		mode |= fs.ModeDir
	case "l":
		mode |= fs.ModeSymlink
	case "o":
		mode |= fs.ModeDevice
	}
	base := p
	if i := strings.LastIndex(strings.TrimRight(p, "/"), "/"); i >= 0 {
		base = strings.TrimRight(p, "/")[i+1:]
	}
	return shellInfo{base, size, mode}, nil
}

func (s *shellFS) Stat(p string) (fs.FileInfo, error)  { return s.stat(p, true) }
func (s *shellFS) Lstat(p string) (fs.FileInfo, error) { return s.stat(p, false) }

func (s *shellFS) Getwd() (string, error) {
	o, err := s.out("pwd")
	return strings.TrimSpace(o), err
}

func (s *shellFS) ReadDir(p string) ([]fs.FileInfo, error) {
	o, err := s.out("ls -1Ap " + shq(sp(p)))
	if err != nil {
		return nil, err
	}
	var res []fs.FileInfo
	for _, line := range strings.Split(o, "\n") {
		if line == "" {
			continue
		}
		mode := fs.FileMode(0o644)
		if strings.HasSuffix(line, "/") {
			line = strings.TrimSuffix(line, "/")
			mode = fs.ModeDir | 0o755
		}
		res = append(res, shellInfo{line, 0, mode})
	}
	return res, nil
}

func (s *shellFS) MkdirAll(p string) error {
	_, err := s.out("mkdir -p " + shq(sp(p)))
	return err
}

func (s *shellFS) Remove(p string) error {
	q := shq(sp(p))
	_, err := s.out(`p=` + q + `; if [ -d "$p" ] && [ ! -L "$p" ]; then rmdir "$p"; else rm -f "$p"; fi`)
	return err
}

func (s *shellFS) RemoveAll(p string) error {
	_, err := s.out("rm -rf " + shq(sp(p)))
	return err
}

func (s *shellFS) Chmod(p string, m fs.FileMode) error {
	_, err := s.out(fmt.Sprintf("chmod %o %s", m.Perm(), shq(sp(p))))
	return err
}

func (s *shellFS) Chtimes(string, time.Time, time.Time) error { return nil }

// globWord keeps *, ? and [ ] active and escapes everything else.
func globWord(p string) string {
	var b strings.Builder
	for _, c := range p {
		switch {
		case c == '*' || c == '?' || c == '[' || c == ']':
			b.WriteRune(c)
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '/', c == '.', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('\\')
			b.WriteRune(c)
		}
	}
	return b.String()
}

func (s *shellFS) Glob(pattern string) ([]string, error) {
	w := globWord(sp(pattern))
	o, err := s.out(`for f in ` + w + `; do if [ -e "$f" ] || [ -L "$f" ]; then printf '%s\n' "$f"; fi; done`)
	if err != nil {
		return nil, err
	}
	var res []string
	for _, l := range strings.Split(o, "\n") {
		if l != "" {
			res = append(res, l)
		}
	}
	return res, nil
}

type cmdReader struct {
	r    io.Reader
	s    *ssh.Session
	errb *bytes.Buffer
}

func (c *cmdReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if err == io.EOF {
		if werr := c.s.Wait(); werr != nil {
			return n, fmt.Errorf("%v: %s", werr, strings.TrimSpace(c.errb.String()))
		}
	}
	return n, err
}
func (c *cmdReader) Close() error { return c.s.Close() }

func (s *shellFS) Open(p string) (io.ReadCloser, error) {
	sess, err := s.cl.NewSession()
	if err != nil {
		return nil, err
	}
	pipe, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	eb := &bytes.Buffer{}
	sess.Stderr = eb
	if err := sess.Start("cat < " + shq(sp(p))); err != nil {
		sess.Close()
		return nil, err
	}
	return &cmdReader{pipe, sess, eb}, nil
}

type cmdWriter struct {
	w    io.WriteCloser
	s    *ssh.Session
	errb *bytes.Buffer
}

func (c *cmdWriter) Write(b []byte) (int, error) { return c.w.Write(b) }
func (c *cmdWriter) Close() error {
	c.w.Close()
	err := c.s.Wait()
	c.s.Close()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(c.errb.String()))
	}
	return nil
}

func (s *shellFS) Create(p string) (io.WriteCloser, error) {
	sess, err := s.cl.NewSession()
	if err != nil {
		return nil, err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	eb := &bytes.Buffer{}
	sess.Stderr = eb
	if err := sess.Start("cat > " + shq(sp(p))); err != nil {
		sess.Close()
		return nil, err
	}
	return &cmdWriter{in, sess, eb}, nil
}
