#!/bin/sh
# Every terminal scenario, and the SSH client against a real sshd on this machine.
set -u
cd "$(dirname "$0")/../.."
unset TMUX TMUX_PANE
dir=$(mktemp -d /tmp/amall.XXXXXX)
trap 'test -f "$dir/sshd.pid" && kill "$(cat "$dir/sshd.pid")"; rm -rf "$dir"' EXIT
export SHELL=/bin/sh TMUX_TMPDIR="$dir"
go build -o "$dir/agent-manager" . || exit 1
failed=0
run() {
	script=$1; shift
	python3 "tools/e2e/$script.py" "$@" --binary "$dir/agent-manager" --artifacts "$dir/$script$(echo "$*" | tr -c 'a-z\n' _)" ||
		{ echo "FAIL $script $*"; failed=1; }
}
run smoke
run scenarios --glyph-mode advanced
run scenarios --glyph-mode basic
run failure_scenarios
run blocked_scenarios
run ssh_scenarios

# Nothing in the home folder changes: the client reads its own config through a wrapper, and the login shell
# the server starts finds this build and tmux first.
mkdir "$dir/bin" "$dir/client-bin"
ln -s "$dir/agent-manager" "$dir/bin/agent-manager"
ssh-keygen -q -t ed25519 -N '' -f "$dir/host"
ssh-keygen -q -t ed25519 -N '' -f "$dir/client"
cat >"$dir/login-shell" <<EOF
#!/bin/sh
PATH=$dir/bin:$(dirname "$(command -v tmux)"):\$PATH; export PATH
if [ "\$1" = -lc ]; then shift; set -- -c "\$@"; fi
exec /bin/sh "\$@"
EOF
cat >"$dir/sshd_config" <<EOF
Port 2222
ListenAddress 127.0.0.1
HostKey $dir/host
AuthorizedKeysFile $dir/client.pub
PidFile $dir/sshd.pid
StrictModes no
UsePAM no
PasswordAuthentication no
SetEnv TMUX_TMPDIR=$dir SHELL=$dir/login-shell
EOF
cat >"$dir/ssh_config" <<EOF
Host am-real
  HostName 127.0.0.1
  Port 2222
  IdentityFile $dir/client
  IdentitiesOnly yes
  UserKnownHostsFile $dir/known_hosts
  StrictHostKeyChecking accept-new
EOF
printf '#!/bin/sh\nexec %s -F %s "$@"\n' "$(command -v ssh)" "$dir/ssh_config" >"$dir/client-bin/ssh"
chmod +x "$dir/login-shell" "$dir/client-bin/ssh"
"$(command -v sshd || echo /usr/sbin/sshd)" -f "$dir/sshd_config" -E "$dir/sshd.log"
PATH="$dir/client-bin:$PATH" AM_REMOTE_TEST_SSH_DESTINATION=am-real go test -count=1 -v -run 'TestRealSSHRoundTrip|TestSSHArgv|TestCallsMakeNoControlDirectory' ./internal/remote/ ||
	{ cat "$dir/sshd.log"; echo 'FAIL real ssh'; failed=1; }
exit $failed
