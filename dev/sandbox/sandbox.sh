#!/bin/sh
# Drive the kith sandbox: Headscale plus alpha, bravo, charlie on one tailnet.
#
#   ./sandbox.sh up [--local]      start; --local builds kith from this checkout
#   ./sandbox.sh kith <node> ARGS  run kith on a node (stdin is passed through)
#   ./sandbox.sh agent <node>      start `kith agent` in the background on a node
#   ./sandbox.sh logs <node>       show that node's Agent log
#   ./sandbox.sh sh <node>         shell on a node
#   ./sandbox.sh status            the tailnet as Headscale sees it
#   ./sandbox.sh down              stop, keeping state
#   ./sandbox.sh reset             stop and delete all state
set -eu
cd "$(dirname "$0")"

NODES="alpha bravo charlie"
dc() { docker compose "$@"; }
hs() { dc exec -T headscale headscale "$@"; }
die() {
	echo "sandbox: $*" >&2
	exit 1
}

node_arg() {
	case " $NODES " in
	*" ${1:-} "*) ;;
	*) die "node must be one of: $NODES" ;;
	esac
}

up() {
	source=release
	[ "${1:-}" = --local ] && source=local
	export KITH_SOURCE="$source"

	# Build with the current Docker context's own builder, not whatever
	# buildx builder happens to be the default.
	docker buildx build --builder "$(docker context show)" --load \
		--target "$source" --build-arg "KITH_VERSION=${KITH_VERSION:-v0.1.0-rc.1}" \
		-t "kith-sandbox-node:$source" -f Dockerfile ../..
	if [ ! -s certs/headscale.crt ]; then
		mkdir -p certs
		docker run --rm -v "$PWD/certs:/c" alpine:3.22 sh -euc '
			apk add -q openssl
			openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
				-days 3650 -subj /CN=headscale -addext subjectAltName=DNS:headscale \
				-keyout /c/headscale.key -out /c/headscale.crt 2>/dev/null
			chmod 644 /c/headscale.key'
	fi
	dc up -d headscale
	i=0
	until hs users list >/dev/null 2>&1; do
		i=$((i + 1))
		[ $i -lt 30 ] || die "Headscale did not start; see: docker compose logs headscale"
		sleep 1
	done

	hs users list -o json | grep -q '"name": *"kith"' || hs users create kith >/dev/null
	id="$(hs users list -o json | tr -d ' \t\n' | sed -n 's/.*"id":\([0-9]*\),"name":"kith".*/\1/p')"
	[ -n "$id" ] || die "cannot find Headscale user kith"
	key="$(hs preauthkeys create --user "$id" --reusable --expiration 24h -o json |
		tr -d ' \t\n' | sed -n 's/.*"key":"\([^"]*\)".*/\1/p')"
	[ -n "$key" ] || die "cannot create a Headscale pre-auth key"
	printf 'KITH_SOURCE=%s\nTS_AUTHKEY=%s\n' "$source" "$key" >.env

	dc up -d $NODES
	for n in $NODES; do
		printf 'waiting for %s on the tailnet' "$n"
		i=0
		until dc exec -T "$n" tailscale status --json 2>/dev/null | grep -q '"BackendState": *"Running"'; do
			i=$((i + 1))
			[ $i -lt 60 ] || die "$n did not join; see: docker compose logs $n"
			printf .
			sleep 1
		done
		echo " ok"
	done
	status
	echo
	dc exec -T alpha kith version | head -n 1
}

status() { hs nodes list; }

cmd="${1:-}"
[ $# -gt 0 ] && shift
case "$cmd" in
up) up "$@" ;;
down) dc down ;;
reset)
	dc down -v
	rm -rf .env certs
	;;
status) status ;;
kith)
	node_arg "${1:-}"
	n="$1"
	shift
	if [ -t 0 ]; then dc exec "$n" kith "$@"; else dc exec -T "$n" kith "$@"; fi
	;;
agent)
	node_arg "${1:-}"
	dc exec -d "$1" sh -c 'kith agent >/root/agent.log 2>&1'
	echo "Agent started on $1; ./sandbox.sh logs $1"
	;;
logs)
	node_arg "${1:-}"
	dc exec -T "$1" cat /root/agent.log
	;;
sh)
	node_arg "${1:-}"
	dc exec "$1" sh
	;;
*)
	sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
	[ -z "$cmd" ] || exit 1
	;;
esac
