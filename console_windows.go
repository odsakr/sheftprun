//go:build windows

package main

import (
	"io"
	"os"
	"sync"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// Windows consoles are not UTF-8 by default (cp437/cp866/cp1251...). Remote
// output is UTF-8, so when stdout/stderr is a real console we convert it and
// write with WriteConsoleW. When output is redirected to a file or a pipe the
// raw bytes pass through untouched (binary-safe).

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procWriteConsoleW  = kernel32.NewProc("WriteConsoleW")
)

func isConsole(f *os.File) bool {
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&mode)))
	return r != 0
}

type consoleWriter struct {
	h    uintptr
	pend []byte
}

func (w *consoleWriter) Write(p []byte) (int, error) {
	b := append(append([]byte(nil), w.pend...), p...)
	w.pend = nil
	cut := len(b)
	// keep an incomplete trailing UTF-8 sequence for the next write
	for i := 1; i <= 3 && i <= len(b); i++ {
		c := b[len(b)-i]
		if c&0xC0 == 0x80 {
			continue
		}
		if c >= 0xC0 && !utf8.FullRune(b[len(b)-i:]) {
			cut = len(b) - i
		}
		break
	}
	w.pend = append(w.pend, b[cut:]...)
	u := utf16.Encode([]rune(string(b[:cut])))
	for len(u) > 0 {
		n := len(u)
		if n > 8192 {
			n = 8192
			if utf16.IsSurrogate(rune(u[n-1])) { // do not split a surrogate pair
				n--
			}
		}
		var written uint32
		r, _, err := procWriteConsoleW.Call(w.h, uintptr(unsafe.Pointer(&u[0])), uintptr(n), uintptr(unsafe.Pointer(&written)), 0)
		if r == 0 {
			return 0, err
		}
		u = u[n:]
	}
	return len(p), nil
}

// setupConsole routes os.Stdout/os.Stderr through console writers when they
// are consoles. The returned function flushes and must be called before exit.
func setupConsole() func() {
	var wg sync.WaitGroup
	var pipes []*os.File
	for _, target := range []**os.File{&os.Stdout, &os.Stderr} {
		orig := *target
		if orig == nil || !isConsole(orig) {
			continue
		}
		r, w, err := os.Pipe()
		if err != nil {
			continue
		}
		*target = w
		cw := &consoleWriter{h: orig.Fd()}
		wg.Add(1)
		go func() {
			defer wg.Done()
			io.Copy(cw, r)
		}()
		pipes = append(pipes, w)
	}
	return func() {
		for _, w := range pipes {
			w.Close()
		}
		wg.Wait()
	}
}
