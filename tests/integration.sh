#!/bin/bash
# Integration tests: real sshd (with and without SFTP) + SOCKS5 proxy with auth.
# usage: tests/integration.sh /path/to/sheftprun   (needs root or sudo, openssh-server, python3)
BIN=${1:?usage: integration.sh BINARY}
BIN=$(readlink -f "$BIN")
HERE=$(cd "$(dirname "$0")" && pwd)
SUDO=""; [ "$(id -u)" -ne 0 ] && SUDO=sudo
W=$(mktemp -d); H=/home/tester; PW='p@ss:w0rd!'
pass=0; fail=0
ok(){ if [ "$1" = "$2" ]; then pass=$((pass+1)); echo "PASS $3"; else fail=$((fail+1)); echo "FAIL $3 (got '$1' want '$2')"; fi; }

cleanup(){ for f in $W/pid-*; do [ -f "$f" ] && $SUDO kill "$(cat "$f")" 2>/dev/null; done; [ -n "$SOCKS_PID" ] && kill $SOCKS_PID 2>/dev/null; true; }
trap cleanup EXIT

# ---- environment
id tester >/dev/null 2>&1 || $SUDO useradd -m -s /bin/bash tester
echo "tester:$PW" | $SUDO chpasswd
$SUDO mkdir -p /run/sshd
ssh-keygen -q -t ed25519 -N '' -f $W/hk
mkcfg(){ # port withsftp
cat > $W/sshd-$1.conf <<EOF
Port $1
ListenAddress 127.0.0.1
HostKey $W/hk
PasswordAuthentication yes
KbdInteractiveAuthentication no
UsePAM no
PermitRootLogin no
PidFile $W/pid-$1
EOF
[ "$2" = yes ] && echo "Subsystem sftp internal-sftp" >> $W/sshd-$1.conf
$SUDO chmod 644 $W/hk.pub; $SUDO /usr/sbin/sshd -f $W/sshd-$1.conf -E $W/sshd-$1.log
}
mkcfg 2222 yes
mkcfg 2223 no
python3 $HERE/socks5.py 1080 >$W/socks.log 2>&1 & SOCKS_PID=$!
sleep 1.5

