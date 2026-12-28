package relay

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"golang.org/x/crypto/ssh"
)

var (
	ErrNotRoot           = errors.New("Нужен root или sudo без пароля")
	ErrNoProxyd          = errors.New("На сервере нет systemd-socket-proxyd. Нужен Debian или Ubuntu с systemd")
	ErrPortBusy          = errors.New("порт занят")
	ErrForeignUnits      = errors.New("На сервере уже есть служба kub-relay, созданная не этим приложением. Она не изменена")
	ErrTargetUnreachable = errors.New("цель недоступна")
	ErrNotStarted        = errors.New("Пересылка не запустилась, изменения отменены")
	ErrNotRestored       = errors.New("Пересылка не запустилась, и вернуть прежние настройки не удалось. Проверьте службу kub-relay на сервере")
	// ErrInterrupted: the script may still finish on the server.
	ErrInterrupted = errors.New("Связь с сервером прервалась, результат неизвестен. Нажмите «Проверить»")
	ErrNotRemoved  = errors.New("Не удалось остановить службу kub-relay на сервере")
)

// Exit codes of the scripts below.
var exitErrors = map[int]error{
	11: ErrNoProxyd,
	12: ErrPortBusy,
	13: ErrForeignUnits,
	14: ErrTargetUnreachable,
	15: ErrNotStarted,
	16: ErrNotRestored,
	17: ErrNotRemoved,
}

const (
	unitSocket  = "kub-relay.socket"
	unitService = "kub-relay.service"
	unitMark    = "# Managed by KUB Connect"
)

// Variables only so tests can point them elsewhere.
var (
	unitDir     = "/etc/systemd/system"
	proxydPaths = "/usr/lib/systemd/systemd-socket-proxyd /lib/systemd/systemd-socket-proxyd"
	settle      = 1 // seconds a started service must survive
)

// Forward is what the relay listens on and where it sends the bytes.
type Forward struct {
	ListenPort int            `json:"listenPort"`
	Target     netip.AddrPort `json:"target"`
}

// RemoteStatus is what the server itself reports.
type RemoteStatus struct {
	Installed, Active, TargetOK bool
	Forward                     Forward
}

// Every script is one function called on its last line: if the connection drops
// while the text is being sent, nothing runs.
const scriptPrelude = `
S="$UNITS/kub-relay.socket"; V="$UNITS/kub-relay.service"
PATH="$PATH:/usr/sbin:/sbin"
foreign() {
	for f in "$S" "$V"; do
		[ -e "$f" ] || [ -L "$f" ] || continue
		[ "$(head -n 1 "$f")" = "$MARK" ] || return 0
	done
	return 1
}
target_ok() { timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" 2>/dev/null; }
stop_units() { systemctl stop kub-relay.socket kub-relay.service; systemctl reset-failed kub-relay.socket kub-relay.service; } 2>/dev/null
`

const applyScript = scriptPrelude + `
start_units() {
	systemctl daemon-reload && systemctl enable kub-relay.socket &&
	systemctl start kub-relay.socket && systemctl start kub-relay.service &&
	sleep "$SETTLE" &&
	systemctl is-active --quiet kub-relay.socket && systemctl is-active --quiet kub-relay.service
}
main() {
	exec </dev/null
	trap '' HUP PIPE
	umask 022
	PROXYD=
	for p in $PROXYD_PATHS; do [ -x "$p" ] && { PROXYD=$p; break; }; done
	[ -n "$PROXYD" ] && command -v systemctl >/dev/null || exit 11
	foreign && exit 13
	if ! { grep -qx "ListenStream=$PORT" "$S" 2>/dev/null && systemctl is-active --quiet kub-relay.socket; }; then
		[ -z "$(ss -Hltn "sport = :$PORT" 2>/dev/null)" ] || exit 12
	fi
	target_ok "$IP" "$TPORT" || exit 14

	B=$(mktemp -d) || exit 1
	OLD=
	if [ -e "$S" ] && [ -e "$V" ]; then cp -p "$S" "$V" "$B/" || exit 1; OLD=1; fi
	stop_units
	if cat >"$S" <<EOF && cat >"$V" <<EOF2 && start_units >&2; then
$MARK
[Unit]
Description=KUB Connect relay

[Socket]
ListenStream=$PORT
NoDelay=true
KeepAlive=true

[Install]
WantedBy=sockets.target
EOF
$MARK
[Unit]
Description=KUB Connect relay
Requires=kub-relay.socket
After=kub-relay.socket

[Service]
ExecStart=$PROXYD --connections-max=4096 $TARGET
DynamicUser=yes
LimitNOFILE=32768
Restart=on-failure
EOF2
		rm -rf "$B"
		exit 0
	fi
	stop_units
	if [ -n "$OLD" ]; then
		cp -p "$B/kub-relay.socket" "$S" && cp -p "$B/kub-relay.service" "$V" && start_units >&2 || exit 16
	else
		systemctl disable kub-relay.socket 2>/dev/null
		rm -f "$S" "$V"
		systemctl daemon-reload
	fi
	rm -rf "$B"
	exit 15
}
main
`

