# sheftprun

**One static, self-contained binary to run remote SSH commands and move files over SSH — from scripts, cron and very minimal systems. Password auth, zero prompts, zero setup.**

[Русская версия](README.ru.md) · [Releases](https://github.com/odsakr/sheftprun/releases) · current version: **0.1**

```sh
sheftprun -H 192.0.2.10:2222 -u admin -p 'S3cret!pw' exec 'df -h /'
```

No `known_hosts`, no key files, no "are you sure you want to continue connecting (yes/no)?", no
"file exists, overwrite?". You type one command; it connects, does the job, prints the result into
your local shell / script / file and exits with a meaningful exit code.

Built for Android first (arm64 and 32-bit arm; works in Termux and plain `adb shell`), then linux and
windows with identical syntax.

---

## Contents

1. [Features](#features) · 2. [Install](#install) · 3. [Synopsis](#synopsis) · 4. [Connection options](#connection-options)
5. [Addresses, ports, failover](#addresses-ports-failover) · 6. [SOCKS5 proxy](#socks5-proxy) · 7. [Commands](#commands)
8. [Overwrite, recursion, masks](#overwrite-recursion-and-masks) · 9. [Environment](#environment-variables) · 10. [Exit codes](#exit-codes)
11. [Practical examples](#practical-examples) · 12. [Security](#security-notes) · 13. [Limitations](#limitations) · 14. [Build and releases](#building-versions-releases)

---

## Features

* **Run commands**; stdout/stderr arrive in your local shell, pipes and redirects. The remote exit code
  becomes the local exit code. Output is binary-safe (`exec 'cat photo.jpg' > photo.jpg` works).
* **Files and folders**: upload, download, delete, rename/move, copy, `chmod`, `chown`, `mkdir -p`,
  list, existence check. Recursive with `-r`.
* **Masks** (`*.log`, `backup-??.tar.gz`, `img[0-9].png`) for upload, download, delete, move, copy,
  chmod and chown.
* **Overwrite switch `-f`**: replace existing files/folders without confirmation. Without it an
  existing target is reported as an error and skipped — nothing ever asks a question.
* **Server-side `mv` / `cp`**: rename, move, copy between folders **on the remote host**; nothing is
  downloaded to your device.
* **Several addresses for one server** (same login/password): sequential failover or parallel `--race`.
  Each address can have its own port and its own SOCKS5 proxy.
* **SOCKS5** with optional username/password: one proxy for all addresses or a personal one per address.
* **Works without SFTP**: if the server has no SFTP subsystem (dropbear, busybox, restricted boxes)
  sheftprun automatically falls back to plain shell commands (`cat`, `ls`, `mkdir`, `rm`).
* **Tiny and static**: ~4 MB, no libc, no runtime, no dependencies. Built-in DNS fallback for systems
  without `/etc/resolv.conf` (Android).
* **Old devices**: `--legacy` re-enables `ssh-rsa`, DH group1/14-sha1 and CBC ciphers for ancient
  routers and embedded boards.

---

## Install

Download the binary for your platform from the [latest release](https://github.com/odsakr/sheftprun/releases/latest)
(every release also contains `SHA256SUMS`):

| file | for |
|---|---|
| `sheftprun-android-arm64` | 64-bit Android (`uname -m` → `aarch64`) |
| `sheftprun-android-arm` | 32-bit Android (`uname -m` → `armv7l` / `armv8l`) |

The newest build of the `main` branch is also committed to [`releases/`](releases/).

**Android via adb** (no root needed):

```sh
adb push sheftprun-android-arm64 /data/local/tmp/sheftprun
adb shell chmod 755 /data/local/tmp/sheftprun
adb shell /data/local/tmp/sheftprun version
```

**Termux:**

```sh
cp sheftprun-android-arm64 $PREFIX/bin/sheftprun && chmod 755 $PREFIX/bin/sheftprun
sheftprun version
```

> `/sdcard` is mounted `noexec` on most Androids — copy the binary to `/data/local/tmp` (adb) or
> Termux's `$PREFIX/bin` before running it.

---

## Synopsis

```
sheftprun [options] COMMAND [arguments]
```

Options may be written **before or after** the command name — these two lines are identical:

```sh
sheftprun -H 192.0.2.10 -u admin -p 'pw' put -f app.bin /opt/app/
sheftprun put -f -H 192.0.2.10 -u admin -p 'pw' app.bin /opt/app/
```

For `exec`, everything after the first word of the remote command belongs to the remote command:

```sh
sheftprun -H h -u u -p p exec ls -la /tmp      # remote runs:  ls -la /tmp
```

Always use single quotes around passwords and around remote commands that contain `;`, `|`, `>`, `$`
or `*` — otherwise **your local shell** interprets them first.

---

## Connection options

| option | meaning | default |
|---|---|---|
| `-H`, `--host LIST` | server address(es), comma separated: `host[:port][+PROXY],...` | `$SHEFTPRUN_HOST` |
| `-u`, `--user NAME` | login | `$SHEFTPRUN_USER` |
| `-p`, `--pass PASS` | password | `$SHEFTPRUN_PASS` |
| `-P`, `--port N` | default port for addresses that do not have one | `22` |
| `-x`, `--proxy URL` | SOCKS5 proxy for every address without its own proxy | `$SHEFTPRUN_PROXY` |
| `--proxy-auth USER:PASS` | login/password for `--proxy` (alternative to putting them into the URL) | `$SHEFTPRUN_PROXY_AUTH` |
| `-t`, `--timeout SEC` | connect + SSH handshake timeout **per address** | `10` |
| `--race` | dial all addresses at once, use the first that works | off (sequential) |
| `--no-sftp` | never use SFTP, only shell commands | off (SFTP when available) |
| `--legacy` | additionally allow old algorithms (below) | off |
| `-v`, `--verbose` | log connection attempts, backend and transferred files to **stderr** | off |

Authentication: `password` and `keyboard-interactive` (answered with the same password) are both tried,
which covers practically every password-only server.

`--legacy` adds: key exchange `diffie-hellman-group14-sha1`, `diffie-hellman-group1-sha1`; ciphers
`aes128-cbc`, `aes256-cbc`, `3des-cbc`; host key `ssh-rsa`.

Host keys are **never** checked or stored (see [Security notes](#security-notes)).

---

## Addresses, ports, failover

`-H` takes one or more addresses separated by commas. All of them are **the same server** (same login
and password) reachable through different channels: public IP, LAN IP, VPN IP, another port-forward,
another provider. An item looks like:

```
host                      # port from -P (22 by default)
host:2222                 # non-standard port
203.0.113.7:50022
[2001:db8::10]:2222       # IPv6 needs brackets when a port is given
server.example.org
host:2222+socks5://user:pass@127.0.0.1:1080     # this address through its own proxy
```

**Sequential (default):** addresses are tried in the order written. An address that refuses, times out
(`-t`) or fails authentication is skipped and the next one is tried. The command runs on the first
address that connects.

**Parallel (`--race`):** all addresses are dialed at the same moment; the first that completes the SSH
login wins, the others are cancelled. Use it when the first address in the list is often dead and a
timeout per attempt would be too slow.

The command is executed only on the single connection that was established — never twice.

---

## SOCKS5 proxy

* **One proxy for everything:** `-x 127.0.0.1:1080` or `-x socks5://user:pass@127.0.0.1:1080`.
* **Credentials separately:** `-x 127.0.0.1:1080 --proxy-auth user:pass` — convenient when the password
  contains characters that are awkward in a URL (no encoding needed here).
* **Per address:** `-H 'a.example.org+socks5://u:p@127.0.0.1:1080,b.example.org'`. An address with its own
  proxy ignores `-x`; addresses without one use `-x` if given, otherwise connect directly.
* Accepted forms: `host:port`, `socks5://[user:pass@]host:port`, `socks5h://...` (equivalent — the
  target host name is always resolved by the proxy).
* Special characters in a **URL** password must be percent-encoded: `@`→`%40`, `:`→`%3A`, `/`→`%2F`,
  `+`→`%2B`, `%`→`%25`.
* Proxy passwords are masked as `***` in `-v` logs.

---

## Commands

### `exec [-i] COMMAND...`
Run a command on the server. stdout and stderr stay separate (use `2>&1` locally for both). The exit code
of `sheftprun` is the remote command's exit code. Arguments are joined with spaces and handed to the
remote shell, so quote accordingly. `-i` forwards your local stdin to the remote command
(`echo data | sheftprun ... exec -i 'cat > /tmp/x'`); without `-i` stdin is not touched.

### `put [-r] [-f] LOCAL... REMOTE`
Upload. Several sources and masks in local names are allowed (normally your shell expands them;
sheftprun expands them itself if the shell did not, e.g. a quoted `'*.log'`).
* One source → `REMOTE` is the target file name, **or** a directory if it exists / ends with `/`
  (then the file is placed inside it).
* Several sources → `REMOTE` is a directory (created if missing).
* Directories need `-r`. An existing remote directory is merged into, never wiped.
* Permission bits (e.g. the executable bit) are preserved; modification times too (SFTP backend).

### `get [-r] [-f] REMOTE... LOCAL`
Download. Masks in `REMOTE` (`*`, `?`, `[...]`) are evaluated **on the server**, so quote them locally:
`get '/var/log/*.gz' ./logs/`. Same target rules as `put`.

### `rm [-r] [-f] REMOTE...`
Delete files; masks allowed. Directories need `-r`. `-f` ignores paths/masks that match nothing.
Safety: `/`, `.`, `..` and the home directory are always refused.

### `mv [-f] SRC... DST` / `cp [-f] SRC... DST`
Move/rename or copy **on the server** — the data never travels to your device. Masks allowed in `SRC`.
With several sources `DST` must be a directory (created if missing). `cp` copies directories
recursively and keeps attributes (`cp -a`). Without `-f` an existing target is an error; with `-f` it
is replaced.

### `chmod [-r] MODE PATH...` / `chown [-r] OWNER[:GROUP] PATH...`
Change permissions / ownership; masks allowed, `-r` is recursive. `MODE` is octal (`644`, `0755`) or
symbolic (`u+x`, `go-w`, `a=rX`) and is validated before it is sent. `chown` accepts `user`,
`user:group`, `:group` and numeric ids. Your login must be allowed to do it.

### `mkdir PATH...`
Create directories with parents (`mkdir -p`); no error if they already exist.

### `ls [-l] [PATH...]`
List a directory or file (default: the home directory). `-l` adds mode, size and date (in shell
fallback mode directory entries have no size/date).

### `exists PATH...`
Prints nothing; exits `0` if **all** paths exist, `1` otherwise. Masks allowed. Meant for scripts.

### `version`, `help`
Print the version / the built-in help.

A leading `~` in any remote path means the home directory of the login on the server.

---

## Overwrite, recursion and masks

| situation | without `-f` | with `-f` |
|---|---|---|
| target file exists (`put`, `get`, `mv`, `cp`) | error, item skipped, final exit code `1` | replaced |
| target is a directory but the source is a file (or vice versa) | error, skipped | old target removed and replaced |
| `rm` path/mask matches nothing | error | silently ignored |

`-r` (also `-R`, `--recursive`) enables recursion for `put`, `get`, `rm`, `chmod`, `chown`. Operations on
several items continue after an error on one of them; the final exit code is `1` if anything failed.

Mask characters: `*` any sequence, `?` one character, `[abc]` / `[0-9]` a character class. Remote masks
are evaluated by the SFTP server (or the remote shell in fallback mode), local masks locally.

---

## Environment variables

| variable | same as |
|---|---|
| `SHEFTPRUN_HOST` | `-H` |
| `SHEFTPRUN_USER` | `-u` |
| `SHEFTPRUN_PASS` | `-p` |
| `SHEFTPRUN_PORT` | `-P` |
| `SHEFTPRUN_PROXY` | `-x` |
| `SHEFTPRUN_PROXY_AUTH` | `--proxy-auth` |
| `SHEFTPRUN_NOSFTP` | `--no-sftp` (any non-empty value) |
| `SHEFTPRUN_DNS` | comma-separated DNS servers for systems without `/etc/resolv.conf` |

Command-line options override the environment. `SHEFTPRUN_PASS` keeps the password out of the process
list (`ps`).

---

## Exit codes

| code | meaning |
|---|---|
| `0` | success |
| remote code | `exec`: whatever the remote command returned |
| `1` | a file operation failed (or `exists` found a missing path) |
| `2` | wrong usage (unknown command, missing login, …) |
| `255` | could not connect / authenticate / start a session on any address |

---

## Practical examples

All hosts, logins and passwords are made up (addresses come from the documentation ranges
`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`).

### 1. A command on a non-standard SSH port

```sh
sheftprun -H 192.0.2.10:2222 -u admin -p 'Tr0ub4dor&3' exec 'uptime; df -h /'
```

### 2. Result straight into a file; exit code in a script

```sh
sheftprun -H 192.0.2.10:2222 -u admin -p 'Tr0ub4dor&3' exec 'journalctl -u nginx --since today' > nginx-today.log

if sheftprun -H 192.0.2.10:2222 -u admin -p 'Tr0ub4dor&3' exec 'systemctl is-active --quiet nginx'; then
  echo "nginx is up"
else
  echo "nginx is DOWN (exit code $?)"
fi
```

### 3. Deploy a new build: upload with overwrite, permissions, restart

```sh
export SHEFTPRUN_HOST=198.51.100.20:2200 SHEFTPRUN_USER=deploy SHEFTPRUN_PASS='Qw3rty!Zx9'

sheftprun put -f build/myapp /opt/myapp/bin/myapp
sheftprun chmod 755 /opt/myapp/bin/myapp
sheftprun chown myapp:myapp /opt/myapp/bin/myapp
sheftprun exec 'sudo systemctl restart myapp && systemctl is-active myapp'
```

### 4. Upload a folder and a set of files by mask

```sh
# creates /var/www/site (merged into if it already exists), overwriting changed files
sheftprun -H web1.example.net:8022 -u www -p 'Pa55-w0rd' put -r -f ./site /var/www/
# masks: all .js and .css files into one remote folder
sheftprun -H web1.example.net:8022 -u www -p 'Pa55-w0rd' put -f 'dist/*.js' 'dist/*.css' /var/www/site/assets/
```

### 5. Download logs by mask, then delete them on the server

```sh
sheftprun -H 203.0.113.55:22022 -u ops -p 'L0gs&More' get '/var/log/nginx/*.log.[0-9].gz' ./logs/
sheftprun -H 203.0.113.55:22022 -u ops -p 'L0gs&More' rm -f '/var/log/nginx/*.log.[0-9].gz'
```

### 6. Server-side copy / move: back up a config, replace it, roll back on failure

```sh
s() { sheftprun -H 192.0.2.30:2222 -u root -p 'R00t#Pass' "$@"; }

s cp -f /etc/nginx/nginx.conf /etc/nginx/nginx.conf.bak      # copy on the server, nothing downloaded
s put -f nginx.conf /etc/nginx/nginx.conf
s exec 'nginx -t' || s mv -f /etc/nginx/nginx.conf.bak /etc/nginx/nginx.conf   # roll back
s mv '/srv/incoming/*.csv' /srv/archive/2026-12/             # move by mask into a folder
```

### 7. One server, three channels: failover across ports and networks

The same box is reachable via its public IP, its LAN address and a port-forward at another provider.
The first address that works is used:

```sh
sheftprun -H 203.0.113.7:22,10.8.0.7:22,198.51.100.4:50022 -u backup -p 'B4ckup!Key' -t 5 -v \
  exec 'hostname && date'
```

### 8. Fast failover with `--race` (do not wait for dead channels)

```sh
sheftprun --race -H 203.0.113.7:2222,10.8.0.7,198.51.100.4:50022 -u backup -p 'B4ckup!Key' \
  get -r /srv/backups/daily ./daily/
```

### 9. Everything through one SOCKS5 proxy with a login

```sh
sheftprun -H 10.20.30.40:22 -u admin -p 'In7ernal!' \
  -x 127.0.0.1:1080 --proxy-auth tunneluser:'Pr0xy P@ss' \
  exec 'cat /etc/os-release'
```

### 10. A personal proxy per address, mixed with a direct one

The first channel goes through a proxy in the office, the second is direct on a non-standard port:

```sh
sheftprun -H '10.20.30.40:22+socks5://px:Pr0xyPw@192.0.2.99:1080,198.51.100.8:40022' \
  -u admin -p 'In7ernal!' exec 'whoami; hostname'
```

### 11. Many servers from a script (same login, different ports)

```sh
export SHEFTPRUN_USER=ops SHEFTPRUN_PASS='F1eet#Pass'
for h in 192.0.2.41:2201 192.0.2.42:2202 192.0.2.43:2203; do
  echo "== $h"
  sheftprun -H "$h" -t 5 exec 'uname -r; uptime -p' || echo "   failed ($?)"
done
```

### 12. An old router: legacy crypto, no SFTP, odd port

A router with ancient dropbear: only `ssh-rsa` and CBC ciphers, no SFTP subsystem. sheftprun falls back
to shell commands for file transfer by itself:

```sh
sheftprun --legacy -H 192.0.2.1:2022 -u admin -p 'r0uter-pw' put -f firewall.rules /etc/firewall.user
sheftprun --legacy -H 192.0.2.1:2022 -u admin -p 'r0uter-pw' get /etc/config/network ./router-backup/
sheftprun --legacy -H 192.0.2.1:2022 -u admin -p 'r0uter-pw' exists /etc/firewall.user && echo present
```

### 13. Bonus: run it on Android over adb

```sh
adb push sheftprun-android-arm64 /data/local/tmp/sheftprun && adb shell chmod 755 /data/local/tmp/sheftprun
adb shell '/data/local/tmp/sheftprun -H 192.0.2.10:2222 -u admin -p "Tr0ub4dor&3" exec uptime'
```

---

## Security notes

* **Host keys are not verified**, on purpose, for zero-touch use. This removes protection against a
  man-in-the-middle: use it on networks you trust (LAN, VPN) or through a proxy you control.
* A password on the command line is visible to other local users via `ps` and lands in shell history.
  On shared machines prefer `SHEFTPRUN_PASS`.
* Passwords travel only inside the encrypted SSH channel.
* Only password authentication is implemented, by design: no key files, no agent.

## Limitations

* SOCKS5 only (no HTTP CONNECT, no ProxyJump).
* No interactive sessions / PTY: `exec` runs without a terminal, so `sudo` must be `NOPASSWD` or use
  `sudo -S` with `exec -i`.
* Shell fallback mode (no SFTP) needs `cat`, `ls`, `mkdir`, `rm`, `chmod`, `wc`, `cut` on the server
  (all present in busybox). It does not preserve modification times, shows no sizes in `ls -l`
  listings, and transfers use a single stream.
* File names containing a newline are not supported in remote mask expansion.

---

## Building, versions, releases

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=0.1.0" -o sheftprun .
# 32-bit ARM:   GOARCH=arm GOARM=7
```

Go 1.22+. Dependencies: `golang.org/x/crypto/ssh`, `github.com/pkg/sftp`, `golang.org/x/net/proxy`.

**Versioning** follows [SemVer](https://semver.org): `vMAJOR.MINOR.PATCH`. The 0.x series is pre-1.0 —
options may still change between minor versions; every change is listed in the release notes.

**Automation (GitHub Actions):**

* push to `main` → builds all targets and commits the fresh binaries to [`releases/`](releases/)
  (version string `dev-<commit>`), with `SHA256SUMS`;
* push of a tag `vX.Y.Z` → builds with that version embedded (`sheftprun version`) and publishes a
  GitHub Release with every binary and `SHA256SUMS` attached.

Roadmap: linux (amd64, arm64, arm) and windows (amd64, 386) builds with the same syntax.