suite(){ # port label [extra env]
  local PORT=$1 LABEL=$2
  S="$BIN -H 127.0.0.1:$PORT -u tester -p $PW"
  echo "=== suite: $LABEL"
  rm -rf $W/w && mkdir -p $W/w/src/sub $W/w/out && cd $W/w
  echo A > src/a.log; echo B > src/b.log; echo C > src/c.txt; echo D > src/sub/d.log
  printf '#!/bin/sh\necho run\n' > src/run.sh; chmod 755 src/run.sh
  $S rm -r -f $H/t 2>/dev/null
  $S mkdir $H/t/deep; ok $? 0 "[$LABEL] mkdir -p"
  $S put src/a.log src/b.log $H/t/deep/; ok "$($S exec 'ls ~/t/deep | tr "\n" " "')" "a.log b.log " "[$LABEL] put multi to dir"
  $S put src/a.log $H/t/deep/a.log 2>/dev/null; ok $? 1 "[$LABEL] put existing w/o -f fails"
  echo NEW > src/a.log; $S put -f src/a.log $H/t/deep/a.log; ok "$($S exec 'cat ~/t/deep/a.log')" "NEW" "[$LABEL] put -f overwrites"
  $S put 'src/*.log' '~/t/m/'; ok "$($S exec 'ls ~/t/m | tr "\n" " "')" "a.log b.log " "[$LABEL] put mask + ~"
  $S put src/run.sh '~/t/run.sh'; ok "$($S exec 'stat -c %a ~/t/run.sh')" "755" "[$LABEL] put keeps exec bit"
  $S put -r src $H/t/tree; ok "$($S exec 'find ~/t/tree -type f | wc -l')" "5" "[$LABEL] put -r"
  $S put src $H/t/tree2 2>/dev/null; ok $? 1 "[$LABEL] put dir w/o -r fails"
  $S get "$H/t/tree/*.log" out/; ok "$(ls out | tr '\n' ' ')" "a.log b.log " "[$LABEL] get mask"
  $S get "$H/t/tree/a.log" out/ 2>/dev/null; ok $? 1 "[$LABEL] get existing w/o -f fails"
  echo local > out/a.log; $S get -f "$H/t/tree/a.log" out/a.log; ok "$(cat out/a.log)" "NEW" "[$LABEL] get -f overwrites"
  $S get -r $H/t/tree out/tree; ok "$(find out/tree -type f | wc -l)" "5" "[$LABEL] get -r"
  $S cp -f $H/t/tree/c.txt $H/t/c2.txt; ok "$($S exec 'cat ~/t/c2.txt')" "C" "[$LABEL] cp server-side"
  $S cp $H/t/tree/c.txt $H/t/c2.txt 2>/dev/null; ok $? 1 "[$LABEL] cp existing w/o -f fails"
  $S mv $H/t/c2.txt $H/t/c3.txt; $S exists $H/t/c2.txt; ok $? 1 "[$LABEL] mv removed source"
  ok "$($S exec 'cat ~/t/c3.txt')" "C" "[$LABEL] mv content"
  $S mv -f $H/t/c3.txt $H/t/tree/b.log; ok "$($S exec 'cat ~/t/tree/b.log')" "C" "[$LABEL] mv -f overwrites"
  $S mv "$H/t/tree/*.log" $H/t/m/ 2>/dev/null; ok $? 1 "[$LABEL] mv mask existing w/o -f fails"
  $S cp -r $H/t/tree/sub $H/t/subcopy; ok "$($S exec 'cat ~/t/subcopy/d.log')" "D" "[$LABEL] cp dir"
  $S chmod 600 "$H/t/tree/*.log"; ok "$($S exec 'stat -c %a ~/t/tree/a.log')" "600" "[$LABEL] chmod mask"
  $S chmod -r u+x $H/t/tree/sub; ok "$($S exec 'stat -c %a ~/t/tree/sub/d.log')" "744" "[$LABEL] chmod -R symbolic"
  $S chmod '755; id' $H/t/tree/a.log 2>/dev/null; ok $? 1 "[$LABEL] chmod rejects injection"
  $S chown tester:tester $H/t/tree/a.log; ok $? 0 "[$LABEL] chown"
  $S rm "$H/t/tree/*.log"; ok "$($S exec 'ls ~/t/tree | tr "\n" " "')" "c.txt run.sh sub " "[$LABEL] rm mask"
  $S rm $H/t/tree 2>/dev/null; ok $? 1 "[$LABEL] rm dir w/o -r fails"
  $S rm -r $H/t; $S exists $H/t; ok $? 1 "[$LABEL] rm -r"
  $S rm -f "$H/nonexistent/*"; ok $? 0 "[$LABEL] rm -f missing ok"
  $S rm / 2>/dev/null; ok $? 1 "[$LABEL] rm / refused"
  ok "$($S exec -i 'cat' <<< 'stdin-data')" "stdin-data" "[$LABEL] exec -i stdin"
  $S exec 'exit 7'; ok $? 7 "[$LABEL] exec exit code"
  $S exec 'head -c 3000000 /dev/urandom' > $W/w/bin.dat; ok "$(stat -c %s $W/w/bin.dat)" "3000000" "[$LABEL] binary-safe stdout"
  head -c 20000000 /dev/urandom > big.bin; $S put -f big.bin $H/big.bin; $S get -f $H/big.bin big2.bin
  ok "$(cmp big.bin big2.bin && echo same)" "same" "[$LABEL] 20MB roundtrip"; $S rm -f $H/big.bin
}

suite 2222 "sftp"
suite 2223 "shell-fallback (server without SFTP)"
SHEFTPRUN_NOSFTP=1 suite 2222 "forced --no-sftp"

echo "=== connection features"
P="$BIN -u tester -p $PW"
ok "$($P -H 127.0.0.1:2222+socks5://px:pxpass@127.0.0.1:1080 exec 'echo x')" "x" "socks5 per-address URL"
ok "$($P -H 127.0.0.1:2222 -x 127.0.0.1:1080 --proxy-auth 'px:pxpass' exec 'echo x')" "x" "socks5 global + --proxy-auth"
$P -H 127.0.0.1:2222 -x socks5://px:bad@127.0.0.1:1080 -t 3 exec true 2>/dev/null; ok $? 255 "socks5 wrong password -> 255"
ok "$($P -H 127.0.0.1:9,127.0.0.1:2222 -t 3 exec 'echo second')" "second" "failover to second address"
ok "$($P --race -H 127.0.0.1:9,127.0.0.1:2222 -t 3 exec 'echo raced')" "raced" "--race"
$BIN -H 127.0.0.1:2222 -u tester -p wrong -t 3 exec id 2>/dev/null; ok $? 255 "wrong password -> 255"
ok "$(SHEFTPRUN_HOST=127.0.0.1:2222 SHEFTPRUN_USER=tester SHEFTPRUN_PASS=$PW $BIN exec 'echo env')" "env" "env defaults"
ok "$($BIN exec -H 127.0.0.1:2222 -u tester -p $PW echo after-cmd)" "after-cmd" "options after command"

echo "=== self-install"
D=$W/inst
$BIN --install --install-dir $D >/dev/null; ok "$($D/sheftprun version | cut -d' ' -f1)" "sheftprun" "--install copies a working binary"
$BIN --uninstall --install-dir $D >/dev/null; [ -e $D/sheftprun ]; ok $? 1 "--uninstall removes it"

echo "== $pass passed, $fail failed"
[ $fail -eq 0 ]
