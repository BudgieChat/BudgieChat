#!/bin/sh
# Installs the Budgie server as a systemd service, or updates it when it is already installed.
#
#   curl -fsSL https://github.com/budgiechat/budgiechat/releases/latest/download/install.sh | sh
#
# BUDGIE_URL is the folder with the binaries and SHA256SUMS. BUDGIE_PORT and BUDGIE_DATA_DIR
# answer the questions ahead of time; without a terminal they are used as they are.
set -eu

URL=${BUDGIE_URL:-https://github.com/budgiechat/budgiechat/releases/latest/download}
BIN=/usr/local/bin/budgie
ENV_FILE=/etc/budgie.env
UNIT=/etc/systemd/system/budgie.service

say() { printf '%s\n' "$*"; }
die() { say "error: $*" >&2; exit 1; }

# curl | sh gives this script to sh on stdin, so the questions read the terminal
tty=
if { : </dev/tty; } 2>/dev/null; then tty=1; fi

ask() {
	[ -n "$tty" ] || { printf '%s' "$2"; return; }
	if [ -n "$2" ]; then printf '%s [%s]: ' "$1" "$2" >/dev/tty; else printf '%s: ' "$1" >/dev/tty; fi
	read -r a </dev/tty || a=
	printf '%s' "${a:-$2}"
}

ask_secret() {
	printf '%s: ' "$1" >/dev/tty
	stty -echo </dev/tty
	IFS= read -r a </dev/tty || a=
	stty echo </dev/tty
	printf '\n' >/dev/tty
	printf '%s' "$a"
}

# a wrong answer is asked again; without a terminal nobody can answer, so stop
wrong() {
	say "$*" >&2
	[ -n "$tty" ] || exit 1
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"; [ -z "$tty" ] || stty echo </dev/tty 2>/dev/null || true' EXIT
trap 'exit 130' INT TERM

[ "$(uname -s)" = Linux ] || die "this script is for Linux; see SELF-HOST.md for Docker"
command -v systemctl >/dev/null || die "systemd not found; see SELF-HOST.md for Docker"
command -v curl >/dev/null || die "curl not found"
command -v sha256sum >/dev/null || die "sha256sum not found"
SUDO=
if [ "$(id -u)" -ne 0 ]; then
	command -v sudo >/dev/null || die "run as root"
	SUDO=sudo
fi

case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
armv7l | armv8l) arch=armv7 ;;
armv6l) arch=armv6 ;;
*) die "unsupported cpu: $(uname -m)" ;;
esac

download() {
	say "Downloading budgie-linux-$arch from $URL"
	# a redirect cannot take the download to plain http
	curl -fSL --proto-redir =https --progress-bar -o "$tmp/budgie-linux-$arch" "$URL/budgie-linux-$arch" || die "download failed"
	curl -fsSL --proto-redir =https -o "$tmp/SHA256SUMS" "$URL/SHA256SUMS" || die "download failed"
	(cd "$tmp" && grep " budgie-linux-$arch\$" SHA256SUMS | sha256sum -c -) || die "checksum does not match"
	$SUDO install -m 755 "$tmp/budgie-linux-$arch" "$BIN"
}

if [ -f "$UNIT" ]; then
	say "Budgie is already installed, updating it. Settings stay in $ENV_FILE."
	# the installed binary checks the release signature before it swaps itself
	$SUDO env BUDGIE_URL="$URL" "$BIN" upgrade
	say "Logs: journalctl -u budgie -f"
	exit 0
fi

say "Installing Budgie."
# with a domain the server gets and renews its own Let's Encrypt certificate; without one, plain http as at home
while :; do
	domain=$(ask "Domain for https (empty: plain http on your network)" "${BUDGIE_DOMAIN:-}")
	case $domain in
	'') break ;;
	*[!A-Za-z0-9.-]* | .* | *. | *..*) wrong "The domain looks wrong, like chat.example.com." ;;
	*.*) break ;;
	*) wrong "The domain looks wrong, like chat.example.com." ;;
	esac
