#!/bin/sh
# Drive the kith sandbox: Headscale plus alpha, bravo, charlie on one tailnet,
# and the shop demo app with its Postgres and fake payments API.
#
#   ./sandbox.sh up [--local]        start; --local builds kith from this checkout
#   ./sandbox.sh demo                set up project shop on the three nodes, start the app
#   ./sandbox.sh kith <node> ARGS    run kith on a node (stdin is passed through)
#   ./sandbox.sh open <node>         a terminal on a node, in the shop project
#                                    (/srv/shop, with its kith.yaml), as its user
#   ./sandbox.sh tui <node>          kith's TUI on a node, from /srv/shop
#   ./sandbox.sh app <node>          (re)start the shop app on a node in the
#                                    background: `kith run serve`
#   ./sandbox.sh stop <node>         stop that background app
#   ./sandbox.sh backup-sa <dev|prod>
#                                    a fake backup service account, for
#                                    BACKUP_SERVICE_ACCOUNT
#   ./sandbox.sh agent <node>        restart a node's Agent (it runs by itself once
#                                    the node is a Machine)
#   ./sandbox.sh offline <node>      stop a node's Agent and keep it stopped
#   ./sandbox.sh online <node>       let it run again
#   ./sandbox.sh logs <node> [app]   show that node's Agent log, or its app log
#   ./sandbox.sh db-password <dev|prod> <password>
#                                    change a database user's password in Postgres
#   ./sandbox.sh payments rotate <dev|prod>
#                                    give a payments account a new API key, print it
#   ./sandbox.sh payments keys       the keys payments accepts now
#   ./sandbox.sh sh <node>           shell on a node
#   ./sandbox.sh status              the tailnet as Headscale sees it
#   ./sandbox.sh down                stop, keeping state
#   ./sandbox.sh reset               stop and delete all state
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

# Helpers name their variables _<helper>_*: POSIX sh has no local
# variables, and callers keep their own in n, code and the like.

# on <node> <shell command>: run a command on a node, without a terminal.
on() { dc exec -T "$1" sh -c "$2"; }

# kx <node> ARGS: run kith on a node, without a terminal.
kx() {
	_kx_node="$1"
	shift
	dc exec -T "$_kx_node" kith "$@"
}

# wait_for <what> <node> <shell condition>: up to 60s.
wait_for() {
	_wait_i=0
	until on "$2" "$3" >/dev/null 2>&1; do
		_wait_i=$((_wait_i + 1))
		[ $_wait_i -lt 60 ] || die "timed out waiting for $1"
		sleep 1
	done
}

step() { printf '\n==> %s\n' "$*"; }

port() {
	case "$1" in
	alpha) echo 8081 ;;
	bravo) echo 8082 ;;
	charlie) echo 8083 ;;
	esac
}

up() {
	source=release
	[ "${1:-}" = --local ] && source=local
	export KITH_SOURCE="$source"

	# Build with the current Docker context's own builder, not whatever
	# buildx builder happens to be the default.
	docker buildx build --builder "$(docker context show)" --load \
		--target "$source" --build-arg "KITH_VERSION=${KITH_VERSION:-latest}" \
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

	dc up -d $NODES postgres payments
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
	echo "next: ./sandbox.sh demo"
}

status() { hs nodes list; }

# The shop app: (re)start `kith run serve` in /srv/shop, where its kith.yaml
# is. kith reads the secrets at start, so restarting is how the app picks up
# a changed secret.
app() {
	n="$1"
	stop_app "$n"
	on "$n" ': >/root/app.log'
	dc exec -d -w /srv/shop "$n" sh -c 'kith run serve >>/root/app.log 2>&1'
	i=0
	until on "$n" "grep -q -e 'shop: serving' -e '^kith:' /root/app.log"; do
		i=$((i + 1))
		[ $i -lt 15 ] || break
		sleep 1
	done
	on "$n" 'cat /root/app.log'
	if on "$n" 'pgrep -f "[s]hop serve" >/dev/null'; then
		echo "shop on $n: http://localhost:$(port "$n")"
	else
		die "the shop app did not start on $n; see above"
	fi
}

