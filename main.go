package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
)

var version = "dev"

type globals struct {
	hosts, user, pass, proxy, proxyAuth string
	port, timeout                       int
	race, legacy, verbose, noSFTP       bool
	// per-command switches
	rec, force, stdin, long bool
	// self-install
	install, uninstall bool
	installDir         string
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// bind registers all flags. Current values are used as defaults, so the same
// globals can be bound to several FlagSets (before and after the command).
func bind(fs *flag.FlagSet, g *globals) {
	fs.StringVar(&g.hosts, "H", g.hosts, "")
	fs.StringVar(&g.hosts, "host", g.hosts, "")
	fs.StringVar(&g.user, "u", g.user, "")
	fs.StringVar(&g.user, "user", g.user, "")
	fs.StringVar(&g.pass, "p", g.pass, "")
	fs.StringVar(&g.pass, "pass", g.pass, "")
	fs.IntVar(&g.port, "P", g.port, "")
	fs.IntVar(&g.port, "port", g.port, "")
	fs.StringVar(&g.proxy, "x", g.proxy, "")
	fs.StringVar(&g.proxy, "proxy", g.proxy, "")
	fs.StringVar(&g.proxyAuth, "proxy-auth", g.proxyAuth, "")
	fs.IntVar(&g.timeout, "t", g.timeout, "")
	fs.IntVar(&g.timeout, "timeout", g.timeout, "")
	fs.BoolVar(&g.race, "race", g.race, "")
	fs.BoolVar(&g.legacy, "legacy", g.legacy, "")
	fs.BoolVar(&g.noSFTP, "no-sftp", g.noSFTP, "")
	fs.BoolVar(&g.install, "install", g.install, "")
	fs.BoolVar(&g.uninstall, "uninstall", g.uninstall, "")
	fs.StringVar(&g.installDir, "install-dir", g.installDir, "")
	fs.BoolVar(&g.verbose, "v", g.verbose, "")
	fs.BoolVar(&g.verbose, "verbose", g.verbose, "")
}

func bindCmd(fs *flag.FlagSet, g *globals) {
	fs.BoolVar(&g.rec, "r", g.rec, "")
	fs.BoolVar(&g.rec, "R", g.rec, "")
	fs.BoolVar(&g.rec, "recursive", g.rec, "")
	fs.BoolVar(&g.force, "f", g.force, "")
	fs.BoolVar(&g.force, "force", g.force, "")
	fs.BoolVar(&g.stdin, "i", g.stdin, "")
	fs.BoolVar(&g.long, "l", g.long, "")
}

const usageText = `sheftprun ` + "%s" + ` - non-interactive SSH/SFTP client for scripts (password auth, SOCKS5, failover)

USAGE
  sheftprun [options] COMMAND [args]

OPTIONS (may be placed before or after COMMAND)
  -H, --host LIST     server address(es), comma separated: host[:port][+PROXY],...
                      several addresses = several channels to the SAME server
                      (tried in order; first that works is used)
  -u, --user NAME     login
  -p, --pass PASS     password
  -P, --port N        default port for addresses without one (default 22)
  -x, --proxy URL     SOCKS5 proxy for all addresses without their own:
                      host:port | socks5://[user:pass@]host:port
      --proxy-auth U:P  login:password for --proxy (if not in the URL)
  -t, --timeout SEC   connect+handshake timeout per address (default 10)
      --race          try all addresses in parallel, first success wins
      --no-sftp       never use SFTP, only shell commands (cat/ls/mkdir/rm...);
                      this is also the automatic fallback if the server has no SFTP
      --legacy        also allow old algorithms (ssh-rsa, DH group1/14-sha1, CBC)
      --install       copy this binary into the system PATH and exit
                      (Windows: Program Files\sheftprun + system PATH, or per-user
                      if not elevated; Linux: /usr/local/bin as root, else
                      ~/.local/bin; Termux: $PREFIX/bin; Android: /data/local/tmp)
      --uninstall     remove what --install did
      --install-dir D use directory D for --install / --uninstall
  -v, --verbose       log connection attempts and transferred files to stderr

  Defaults can come from env: SHEFTPRUN_HOST, SHEFTPRUN_USER, SHEFTPRUN_PASS,
  SHEFTPRUN_PORT, SHEFTPRUN_PROXY, SHEFTPRUN_PROXY_AUTH.
  Host keys are never checked or stored; nothing ever asks a question.

COMMANDS
  exec [-i] CMD...          run a command; stdout/stderr go to ours, exit code is
                            the remote exit code. -i forwards local stdin.
  put  [-r] [-f] LOCAL... REMOTE   upload (masks: *.log), -r directories
  get  [-r] [-f] REMOTE... LOCAL   download (masks on the server: /var/log/*.gz)
  rm   [-r] [-f] REMOTE...         delete (masks); -f ignores missing paths
  mv   [-f] SRC... DST             move/rename on the server (no download)
  cp   [-f] SRC... DST             copy on the server (no download), dirs ok
  chmod [-r] MODE REMOTE...        e.g. 755, u+x (masks ok)
  chown [-r] OWNER[:GROUP] REMOTE...
  mkdir REMOTE...                  like mkdir -p
  ls   [-l] [REMOTE...]            list
  exists REMOTE...                 exit 0 if all exist, 1 otherwise
  version

  -f means "overwrite without asking". Without it an existing target is reported
  as an error (exit 1) and skipped. -r (or -R) = recursive.
  A leading ~ in remote paths is the server home directory.

EXIT CODES  exec: remote code | 255 connection/SSH error | 1 other failures | 2 usage

EXAMPLES
  sheftprun -H 10.0.0.5 -u root -p secret exec uname -a
  sheftprun -H a.example.com,b.example.com:2222 -u root -p secret put -f app.bin /usr/local/bin/app
  sheftprun -H 10.0.0.5+socks5://u:p@127.0.0.1:1080,10.0.0.6 -u root -p secret get /var/log/*.log ./logs/
  sheftprun -H h -u u -p p -x 127.0.0.1:1080 mv -f /tmp/new.conf /etc/app.conf
`

func usage() { fmt.Fprintf(os.Stderr, usageText, version) }

func main() {
	flush := setupConsole()
	code := run()
	flush()
	os.Exit(code)
}

func run() int {
	g := &globals{
		hosts:     envOr("SHEFTPRUN_HOST", ""),
		user:      envOr("SHEFTPRUN_USER", ""),
		pass:      envOr("SHEFTPRUN_PASS", ""),
		proxy:     envOr("SHEFTPRUN_PROXY", ""),
		proxyAuth: envOr("SHEFTPRUN_PROXY_AUTH", ""),
		port:      22,
		timeout:   10,
	}
	g.noSFTP = os.Getenv("SHEFTPRUN_NOSFTP") != ""
	if v := os.Getenv("SHEFTPRUN_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			g.port = n
		}
	}

	fs := flag.NewFlagSet("sheftprun", flag.ContinueOnError)
	fs.Usage = usage
	bind(fs, g)
	if err := fs.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if g.install || g.uninstall {
		if g.uninstall {
			return doUninstall(g.installDir)
		}
		return doInstall(g.installDir)
	}
	args := fs.Args()
	if len(args) == 0 {
		usage()
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version", "-version", "--version":
		fmt.Printf("sheftprun %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return 0
	case "help":
		usage()
		return 0
	}

	cfs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	cfs.Usage = usage
	bind(cfs, g)
	bindCmd(cfs, g)
	if err := cfs.Parse(rest); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	rest = cfs.Args()

	switch cmd {
	case "exec", "put", "get", "rm", "mv", "cp", "chmod", "chown", "mkdir", "ls", "exists":
	default:
		fmt.Fprintf(os.Stderr, "sheftprun: unknown command %q (try: sheftprun help)\n", cmd)
		return 2
	}
	if cmd == "exec" && len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "sheftprun: exec: no command given")
		return 2
	}
	if g.user == "" {
		fmt.Fprintln(os.Stderr, "sheftprun: no login given (-u)")
		return 2
	}
	// credentials for the global proxy given separately
	if g.proxy != "" && g.proxyAuth != "" && !strings.Contains(g.proxy, "@") {
		p := strings.TrimPrefix(strings.TrimPrefix(g.proxy, "socks5h://"), "socks5://")
		pu, pp, _ := strings.Cut(g.proxyAuth, ":")
		g.proxy = "socks5://" + url.UserPassword(pu, pp).String() + "@" + p
	}

	cl, err := connect(g)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sheftprun: connection failed:\n%v\n", err)
		return 255
	}
	r := &runner{g: g, cl: cl}
	defer r.close()

	if cmd == "exec" {
		return r.execStream(strings.Join(rest, " "), g.stdin)
	}
	if _, err := r.fsys(); err != nil {
		fmt.Fprintf(os.Stderr, "sheftprun: %v\n", err)
		return 255
	}

	switch cmd {
	case "put":
		r.put(rest)
	case "get":
		r.get(rest)
	case "rm":
		r.rm(rest)
	case "mv", "cp":
		r.mvcp(cmd, rest)
	case "chmod", "chown":
		r.chperm(cmd, rest)
	case "mkdir":
		r.mkdir(rest)
	case "ls":
		r.ls(rest)
	case "exists":
		r.exists(rest)
	}
	if r.failed > 0 {
		return 1
	}
	return 0
}
