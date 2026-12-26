#!/bin/sh
# Installs the Budgie server as a systemd service, or updates it when it is already installed.
#
#   curl -fsSL https://github.com/budgiechat/budgiechat/releases/latest/download/install.sh | sh
#
# BUDGIE_URL is the folder with the binaries and SHA256SUMS. BUDGIE_REACH (1, 2 or 3),
# BUDGIE_DOMAIN, BUDGIE_PORT, BUDGIE_PROXY_IP and BUDGIE_DATA_DIR answer the questions
# ahead of time; without a terminal they are used as they are.
set -eu

URL=${BUDGIE_URL:-https://github.com/budgiechat/budgiechat/releases/latest/download}
BIN=/usr/local/bin/budgie
ENV_FILE=/etc/budgie.env
UNIT=/etc/systemd/system/budgie.service

say() { printf '%s\n' "$*"; }
die() { say "error: $*" >&2; exit 1; }

# curl | sh gives this script to sh on stdin, so the questions read the terminal
# in a subshell: dash exits on a failed redirect of ":", with no word and no terminal
tty=
if (: </dev/tty) 2>/dev/null; then tty=1; fi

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

[ "$(uname -s)" = Linux ] || die "this script is for Linux with systemd; see https://budgiechat.com/docs/install-script"
command -v systemctl >/dev/null || die "systemd not found; see https://budgiechat.com/docs/install-script"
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
# who does https decides the rest: the address to listen on, the certificate, the trusted proxy
def=3
if [ -n "$tty" ]; then
	say "How will people reach Budgie?"
	say "  1) Through a web server or tunnel that does https (Caddy, nginx, Cloudflare Tunnel)"
	say "     Choose this if other sites run on this server too."
	say "  2) Budgie does https itself, with a free Let's Encrypt certificate"
	say "     It takes ports 80 and 443, so this server can run no other website. Easiest on a fresh server."
	say "  3) Only on my network, not from the internet (plain http, no domain)"
	say "     For trying Budgie out, or a chat at home or in a small office."
	def=2
elif [ -n "${BUDGIE_PROXY_IP:-}" ]; then
	def=1
elif [ -n "${BUDGIE_DOMAIN:-}" ]; then
	# without a terminal a domain alone means Budgie does https
	def=2
fi
while :; do
	reach=$(ask "Choose" "${BUDGIE_REACH:-$def}")
	case $reach in
	1 | 2 | 3) break ;;
	*) wrong "Choose 1, 2 or 3." ;;
	esac
done
# before the domain and the dns wait, so a busy port stops it early
if [ "$reach" = 2 ]; then
	for p in 80 443; do
		! ss -Hltn "sport = :$p" 2>/dev/null | grep -q . || die "Something already listens on port $p; https needs 80 and 443. Run it again and choose 1."
	done
fi

# 2 needs the domain for its Let's Encrypt certificate; 1 only shows it at the end
domain=
while [ "$reach" != 3 ]; do
	if [ "$reach" = 2 ]; then
		domain=$(ask "Domain, it must point to this machine" "${BUDGIE_DOMAIN:-}")
	else
		domain=$(ask "Domain people will open (empty: decide later)" "${BUDGIE_DOMAIN:-}")
	fi
	case $domain in
	'') if [ "$reach" = 2 ]; then wrong "Budgie needs the domain to get its certificate."; else break; fi ;;
	*[!A-Za-z0-9.-]* | .* | *. | *..*) wrong "The domain looks wrong, like chat.example.com." ;;
	*.*) break ;;
	*) wrong "The domain looks wrong, like chat.example.com." ;;
	esac
done
# the certificate needs a name that resolves. Cloudflare's proxy answers /cdn-cgi/trace
# itself; behind it choice 1 fits, so send people there
check_domain() {
	if command -v getent >/dev/null && ! getent hosts "$1" >/dev/null 2>&1; then
		say "$1 does not resolve yet. Add an A record for it that points to this machine."
		return 1
	fi
	if curl -fsL -m 5 "http://$1/cdn-cgi/trace" 2>/dev/null | grep -q '^colo='; then
		die "$1 goes through Cloudflare's proxy (orange cloud). Run this again and choose 1, with a Cloudflare Tunnel or your own proxy (Caddy, nginx, etc.), or turn the orange cloud off (DNS only) for $1."
	fi
}
if [ "$reach" = 2 ]; then
	# without a terminal nobody can fix the dns now: say it once and go on
	while ! check_domain "$domain"; do
		[ -n "$tty" ] || break
		say "A change in the dns can take a few minutes to show."
		[ "$(ask "Press Enter to check again, or type skip to go on" "")" != skip ] || break
	done