# stop_app <node>: stop the shop app started in the background by app.
stop_app() {
	on "$1" 'pkill -f "[s]hop serve"; while pgrep -f "[s]hop serve" >/dev/null; do sleep 1; done'
}

# shell_on <node> <command>: run a command on a node in /srv/shop, on this
# terminal, as a developer would on their laptop.
shell_on() {
	[ -t 0 ] || die "needs a terminal"
	dc exec -w /srv/shop -e TERM="${TERM:-xterm-256color}" -e COLORTERM="${COLORTERM:-}" \
		-e PS1="\$USER@$1:\\w\$ " "$1" $2
}

secret() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

# service_account <env>: the fake backup service account of an environment,
# as one line of JSON.
service_account() {
	printf '{"type":"service_account","project_id":"shop-sandbox","client_email":"backup-%s@shop-sandbox.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\\nnot-a-real-key-%s\\n-----END PRIVATE KEY-----\\n"}\n' "$1" "$(secret)"
}

# join_as <node> <member>: the node joins project shop with an Invite from
# alpha, and alpha approves it as a Machine of <member>.
join_as() {
	n="$1"
	member="$2"
	step "$n: join project shop; alpha approves it as member $member"
	code="$(kx alpha invite -p shop 2>/dev/null)"
	on "$n" 'rm -f /root/join.log'
	dc exec -d "$n" sh -c "kith join '$code' >/root/join.log 2>&1"
	wait_for "$n to ask to join" "$n" "grep -q -e '^Asked to join' -e '^kith:' /root/join.log"
	if on "$n" "grep -q '^kith:' /root/join.log"; then
		on "$n" 'cat /root/join.log' >&2
		die "$n could not ask to join"
	fi
	fp="$(on "$n" "sed -n 's/^fingerprint: *//p' /root/join.log" | cut -c1-16)"
	kx alpha machines approve "$fp" --member "$member" --yes -p shop
	wait_for "$n to be approved" "$n" "grep -q '^joined project' /root/join.log"
	on "$n" 'cat /root/join.log'
	# The node's Agent was already running (node.sh starts it once
	# machine.json exists, which join writes before approval), and
	# `kith join` does not nudge it. Until that Agent syncs with alpha, alpha
	# knows no address for the node and does not push to it. Restart it.
	on "$n" 'pkill -f "[k]ith agent"; true'
}

demo() {
	if kx alpha projects list --json 2>/dev/null | grep -q '"name": *"shop"'; then
		echo "project shop is already set up on alpha; ./sandbox.sh reset to start over"
		return 0
	fi

	step "alpha (alice): create project shop with environments dev and prod"
	kx alpha projects create shop --environments dev,prod --member alice
	kx alpha secrets upload -p shop -c dev - <<EOF
DB_PASSWORD=dev-db-1
DATABASE_URL='postgres://app_dev:\${DB_PASSWORD}@postgres:5432/app_dev?sslmode=disable'
SESSION_SECRET=$(secret)
PAYMENTS_API_KEY=pk_dev_sandbox_1
PUBLIC_BANNER='Team dev'
EOF
	kx alpha secrets upload -p shop -c prod - <<EOF
DB_PASSWORD=prod-db-1
DATABASE_URL='postgres://app_prod:\${DB_PASSWORD}@postgres:5432/app_prod?sslmode=disable'
SESSION_SECRET=$(secret)
PAYMENTS_API_KEY=pk_prod_sandbox_1
PUBLIC_BANNER='Production'
EOF
	for env in dev prod; do
		kx alpha secrets set BACKUP_SERVICE_ACCOUNT "$(service_account "$env")" -p shop -c "$env"
	done
	wait_for "alpha's Agent" alpha "netstat -ltn | grep -q ':5484 '"

	join_as bravo bob
	step "alpha: grant dev to bravo, and give bob a Branch config dev_bob"
	kx alpha grants add bravo dev -p shop
	kx alpha configs create dev_bob --grant alpha --grant bravo -p shop
	wait_for "bravo to read dev_bob" bravo "kith secrets -p shop -c dev_bob --sync"
	step "bravo (bob): override PUBLIC_BANNER in dev_bob and use it"
	kx bravo secrets set PUBLIC_BANNER "Bob's branch" -p shop -c dev_bob
	kx bravo use dev_bob -p shop

	join_as charlie ops
	step "alpha: grant prod, and only prod, to charlie (the server)"
	kx alpha grants add charlie prod -p shop
	wait_for "charlie to read prod" charlie "kith secrets -p shop -c prod --sync"
	kx charlie use prod -p shop

	for n in $NODES; do
		step "$n: start the shop app"
		app "$n"
	done
	echo
	echo "shop is up: alpha http://localhost:8081 (dev), bravo http://localhost:8082 (dev_bob),"
	echo "charlie http://localhost:8083 (prod). Scenarios to try: SCENARIOS.md"
	echo "Work as a developer would: ./sandbox.sh open alpha, then kith (the TUI) and r"
}

