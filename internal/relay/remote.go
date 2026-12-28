package relay

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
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
	// Extra ports go to the same port of the same address (subscriptions,
	// certificate renewal). Sorted.
	Extra []int `json:"extra,omitempty"`
}

func (f Forward) equal(o Forward) bool {
	return f.ListenPort == o.ListenPort && f.Target == o.Target && slices.Equal(f.Extra, o.Extra)
}

// RemoteStatus is what the server itself reports. Active and TargetOK are about
// the main port.
type RemoteStatus struct {
	Installed, Active, TargetOK bool
	Forward                     Forward
	ExtraOK                     map[int]bool // extra port is served and its target answers
}

// Every script is one function called on its last line: if the connection drops
// while the text is being sent, nothing runs.
//
// The main port is served by the unit pair kub-relay, every extra port P by
// kub-relay-P: systemd-socket-proxyd has a single target per process.
const scriptPrelude = `
PATH="$PATH:/usr/sbin:/sbin"
unit_files() {
	for f in "$UNITS"/kub-relay.socket "$UNITS"/kub-relay.service "$UNITS"/kub-relay-[0-9]*.socket "$UNITS"/kub-relay-[0-9]*.service; do
		[ -e "$f" ] || [ -L "$f" ] || continue
		echo "$f"
	done
}
foreign() {
	for f in $(unit_files); do [ "$(head -n 1 "$f")" = "$MARK" ] || return 0; done
	return 1
}
installed() { for f in $(unit_files); do f=${f##*/}; echo "${f%.*}"; done | sort -u; }
target_ok() { timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" 2>/dev/null; }
stop_units() {
	for n; do
		systemctl stop "$n.socket" "$n.service"
		systemctl reset-failed "$n.socket" "$n.service"
	done 2>/dev/null
}
remove_units() {
	for n; do
		systemctl disable "$n.socket" 2>/dev/null
		rm -f "$UNITS/$n.socket" "$UNITS/$n.service"
	done
}
`

const applyScript = scriptPrelude + `
start_units() {
	systemctl daemon-reload || return 1
	for n; do
		systemctl enable "$n.socket" && systemctl start "$n.socket" && systemctl start "$n.service" || return 1
	done
	sleep "$SETTLE"
	for n; do
		systemctl is-active --quiet "$n.socket" && systemctl is-active --quiet "$n.service" || return 1
	done
}
listening() { # port $1 is held by our own running socket
	for n in $OLD; do
		grep -qx "ListenStream=$1" "$UNITS/$n.socket" 2>/dev/null && systemctl is-active --quiet "$n.socket" && return 0
	done
	return 1
}
write_units() { # name, port, target port -> $B/new
	cat >"$B/new/$1.socket" <<EOF && cat >"$B/new/$1.service" <<EOF2
$MARK
[Unit]
Description=KUB Connect relay

[Socket]
ListenStream=$2
NoDelay=true
KeepAlive=true

[Install]
WantedBy=sockets.target
EOF
$MARK
[Unit]
Description=KUB Connect relay
Requires=$1.socket
After=$1.socket

[Service]
ExecStart=$PROXYD --connections-max=4096 $TARGET:$3
DynamicUser=yes
LimitNOFILE=32768
Restart=on-failure
EOF2
}
main() {
	exec </dev/null
	trap '' HUP PIPE
	umask 022
	PROXYD=
	for p in $PROXYD_PATHS; do [ -x "$p" ] && { PROXYD=$p; break; }; done
	[ -n "$PROXYD" ] && command -v systemctl >/dev/null || exit 11
	foreign && exit 13
	OLD=$(installed)
	for p in $PORT $EXTRA; do
		listening "$p" || [ -z "$(ss -Hltn "sport = :$p" 2>/dev/null)" ] || { echo "$p"; exit 12; }
	done
	target_ok "$IP" "$TPORT" || exit 14

	B=$(mktemp -d) && mkdir "$B/old" "$B/new" && write_units kub-relay "$PORT" "$TPORT" || exit 1
	NEW=kub-relay
	for p in $EXTRA; do write_units "kub-relay-$p" "$p" "$p" || exit 1; NEW="$NEW kub-relay-$p"; done
	for f in $(unit_files); do cp -p "$f" "$B/old/" || exit 1; done

	# Running units that stay the same are left alone: their connections survive.
	CHANGED= GONE= BEFORE=
	for n in $NEW; do
		cmp -s "$B/new/$n.socket" "$UNITS/$n.socket" && cmp -s "$B/new/$n.service" "$UNITS/$n.service" &&
			systemctl is-active --quiet "$n.socket" || CHANGED="$CHANGED $n"
	done
	for n in $OLD; do
		case " $NEW " in *" $n "*) ;; *) GONE="$GONE $n" ;; esac
		case " $CHANGED $GONE " in *" $n "*) BEFORE="$BEFORE $n" ;; esac
	done
	stop_units $CHANGED $GONE
	remove_units $GONE
	ok=1
	for n in $CHANGED; do cp "$B/new/$n.socket" "$B/new/$n.service" "$UNITS/" || ok=; done
	if [ -n "$ok" ] && start_units $CHANGED >&2; then
		rm -rf "$B"
		exit 0
	fi
	stop_units $CHANGED
	remove_units $CHANGED
	for n in $BEFORE; do
		for f in "$B/old/$n.socket" "$B/old/$n.service"; do
			[ ! -e "$f" ] || cp -p "$f" "$UNITS/" || exit 16
		done
	done
	start_units $BEFORE >&2 || exit 16
	rm -rf "$B"
	exit 15
}
main
`

