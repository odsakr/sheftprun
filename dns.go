package main

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Android (and some other stripped-down Linux environments) has no
// /etc/resolv.conf, so Go's pure resolver would fall back to 127.0.0.1:53 and
// every hostname lookup would fail. When the file is missing we install a
// resolver that talks to explicit nameservers instead.
//
// Order of nameserver sources:
//  1. SHEFTPRUN_DNS=ip[,ip...]
//  2. $PREFIX/etc/resolv.conf (Termux)
//  3. built-in public resolvers
func init() {
	if runtime.GOOS == "windows" {
		return
	}
	if _, err := os.Stat("/etc/resolv.conf"); err == nil && os.Getenv("SHEFTPRUN_DNS") == "" {
		return
	}
	servers := dnsServers()
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			var lastErr error
			for _, s := range servers {
				c, err := d.DialContext(ctx, network, s)
				if err == nil {
					return c, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
}

func dnsServers() []string {
	var out []string
	add := func(ip string) {
		ip = strings.TrimSpace(ip)
		if ip == "" {
			return
		}
		if _, _, err := net.SplitHostPort(ip); err != nil {
			if strings.Contains(ip, ":") { // bare IPv6
				ip = "[" + ip + "]"
			}
			ip += ":53"
		}
		out = append(out, ip)
	}
	if v := os.Getenv("SHEFTPRUN_DNS"); v != "" {
		for _, s := range strings.Split(v, ",") {
			add(s)
		}
	}
	if prefix := os.Getenv("PREFIX"); prefix != "" {
		if f, err := os.Open(filepath.Join(prefix, "etc", "resolv.conf")); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				fields := strings.Fields(sc.Text())
				if len(fields) >= 2 && fields[0] == "nameserver" {
					add(fields[1])
				}
			}
			f.Close()
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "9.9.9.9"} {
		add(s)
	}
	return out
}