cmd="${1:-}"
[ $# -gt 0 ] && shift
case "$cmd" in
up) up "$@" ;;
demo) demo ;;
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
app)
	node_arg "${1:-}"
	app "$1"
	;;
stop)
	node_arg "${1:-}"
	stop_app "$1"
	echo "the shop app on $1 is stopped; run it again with ./sandbox.sh app $1, or from kith's TUI"
	;;
open)
	node_arg "${1:-}"
	echo "$1: /srv/shop holds the shop app and its kith.yaml. Try: kith (the TUI, then r), kith run seed"
	shell_on "$1" sh
	;;
tui)
	node_arg "${1:-}"
	shell_on "$1" kith
	;;
backup-sa)
	case "${1:-}" in dev | prod) service_account "$1" ;; *) die "backup-sa <dev|prod>" ;; esac
	;;
agent)
	node_arg "${1:-}"
	on "$1" 'rm -f /root/agent.off; pkill -f "[k]ith agent"; true'
	if on "$1" 'test -s /root/.local/share/kith/machine.json'; then
		echo "the Agent on $1 restarts within seconds; ./sandbox.sh logs $1"
	else
		echo "$1 is not a kith Machine yet; its Agent starts by itself once it is"
	fi
	;;
offline)
	node_arg "${1:-}"
	on "$1" 'touch /root/agent.off; pkill -f "[k]ith agent"; true'
	echo "the Agent on $1 is stopped until ./sandbox.sh online $1"
	;;
online)
	node_arg "${1:-}"
	on "$1" 'rm -f /root/agent.off'
	echo "the Agent on $1 starts within seconds"
	;;
logs)
	node_arg "${1:-}"
	case "${2:-agent}" in
	agent) on "$1" 'cat /root/agent.log' ;;
	app) on "$1" 'cat /root/app.log' ;;
	*) die "logs <node> [app]" ;;
	esac
	;;
db-password)
	case "${1:-}" in dev | prod) ;; *) die "db-password <dev|prod> <password>" ;; esac
	[ -n "${2:-}" ] || die "db-password <dev|prod> <password>"
	case "$2" in *"'"*) die "the password cannot contain a single quote" ;; esac
	dc exec -T postgres psql -q -U postgres -v ON_ERROR_STOP=1 \
		-c "ALTER ROLE app_$1 PASSWORD '$2'"
	echo "app_$1 now has password $2 in Postgres"
	;;
payments)
	case "${1:-}" in
	rotate)
		[ -n "${2:-}" ] || die "payments rotate <dev|prod>"
		dc exec -T payments /srv/shop/shop rotate "$2"
		;;
	keys) dc exec -T payments cat /data/keys ;;
	*) die "payments rotate <dev|prod> | payments keys" ;;
	esac
	;;
sh)
	node_arg "${1:-}"
	dc exec "$1" sh
	;;
*)
	sed -n '2,/^set -eu/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'
	[ -z "$cmd" ] || exit 1
	;;
esac