const statusScript = scriptPrelude + `
main() {
	exec </dev/null
	foreign && exit 13
	[ -e "$S" ] && [ -e "$V" ] || exit 0
	port=$(sed -n 's/^ListenStream=//p' "$S")
	target=$(sed -n 's/^ExecStart=.* //p' "$V")
	active=0; systemctl is-active --quiet kub-relay.socket && active=1
	ip=${target%:*}; ip=${ip#[}; ip=${ip%]}
	ok=0; target_ok "$ip" "${target##*:}" && ok=1
	echo "kub-relay-status $port $target $active $ok" # .bashrc may print too
}
main
`

const uninstallScript = scriptPrelude + `
main() {
	exec </dev/null
	trap '' HUP PIPE
	foreign && exit 13
	[ -e "$S" ] || [ -e "$V" ] || exit 0
	systemctl disable kub-relay.socket 2>/dev/null
	stop_units
	systemctl is-active --quiet kub-relay.socket && exit 17
	systemctl is-active --quiet kub-relay.service && exit 17
	rm -f "$S" "$V" && systemctl daemon-reload
}
main
`

const addKeyScript = `
main() {
	exec </dev/null
	umask 077
	mkdir -p "$HOME/.ssh" || exit 1
	F="$HOME/.ssh/authorized_keys"
	grep -qxF "$LINE" "$F" 2>/dev/null && exit 0
	if [ -s "$F" ] && [ -n "$(tail -c 1 "$F")" ]; then echo >>"$F" || exit 1; fi
	printf '%s\n' "$LINE" >>"$F"
}
main
`

const removeKeyScript = `
main() {
	exec </dev/null
	F=$(readlink -f "$HOME/.ssh/authorized_keys") && [ -e "$F" ] || exit 0
	T="$F.kub-connect"
	cp -p "$F" "$T" || exit 1
	LC_ALL=C grep -avxF "$LINE" "$F" >"$T" # -a, C: comments may be in any encoding
	[ $? -le 1 ] && mv "$T" "$F" || { rm -f "$T"; exit 1; }
}
main
`

// asRoot runs a script as root whatever the login shell is.
const asRoot = `sh -c 'if [ "$(id -u)" = 0 ]; then exec sh -s; else exec sudo -n sh -s; fi'`

func scriptError(err error) error {
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		if known := exitErrors[ee.ExitStatus()]; known != nil {
			return known
		}
		return fmt.Errorf("Команда на сервере завершилась с ошибкой: %w", err)
	}
	if err != nil {
		return ErrInterrupted
	}
	return nil
}

func (c *client) rootScript(ctx context.Context, vars, script string) (string, error) {
	out, err := c.run(ctx, asRoot, fmt.Sprintf("UNITS='%s'\nMARK='%s'\n%s%s", unitDir, unitMark, vars, script))
	return out, scriptError(err)
}

func (c *client) checkRoot(ctx context.Context) error {
	_, err := c.run(ctx, asRoot, "exit 0\n")
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return ErrNotRoot
	}
	if err != nil {
		return ErrUnreachable
	}
	return nil
}

// apply installs the relay or points the existing one elsewhere. Nothing is
// changed unless the target answers, and a relay that fails to start is rolled
// back to the previous one.
func (c *client) apply(ctx context.Context, f Forward) error {
	// Only a parsed IP and numbers reach the shell.
	_, err := c.rootScript(ctx, fmt.Sprintf("PROXYD_PATHS='%s'\nSETTLE=%d\nPORT=%d\nIP='%s'\nTPORT=%d\nTARGET='%s'\n",
		proxydPaths, settle, f.ListenPort, f.Target.Addr(), f.Target.Port(), f.Target), applyScript)
	switch {
	case errors.Is(err, ErrPortBusy):
		return userError{fmt.Sprintf("Порт %d на посреднике занят другой программой", f.ListenPort), err}
	case errors.Is(err, ErrTargetUnreachable):
		return userError{fmt.Sprintf("Посредник не может подключиться к %s. Настройки не изменены", f.Target), err}
	}
	return err
}

// userError shows msg but still matches err.
type userError struct {
	msg string
	err error
}

func (e userError) Error() string { return e.msg }
func (e userError) Unwrap() error { return e.err }

func (c *client) status(ctx context.Context) (RemoteStatus, error) {
	out, err := c.rootScript(ctx, "", statusScript)
	_, line, found := strings.Cut(out, "kub-relay-status ")
	if err != nil || !found {
		return RemoteStatus{}, err
	}
	var target string
	var active, ok int
	st := RemoteStatus{Installed: true}
	if _, err := fmt.Sscan(line, &st.Forward.ListenPort, &target, &active, &ok); err != nil {
		return RemoteStatus{}, errors.New("Не удалось прочитать настройки службы kub-relay на сервере")
	}
	if st.Forward.Target, err = netip.ParseAddrPort(target); err != nil {
		return RemoteStatus{}, errors.New("Не удалось прочитать настройки службы kub-relay на сервере")
	}
	st.Active, st.TargetOK = active == 1, ok == 1
	return st, nil
}

func (c *client) uninstall(ctx context.Context) error {
	_, err := c.rootScript(ctx, "", uninstallScript)
	return err
}

// The key belongs to the login user, so these two run without sudo.
func (c *client) addKey(ctx context.Context, line string) error {
	_, err := c.run(ctx, "sh -s", "LINE='"+line+"'\n"+addKeyScript)
	return scriptError(err)
}

func (c *client) removeKey(ctx context.Context, line string) error {
	_, err := c.run(ctx, "sh -s", "LINE='"+line+"'\n"+removeKeyScript)
	return scriptError(err)
}
