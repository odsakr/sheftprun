package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/net/proxy"
)

// target is one network address of the (single logical) SSH server,
// optionally reached through its own SOCKS5 proxy.
type target struct {
	addr  string // host:port
	proxy string // socks5 URL or ""
}

func (t target) String() string {
	if t.proxy == "" {
		return t.addr
	}
	return t.addr + " via " + redactProxy(t.proxy)
}

// parseTargets parses "host[:port][+proxy],host2[:port][+proxy2],...".
// Addresses without their own proxy use globalProxy (may be empty).
func parseTargets(spec string, defPort int, globalProxy string) ([]target, error) {
	var out []target
	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		addr, px := item, globalProxy
		if i := strings.Index(item, "+"); i >= 0 {
			addr, px = item[:i], item[i+1:]
		}
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return nil, fmt.Errorf("empty address in %q", item)
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]")
			addr = net.JoinHostPort(addr, strconv.Itoa(defPort))
		}
		if px != "" {
			var err error
			if px, err = normProxy(px); err != nil {
				return nil, err
			}
		}
		out = append(out, target{addr: addr, proxy: px})
	}
	if len(out) == 0 {
		return nil, errors.New("no server address given (-H)")
	}
	return out, nil
}

// normProxy accepts "host:port", "socks5://[user:pass@]host:port" and
// "socks5h://..." and returns a canonical socks5:// URL.
func normProxy(p string) (string, error) {
	if !strings.Contains(p, "://") {
		p = "socks5://" + p
	}
	u, err := url.Parse(p)
	if err != nil {
		return "", fmt.Errorf("bad proxy %q: %v", redactProxy(p), err)
	}
	if u.Scheme != "socks5" && u.Scheme != "socks5h" {
		return "", fmt.Errorf("unsupported proxy scheme %q (only socks5)", u.Scheme)
	}
	if u.Host == "" || u.Port() == "" {
		return "", fmt.Errorf("proxy %q must be host:port", redactProxy(p))
	}
	u.Scheme = "socks5"
	return u.String(), nil
}

func redactProxy(p string) string {
	u, err := url.Parse(p)
	if err != nil || u.User == nil {
		return p
	}
	if _, ok := u.User.Password(); !ok {
		return p
	}
	return u.Scheme + "://" + u.User.Username() + ":***@" + u.Host
}

func dialTCP(ctx context.Context, t target) (net.Conn, error) {
	if t.proxy == "" {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", t.addr)
	}
	u, err := url.Parse(t.proxy)
	if err != nil {
		return nil, err
	}
	var auth *proxy.Auth
	if u.User != nil {
		pw, _ := u.User.Password()
		auth = &proxy.Auth{User: u.User.Username(), Password: pw}
	}
	d, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{})
	if err != nil {
		return nil, err
	}
	if cd, ok := d.(proxy.ContextDialer); ok {
		return cd.DialContext(ctx, "tcp", t.addr)
	}
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() { c, err := d.Dial("tcp", t.addr); ch <- res{c, err} }()
	select {
	case r := <-ch:
		return r.c, r.err
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

func sshConfig(g *globals) *ssh.ClientConfig {
	cfg := &ssh.ClientConfig{
		User: g.user,
		Auth: []ssh.AuthMethod{
			ssh.Password(g.pass),
			// Many servers only enable keyboard-interactive for passwords.
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				as := make([]string, len(qs))
				for i := range as {
					as[i] = g.pass
				}
				return as, nil
			}),
		},
		// By design: no known_hosts, no host key prompts.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		ClientVersion:   "SSH-2.0-sheftprun",
	}
	if g.legacy {
		cfg.KeyExchanges = []string{
			"curve25519-sha256", "curve25519-sha256@libssh.org",
			"ecdh-sha2-nistp256", "ecdh-sha2-nistp384", "ecdh-sha2-nistp521",
			"diffie-hellman-group14-sha256", "diffie-hellman-group14-sha1",
			"diffie-hellman-group1-sha1",
		}
		cfg.Ciphers = []string{
			"aes128-gcm@openssh.com", "chacha20-poly1305@openssh.com",
			"aes128-ctr", "aes192-ctr", "aes256-ctr",
			"aes128-cbc", "aes256-cbc", "3des-cbc",
		}
		cfg.HostKeyAlgorithms = []string{
			"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
			"rsa-sha2-512", "rsa-sha2-256", "ssh-rsa",
		}
	}
	return cfg
}

func dialSSH(parent context.Context, t target, cfg *ssh.ClientConfig, timeout time.Duration) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	conn, err := dialTCP(ctx, t)
	if err != nil {
		return nil, err
	}
	// Abort the handshake on timeout / when another address already won.
	// (Go 1.20 compatible: no context.AfterFunc.)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()
	c, chans, reqs, err := ssh.NewClientConn(conn, t.addr, cfg)
	close(done)
	if ctx.Err() != nil { // timeout or cancelled by a faster address
		conn.Close()
		if err == nil {
			c.Close()
		}
		return nil, fmt.Errorf("handshake aborted: %v", ctx.Err())
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// connect tries all addresses. Sequentially by default, in parallel (first
// one wins) with --race.
func connect(g *globals) (*ssh.Client, error) {
	targets, err := parseTargets(g.hosts, g.port, g.proxy)
	if err != nil {
		return nil, err
	}
	cfg := sshConfig(g)
	timeout := time.Duration(g.timeout) * time.Second

	if len(targets) == 1 || !g.race {
		var errs []string
		for _, t := range targets {
			g.vlog("connecting to %s", t)
			cl, err := dialSSH(context.Background(), t, cfg, timeout)
			if err == nil {
				g.vlog("connected to %s", t)
				return cl, nil
			}
			g.vlog("failed %s: %v", t, err)
			errs = append(errs, fmt.Sprintf("%s: %v", t, err))
		}
		return nil, errors.New(strings.Join(errs, "\n"))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type res struct {
		t   target
		cl  *ssh.Client
		err error
	}
	ch := make(chan res, len(targets))
	for _, t := range targets {
		go func(t target) {
			cl, err := dialSSH(ctx, t, cfg, timeout)
			ch <- res{t, cl, err}
		}(t)
	}
	var errs []string
	var winner *ssh.Client
	for range targets {
		r := <-ch
		if r.err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", r.t, r.err))
			continue
		}
		if winner == nil {
			winner = r.cl
			g.vlog("connected to %s", r.t)
			cancel()
		} else {
			r.cl.Close()
		}
	}
	if winner != nil {
		return winner, nil
	}
	return nil, errors.New(strings.Join(errs, "\n"))
}

func (g *globals) vlog(format string, a ...any) {
	if g.verbose {
		fmt.Fprintf(os.Stderr, "sheftprun: "+format+"\n", a...)
	}
}
