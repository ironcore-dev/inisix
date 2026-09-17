#!/usr/bin/env bash
# scripts/lab.sh — throwaway netns lab for inisixd + nftables ACL development.
#
#   ./scripts/lab.sh up          # build, create netns, start inisixd
#   ./scripts/lab.sh add lab1    # INI ADD: tap isx-lab1 + store record (+ ACL if wired)
#   ./scripts/lab.sh show        # observe nft state, links, routes
#   ./scripts/lab.sh shell       # interactive shell inside the netns
#   ./scripts/lab.sh del lab1    # INI DEL
#   ./scripts/lab.sh down        # kill inisixd, remove netns
#
# Attachment names are capped at 11 chars ("isx-" + name must fit IFNAMSIZ).

set -euo pipefail

NS="${NS:-inisixlab}"
LAB_DIR="${LAB_DIR:-/tmp/inisix-lab}"
BIN="$LAB_DIR/bin"
RUN="$LAB_DIR/run"
RUN_JSON_LOG="$RUN/inisixd.log"
PIDFILE="$RUN/inisixd.pid"
export INISIX_PREFIX_STORE="$RUN/prefixes.json"

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

die() { echo "lab: $*" >&2; exit 1; }

build() {
	command -v go >/dev/null || die "go not found in PATH"
	mkdir -p "$BIN" "$RUN"
	(cd "$REPO" && go build -o "$BIN/inisix" ./cmd/inisix && go build -o "$BIN/inisixd" ./cmd/inisixd)
}

preflight() {
	command -v ip  >/dev/null || die "ip not found (install iproute2)"
	command -v nft >/dev/null || die "nft not found (install nftables)"
	nft list ruleset >/dev/null 2>&1 || die "nf_tables unavailable on this kernel"
	[ -c /dev/net/tun ]            || die "/dev/net/tun missing (CONFIG_TUN?)"
}

up() {
	preflight
	ip netns del "$NS" 2>/dev/null || true
	ip netns add "$NS"
	ip netns exec "$NS" ip link set lo up

	if [ ! -s "$INISIX_PREFIX_STORE" ]; then
		"$BIN/inisix" init prefix 2001:db8:1ab::/48 64
		echo "lab: prefix store at $INISIX_PREFIX_STORE"
	fi

	ip netns exec "$NS" "$BIN/inisixd" >"$RUN_JSON_LOG" 2>&1 &
	echo $! >"$PIDFILE"
	echo "lab: ns '$NS' up, inisixd pid $(cat "$PIDFILE") (log: $RUN_JSON_LOG)"
	echo "lab: try: $0 add lab1 && $0 show"
}

down() {
	[ -f "$PIDFILE" ] && kill "$(cat "$PIDFILE")" 2>/dev/null || true
	rm -f "$PIDFILE"
	ip netns del "$NS" 2>/dev/null || true
	echo "lab: down"
}

add() {
	local name="$1" host="${2:-$1}"
	local tap="isx-$name"
	[ ${#tap} -le 15 ] || die "attachment name too long: isx-$name exceeds IFNAMSIZ-1"
	printf '{"name":"%s","hostname":"%s"}' "$name" "$host" \
		| INI_COMMAND=ADD INISIX_MODE=tap ip netns exec "$NS" "$BIN/inisix"
}

del() {
	printf '{"name":"%s"}' "$1" \
		| INI_COMMAND=DEL INISIX_MODE=tap ip netns exec "$NS" "$BIN/inisix"
}

show() {
	echo "== links =="
	ip -netns "$NS" -br link 2>/dev/null || ip netns exec "$NS" ip -br link
	echo "== routes/addresses =="
	ip netns exec "$NS" ip -6 route show 2>/dev/null | grep -v fe80 || true
	ip netns exec "$NS" ip -6 addr show 2>/dev/null | grep -A2 isx || true
	echo "== table ip6 inisix =="
	ip netns exec "$NS" nft list table ip6 inisix 2>&1 || true
}

shell() {
	export NS LAB_DIR
	exec ip netns exec "$NS" bash --rcfile <(echo "PS1='[lab:$NS] \w\$ '")
}

# Build as the invoking user, then re-exec as root keeping the environment.
[ "$(id -u)" -ne 0 ] && { build; exec sudo -E "$0" "$@"; }

case "${1:-}" in
	up)    up ;;
	down)  down ;;
	add)   [ $# -ge 2 ] || die "usage: $0 add <name> [hostname]"; add "$2" "${3:-}" ;;
	del)   [ $# -ge 2 ] || die "usage: $0 del <name>"; del "$2" ;;
	show)  show ;;
	shell) shell ;;
	*)     sed -n '3,11p' "$0"; exit 1 ;;
esac