fi
while [ "$reach" != 2 ]; do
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
tls=
if [ "$reach" = 2 ]; then
	tls=$domain
	port=443
fi
# a proxy on this machine reaches 127.0.0.1; one on another machine needs the port
# open and its ip trusted, or every login looks like it comes from the proxy
listen=":$port"
proxies=
if [ "$reach" = 1 ]; then
	while :; do
		proxies=$(ask "IP of the proxy if it runs on another machine or in Docker, like 10.0.0.5 or 172.17.0.0/16 (empty: on this machine)" "${BUDGIE_PROXY_IP:-}")
		case $proxies in
		*[!0-9A-Fa-f.:/,]*) wrong "That does not look like an IP, like 10.0.0.5 or 10.0.0.0/24." ;;
		*) break ;;
		esac
	done
	[ -n "$proxies" ] || listen="127.0.0.1:$port"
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

# root only. Pushes go through Budgie Cloud; until the admin adds its key the server only warns
# $2 is TLS_DOMAIN, empty when Budgie does no https. With it the health check goes to the redirect on :80
write_env() {
	printf 'LISTEN_ADDR=%s\nDATA_DIR=%s\nPUSH_MODE=relay\nPUSH_RELAY_URL=https://budgiechat.com\n' "$1" "$dir" >"$tmp/env"
	[ -z "$2" ] || printf 'TLS_DOMAIN=%s\n' "$2" >>"$tmp/env"
	[ -z "$proxies" ] || printf 'TRUSTED_PROXIES=%s\n' "$proxies" >>"$tmp/env"
	$SUDO install -m 600 "$tmp/env" "$ENV_FILE"
	if [ -n "$2" ]; then base=http://127.0.0.1:80; else base=http://127.0.0.1:$port; fi
}
# whoever sets up first becomes the admin, so terminal setup runs with the server on localhost only
if [ "$where" = 2 ]; then write_env "127.0.0.1:$port" ""; else write_env "$listen" "$tls"; fi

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
			# running the script again only updates, so say where to fix it
			die "the server did not start. Fix $ENV_FILE, then: sudo systemctl restart budgie"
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

# terminal setup first, so a proxy added below opens a site that already has its admin
if [ "$where" = 2 ]; then
	if [ "$listen" != "127.0.0.1:$port" ]; then
		say "The server runs on 127.0.0.1 until the setup is done."
		say "If you stop here, set LISTEN_ADDR=$listen${tls:+ and TLS_DOMAIN=$tls} in $ENV_FILE yourself."
	fi
	json() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }
	ws= name= nick= email=
	while :; do
		# not in the log (old systemd, slow journald): ask for it
		[ -n "$setup_code" ] || setup_code=$(ask "Setup code (sudo journalctl -u budgie | grep setup_code)" "")
		ws=$(ask "Workspace name" "$ws")
		name=$(ask "Your name" "$name")
		nick=$(ask "Username, for @mentions (2 to 15 of a-z, 0-9, . and _)" "$nick")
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
		body=$(printf '{"workspace_name":"%s","display_name":"%s","nick":"%s","email":"%s","setup_code":"%s","device":{"platform":"web","name":"install.sh"},%s' \
			"$(json "$ws")" "$(json "$name")" "$(json "$nick")" "$(json "$email")" "$(json "$setup_code")" "${cred#?}")
		# the body goes on stdin so auth_key is not in the process list
		code=$(printf '%s' "$body" | curl -s -o "$tmp/resp" -c "$tmp/jar" -w '%{http_code}' \
			-H 'Content-Type: application/json' --data-binary @- "$base/api/setup")
		[ "$code" != 409 ] || { say "This server is already set up."; break; }
		if [ "$code" = 201 ]; then
			# setup logs in; this session is not needed
			curl -s -o /dev/null -b "$tmp/jar" -X POST "$base/api/logout" || true
			say "Your recovery code: $(cat "$tmp/err")"
			say "Write it down. If you forget your password, it opens your encrypted messages again."
			break
		fi
		msg=$(sed -n 's/.*"message":"\([^"]*\)".*/\1/p' "$tmp/resp" 2>/dev/null)
		[ "$code" != 403 ] || setup_code= # a wrong code: ask again
		wrong "${msg:-Setup failed (HTTP $code).}"
	done
	if [ "$listen" != "127.0.0.1:$port" ]; then
		write_env "$listen" "$tls"
		$SUDO systemctl restart budgie
		wait_up
	fi