done
while [ -z "$domain" ]; do
	port=$(ask "Port" "${BUDGIE_PORT:-8080}")
	case $port in
	'' | *[!0-9]*) wrong "The port must be a number." ;;
	*)
		if [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
			wrong "The port must be between 1 and 65535."
		elif ss -Hltn "sport = :$port" 2>/dev/null | grep -q .; then
			wrong "Something already listens on port $port."
		else
			break
		fi
		;;
	esac
done
if [ -n "$domain" ]; then
	port=443
	for p in 80 443; do
		! ss -Hltn "sport = :$p" 2>/dev/null | grep -q . || die "Something already listens on port $p; https needs 80 and 443."
	done
fi
while :; do
	dir=$(ask "Data folder (database and uploads)" "${BUDGIE_DATA_DIR:-/var/lib/budgie}")
	case $dir in
	*[[:space:]]*) wrong "The data folder cannot have spaces." ;;
	/*) break ;;
	*) wrong "The data folder must be a full path, like /var/lib/budgie." ;;
	esac
done
where=1
if [ -n "$tty" ]; then
	say "Where do you want to create the workspace and the first admin?"
	say "  1) in the browser"
	say "  2) here, before the server opens to the network"
	where=$(ask "Choose" 1)
fi

download
id budgie >/dev/null 2>&1 || $SUDO useradd --system --home-dir "$dir" --no-create-home --shell /usr/sbin/nologin budgie
$SUDO install -d -m 700 -o budgie -g budgie "$dir"

# root only: APNs settings can go in here later
# $2 is TLS_DOMAIN, empty for plain http. With https the health check goes to the redirect on :80
write_env() {
	printf 'LISTEN_ADDR=%s\nDATA_DIR=%s\nPUSH_MODE=log\n' "$1" "$dir" >"$tmp/env"
	[ -z "$2" ] || printf 'TLS_DOMAIN=%s\n' "$2" >>"$tmp/env"
	$SUDO install -m 600 "$tmp/env" "$ENV_FILE"
	if [ -n "$2" ]; then base=http://127.0.0.1:80; else base=http://127.0.0.1:$port; fi
}
# whoever sets up first becomes the admin, so terminal setup runs with the server on localhost only
if [ "$where" = 2 ]; then write_env "127.0.0.1:$port" ""; else write_env ":$port" "$domain"; fi

cat >"$tmp/unit" <<END
[Unit]
Description=Budgie chat server
After=network-online.target
Wants=network-online.target

[Service]
User=budgie
EnvironmentFile=$ENV_FILE
ExecStart=$BIN
Restart=on-failure
# ports below 1024 without root
AmbientCapabilities=CAP_NET_BIND_SERVICE
NoNewPrivileges=true
ProtectSystem=strict
# change it together with DATA_DIR
ReadWritePaths=$dir
PrivateTmp=true

[Install]
WantedBy=multi-user.target
END
$SUDO install -m 644 "$tmp/unit" "$UNIT"
$SUDO systemctl daemon-reload
$SUDO systemctl enable --now budgie

wait_up() {
	i=0
	until curl -fs "$base/healthz" >/dev/null; do
		i=$((i + 1))
		if [ "$i" -ge 30 ]; then
			$SUDO journalctl -u budgie -n 20 --no-pager >&2 || true
			die "the server did not start"
		fi
		sleep 1
	done
}
wait_up

# the server writes the setup code to its log while it has no workspace;
# only this run's lines count, and journald may take a moment to have them
inv=$($SUDO systemctl show -p InvocationID --value budgie)
setup_code=
for _ in 1 2 3; do
	setup_code=$($SUDO journalctl -o cat --no-pager "_SYSTEMD_INVOCATION_ID=$inv" 2>/dev/null |
		sed -n 's/.*setup_code=\([A-Z2-7]*\).*/\1/p' | tail -n 1)
	[ -z "$setup_code" ] || break
	sleep 1
done

ip=$(hostname -I 2>/dev/null | awk '{print $1}')
site=http://${ip:-$(hostname)}:$port
if [ -n "$domain" ]; then
	site=https://$domain
	say ""
	say "$domain must point to this machine and ports 80 and 443 must be open."
	say "The certificate comes on the first visit and renews itself."
fi
say ""
say "Calls use port 7882, UDP and TCP, straight from the clients: open it in your firewall."
say "Behind NAT forward it and add CALL_PUBLIC_IP=<your public ip> to $ENV_FILE, then restart budgie."
say ""

if [ "$where" = 2 ]; then
	say "The server runs on 127.0.0.1 until the setup is done."
	say "If you stop here, set LISTEN_ADDR=:$port${domain:+ and TLS_DOMAIN=$domain} in $ENV_FILE yourself."
	json() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }
	ws= name= email=
	while :; do
		# not in the log (old systemd, slow journald): ask for it
		[ -n "$setup_code" ] || setup_code=$(ask "Setup code (sudo journalctl -u budgie | grep setup_code)" "")
		ws=$(ask "Workspace name" "$ws")
		name=$(ask "Your name" "$name")
		email=$(ask "Email" "$email")
		pass=$(ask_secret "Password (12 or more characters, with a letter, a digit and a symbol)")
		if [ "$pass" != "$(ask_secret "Password again")" ]; then
			wrong "The passwords do not match."
			continue
		fi
		# the server never gets the password: the binary turns it into the keys
		# the web client would make (printf is a builtin, so it is not in the process list)
		if ! cred=$(printf '%s' "$pass" | "$BIN" credentials 2>"$tmp/err"); then
			wrong "$(cat "$tmp/err")"
			continue
		fi
		body=$(printf '{"workspace_name":"%s","display_name":"%s","email":"%s","setup_code":"%s","device":{"platform":"web","name":"install.sh"},%s' \
			"$(json "$ws")" "$(json "$name")" "$(json "$email")" "$(json "$setup_code")" "${cred#?}")
		# the body goes on stdin so auth_key is not in the process list
		code=$(printf '%s' "$body" | curl -s -o "$tmp/resp" -c "$tmp/jar" -w '%{http_code}' \
			-H 'Content-Type: application/json' --data-binary @- "$base/api/setup")
		[ "$code" != 409 ] || { say "This server is already set up."; break; }
		if [ "$code" = 201 ]; then
			# setup logs in; this session is not needed
			curl -s -o /dev/null -b "$tmp/jar" -X POST "$base/api/logout" || true
			break
		fi
		msg=$(sed -n 's/.*"message":"\([^"]*\)".*/\1/p' "$tmp/resp" 2>/dev/null)
		[ "$code" != 403 ] || setup_code= # a wrong code: ask again
		wrong "${msg:-Setup failed (HTTP $code).}"
	done
	write_env ":$port" "$domain"
	$SUDO systemctl restart budgie
	wait_up
	say ""
	say "Budgie is running at $site, log in there."
elif [ -n "$setup_code" ]; then
	say "Budgie is running at $site"
	say "Open it to create the workspace and the first admin, with this setup code:"
	say ""
	say "  $setup_code"
	say ""
	say "The server prints a new one each time it starts, until the setup is done."
else
	say "Budgie is running at $site"
	say "If it is not set up yet, its setup code is in the log:"
	say "  sudo journalctl -u budgie | grep setup_code"
fi

say ""
say "Settings: $ENV_FILE (then: sudo systemctl restart budgie)"
say "Logs:     journalctl -u budgie -f"
say "Update:   run this script again"
