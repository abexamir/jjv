#!/bin/sh
# End-to-end test of TUN mode. It takes over this machine's network for a moment and needs
# passwordless sudo, so it is meant for CI or a throwaway machine. No VPN server is involved: the
# "server" sends traffic straight out, and a block rule and DNS answers show what was captured.
set -eu

jjv=${1:?usage: test-tun.sh JJV_BINARY}
dir=$(mktemp -d)
export JJV_CONFIG="$dir/config" JJV_STATE="$dir/state"
mkdir -p "$JJV_CONFIG/nodes" "$JJV_STATE"
echo '{"name":"fake","outbound":{"protocol":"freedom"}}' >"$JJV_CONFIG/nodes/fake.json"
echo '{"node":"fake","port":18080,"mode":"tun"}' >"$JJV_CONFIG/config.json"

finish() {
	code=$?
	[ $code = 0 ] || {
		echo "--- failed; state at that point:"
		cat "$dir/wire" || true
		cat "$JJV_STATE/xray.log" || true
		if [ "$(uname)" = Darwin ]; then
			scutil --dns | head -40
			netstat -rn -f inet | head -40
		else
			ip route
			resolvectl status || cat /etc/resolv.conf
		fi
	}
	[ ! -f "$JJV_STATE/xray.pid" ] || sudo kill -9 "$(cat "$JJV_STATE/xray.pid")" 2>/dev/null || true
	rm -rf "$dir"
	exit $code
}
trap finish EXIT

ok() { echo "ok: $*"; }
fail() {
	echo "FAIL: $*"
	exit 1
}
web() { curl -4 -sS -o /dev/null -m 20 "https://$1/"; }
# Looks up a name nobody has cached while watching the physical interface for it. Only UDP: the
# tunnel itself may ask over TCP, which the fake server here sends out in the clear.
dns_leaks() {
	if [ "$(uname)" = Darwin ]; then
		wire=$(route -n get default | awk '/interface:/ { print $2 }')
	else
		wire=$(ip route show default | awk '{ print $5; exit }')
	fi
	name="jjv-test-$$-$(date +%s).example.net"
	# shellcheck disable=SC2024 # the file is meant to be ours, not root's
	sudo tcpdump -lni "$wire" udp port 53 >"$dir/wire" 2>/dev/null &
	sleep 3
	python3 -c 'import socket, sys
try: socket.getaddrinfo(sys.argv[1], 443)
except OSError: pass' "$name"
	sleep 2
	sudo pkill tcpdump || true
	# The name with a local search domain appended belongs to the local network, so ignore that.
	grep -F "$name. " "$dir/wire"
}
# One NTP exchange.
udp() {
	python3 -c 'import socket
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(5)
for host in ("time.cloudflare.com", "time.google.com", "time.apple.com"):
    try:
        s.sendto(b"\x1b" + 47 * b"\0", (host, 123))
        if s.recv(100): raise SystemExit(0)
    except OSError: pass
raise SystemExit(1)'
}
check_normal() {
	sleep 2
	web example.com || fail "$1: no network"
	if [ "$(uname)" = Darwin ]; then
		! scutil --dns | grep -q 198.18.0.5 || fail "$1: DNS setting left behind"
		! netstat -rn -f inet | grep -q '^128.*utun' || fail "$1: routes left behind"
	else
		! ip route | grep -q jjv0 || fail "$1: routes left behind"
	fi
	ok "$1"
}

check_normal "network before"
if udp; then has_udp=true; else has_udp=false && echo "skip UDP: this network has none"; fi
dns_leaks || fail "the DNS check sees nothing even without the tunnel"
"$jjv" rule block example.com
"$jjv" up
[ "$(id -u)" = "$(stat -c %u "$JJV_STATE/xray.pid" 2>/dev/null || stat -f %u "$JJV_STATE/xray.pid")" ] || fail "state files belong to root"
sleep 1
web www.cloudflare.com || fail "no traffic through the tunnel"
ok "traffic flows"
if $has_udp; then
	udp || fail "no UDP through the tunnel"
	ok "UDP flows"
fi
! web example.com 2>/dev/null || fail "example.com was not blocked, so it went around the tunnel"
ok "traffic is captured"
! dns_leaks || fail "DNS went around the tunnel"
ok "DNS is captured"
"$jjv" status
"$jjv" restart
web www.cloudflare.com || fail "no traffic after restart"
ok "restart"
"$jjv" down
check_normal "network after down"
"$jjv" up
sudo kill -9 "$(cat "$JJV_STATE/xray.pid")"
check_normal "network after a crash"