const statusScript = scriptPrelude + `
main() {
	exec </dev/null
	foreign && exit 13
	for n in $(installed); do
		[ -e "$UNITS/$n.socket" ] && [ -e "$UNITS/$n.service" ] || continue
		(
			port=$(sed -n 's/^ListenStream=//p' "$UNITS/$n.socket")
			target=$(sed -n 's/^ExecStart=.* //p' "$UNITS/$n.service")
			active=0; systemctl is-active --quiet "$n.socket" && active=1
			ip=${target%:*}; ip=${ip#[}; ip=${ip%]}
			ok=0; target_ok "$ip" "${target##*:}" && ok=1
			echo "kub-relay-status $n $port $target $active $ok" # .bashrc may print too
		) & # together: a dead target takes 5 s
	done
	wait
}
main
`

const uninstallScript = scriptPrelude + `
main() {
	exec </dev/null
	trap '' HUP PIPE
	foreign && exit 13
	OLD=$(installed)
	[ -n "$OLD" ] || exit 0
	stop_units $OLD
	for n in $OLD; do
		systemctl is-active --quiet "$n.socket" && exit 17
		systemctl is-active --quiet "$n.service" && exit 17
	done
	remove_units $OLD
	systemctl daemon-reload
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

// apply installs the relay or changes the existing one to match f. Nothing is
// changed unless the main target answers, and a relay that fails to start is
// rolled back to the previous one. Extra targets are not required to answer:
// port 80, for one, is served only while a certificate is being renewed.
func (c *client) apply(ctx context.Context, f Forward) error {
	host := f.Target.Addr().String()
	if f.Target.Addr().Is6() {
		host = "[" + host + "]"
	}
	extra := strings.Trim(fmt.Sprint(f.Extra), "[]")
	// Only a parsed IP and numbers reach the shell.
	out, err := c.rootScript(ctx, fmt.Sprintf("PROXYD_PATHS='%s'\nSETTLE=%d\nPORT=%d\nIP='%s'\nTPORT=%d\nTARGET='%s'\nEXTRA='%s'\n",
		proxydPaths, settle, f.ListenPort, f.Target.Addr(), f.Target.Port(), host, extra), applyScript)
	switch {
	case errors.Is(err, ErrPortBusy):
		port := strconv.Itoa(f.ListenPort)
		if w := strings.Fields(out); len(w) > 0 {
			port = w[len(w)-1]
		}
		return userError{fmt.Sprintf("Порт %s на посреднике занят другой программой", port), err}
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
	if err != nil {
		return RemoteStatus{}, err
	}
	st := RemoteStatus{ExtraOK: map[int]bool{}}
	for line := range strings.Lines(out) {
		_, line, found := strings.Cut(line, "kub-relay-status ")
		if !found {
			continue
		}
		var name, target string
		var port, active, ok int
		_, err := fmt.Sscan(line, &name, &port, &target, &active, &ok)
		addr, err2 := netip.ParseAddrPort(target)
		if errors.Join(err, err2) != nil {
			return RemoteStatus{}, errors.New("Не удалось прочитать настройки службы kub-relay на сервере")
		}
		if name == "kub-relay" {
			st.Installed, st.Active, st.TargetOK = true, active == 1, ok == 1
			st.Forward.ListenPort, st.Forward.Target = port, addr
			continue
		}
		st.Forward.Extra = append(st.Forward.Extra, port)
		st.ExtraOK[port] = active == 1 && ok == 1
	}
	slices.Sort(st.Forward.Extra)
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
