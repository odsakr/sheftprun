# sheftprun

One static, self-contained binary for running remote SSH commands and moving
files over SFTP from scripts — **password auth, no prompts, no known_hosts**.

Phase 1: Android (arm64 / armv7). Phase 2: linux + windows with the same syntax.

```
sheftprun -H HOSTS -u USER -p PASS [-x SOCKS5] COMMAND ...
```

* `-H a,b:2222,c` — several addresses of the **same** server (login/password shared).
  They are tried in order; `--race` tries all at once and keeps the first that answers.
* `-x host:port` / `socks5://user:pass@host:port` — SOCKS5 for all addresses.
  Per address: `-H 10.0.0.5+socks5://u:p@127.0.0.1:1080,10.0.0.6`.
* `-f` overwrite without asking (otherwise an existing target is an error), `-r` recursive.

| command | what it does |
|---|---|
| `exec CMD...` | run on the server; stdout/stderr → ours; exit code = remote exit code (`-i` forwards stdin) |
| `put [-r] [-f] LOCAL... REMOTE` | upload, masks (`*.log`) |
| `get [-r] [-f] REMOTE... LOCAL` | download, masks evaluated on the server |
| `rm [-r] [-f] REMOTE...` | delete, masks |
| `mv` / `cp [-f] SRC... DST` | rename/move/copy **on the server**, nothing downloaded |
| `chmod [-r] MODE PATH...` / `chown [-r] USER[:GROUP] PATH...` | permissions, masks |
| `mkdir`, `ls [-l]`, `exists` | helpers (`exists` → exit code 0/1) |

Env defaults: `SHEFTPRUN_HOST`, `SHEFTPRUN_USER`, `SHEFTPRUN_PASS`, `SHEFTPRUN_PORT`,
`SHEFTPRUN_PROXY`, `SHEFTPRUN_PROXY_AUTH`.

Notes
* Host keys are **not verified** (by design, for zero-touch use). Don't use over hostile networks.
* Android has no `/etc/resolv.conf`; the built-in DNS fallback uses `SHEFTPRUN_DNS`,
  Termux's `$PREFIX/etc/resolv.conf`, then 8.8.8.8 / 1.1.1.1 / 9.9.9.9.
* Files: SFTP is used when the server has it; otherwise (dropbear/busybox, restricted boxes)
  sheftprun automatically falls back to plain shell commands (`cat`, `ls`, `mkdir`, `rm`).
  Force it with `--no-sftp`. In fallback mode `ls -l` shows no sizes and mtimes are not preserved.
* `--legacy` enables old algorithms (ssh-rsa, DH group1/14-sha1, CBC) for ancient routers.
* File transfer needs the server's SFTP subsystem.

Build: `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" .`
(GitHub Actions does this on every push; binaries land in `releases/`.)