fi

ip=$(hostname -I 2>/dev/null | awk '{print $1}')
site=http://${ip:-$(hostname)}:$port
[ -z "$domain" ] || site=https://$domain
caddy_block() { printf '%s {\n\treverse_proxy %s\n}\n' "${domain:-chat.example.com}" "$to"; }

# Caddy on this machine: add a block for the domain, keep the file if Caddy does not accept it
caddy_add() {
	f=/etc/caddy/Caddyfile
	d=$(printf '%s' "$domain" | sed 's/\./\\./g')
	if $SUDO grep -Eq "(^|[[:space:],])$d([[:space:],{:]|\$)" "$f"; then
		say "$domain is already in $f, check that it goes to http://$to."
		return
	fi
	case $(ask "Caddy runs on this machine. Add $domain to $f" y) in
	y | Y | yes) ;;
	*)
		say "Add this to $f yourself:"
		caddy_block
		return
		;;
	esac
	$SUDO cp "$f" "$tmp/Caddyfile"
	{ printf '\n'; caddy_block; } | $SUDO tee -a "$f" >/dev/null
	# a restart would cut the other sites for a moment, so only reload
	if $SUDO caddy validate --config "$f" --adapter caddyfile >"$tmp/caddy" 2>&1 &&
		$SUDO systemctl reload caddy >>"$tmp/caddy" 2>&1; then
		say "Added $domain to $f. Caddy gets its certificate by itself."
		return
	fi
	$SUDO cp "$tmp/Caddyfile" "$f"
	tail -n 3 "$tmp/caddy" >&2
	say "Caddy did not take it, so $f is as it was. Add this yourself:"
	caddy_block
	say "With \"admin off\" in the Caddyfile Caddy cannot reload: restart it when it suits you."
}

case $reach in
1)
	[ -n "$domain" ] || site="the address of your proxy"
	if [ -n "$proxies" ]; then to=${ip:-$(hostname)}:$port; else to=127.0.0.1:$port; fi
	say ""
	if [ -z "$proxies" ] && [ -f /etc/caddy/Caddyfile ] && command -v caddy >/dev/null && systemctl is-active -q caddy; then
		if [ -n "$domain" ] && [ -n "$tty" ]; then
			caddy_add
		else
			say "Caddy runs on this machine. Add this to /etc/caddy/Caddyfile:"
			caddy_block
		fi
	elif [ -z "$proxies" ] && systemctl is-active -q nginx; then
		# nginx passes none of the headers by itself, and without the upgrade lines no websocket
		say "nginx runs on this machine. Put this in the server for ${domain:-your domain}:"
		cat <<END
    location / {
        proxy_pass http://$to;
        proxy_set_header Host \$host;
        proxy_set_header X-Forwarded-For \$remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
        client_max_body_size 0;
    }
END
		say "For https: sudo certbot --nginx -d ${domain:-your.domain}"
	else
		say "Point your proxy or tunnel at http://$to."
		say "It must pass Host, X-Forwarded-For and X-Forwarded-Proto: https."
		[ -z "$proxies" ] || say "Budgie answers plain http on every address: open port $port in the firewall only for the proxy."
		if [ -z "$proxies" ]; then
			say "No Caddy or nginx runs here. With a tunnel you are done; otherwise Caddy is the easiest,"
			say "install it (https://caddyserver.com/docs/install) and put this in /etc/caddy/Caddyfile:"
			caddy_block
		fi
	fi
	;;
2)
	say ""
	say "$domain must point to this machine and ports 80 and 443 must be open."
	say "The certificate comes on the first visit and renews itself."
	;;
esac
say ""
say "Calls use port 7882, UDP and TCP, straight from the clients: open it in your firewall."
say "Behind NAT forward it and add CALL_PUBLIC_IP=<your public ip> to $ENV_FILE, then restart budgie."
say ""

if [ "$where" = 2 ]; then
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
say "Phone notifications: sign up at https://budgiechat.com, add your workspace there"
say "and paste its key in Budgie's admin page, under Push. No restart needed."
say ""
say "Settings: $ENV_FILE (then: sudo systemctl restart budgie)"
say "Logs:     journalctl -u budgie -f"
say "Update:   run this script again"
