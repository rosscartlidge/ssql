#!/bin/bash
# install.sh: the public ssql FAQ, in an LXD container behind Tailscale
# Funnel (DFC174, after DFC171). It is the only FAQ instance: the LAN and
# tailnet one is retired, so the safety work goes into this one path.
#
#   scripts/faq/install.sh stage            build the app tree from HEAD (as you)
#   scripts/faq/install.sh base             (re)build the base image: Ubuntu + bubblewrap + a faq user
#   scripts/faq/install.sh install          recreate the container from the image and the stage
#   scripts/faq/install.sh probe            check the walls from inside; fails on a surprise
#   scripts/faq/install.sh status           the filter, the container, health, today's log, Funnel
#   scripts/faq/install.sh check [URL]      ask it through Funnel, as a visitor and a terminal would
#   scripts/faq/install.sh funnel on|off    Ross's step, never Claude's
#   sudo scripts/faq/install.sh filter      (re)install the host's Ollama filter (a system unit)
#   sudo scripts/faq/install.sh retire-host remove the old host instance (the ssql-faq user), once
#
# After a change: stage, install, probe (and check once Funnel is on).
# Every step but filter and retire-host runs as you, with no sudo (you are
# in the lxd group and Tailscale's operator).
#
# The layout:
#
#   Funnel :8443 -> tailscaled -> host 127.0.0.1:8485 -[proxy web]-> container 127.0.0.1:8485 (ssql-faq -serve)
#   container 127.0.0.1:11434 -[proxy ollama, bind=instance]-> host 127.0.0.1:11435 (Ollama filter) -> Ollama
#
# The container has no network card: those two proxies are its whole
# network. It holds none of your files; the one host directory mounted in
# is the log's. It is rebuilt from the image on every install.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
CT=ssql-faq
IMAGE=ssql-faq-base
WEB_PORT=8485                       # in the container, and on the host for Funnel
HOST_WEB_PORT=${SSQL_FAQ_PORT:-8485} # another only to try a container beside a running one
FILTER_PORT=11435                   # the host's filter (jactl's is 11436, Ollama 11434)
FUNNEL_PORT=8443                    # 443 is the llama bridge's tailnet serve; jactl has 10000
MODEL=gemma4:26b
STAGE=${XDG_CACHE_HOME:-$HOME/.cache}/ssql-faq-stage
STATE=$HOME/.local/state/ssql-faq-public # the log, on the host, mounted into the container
APP=/opt/ssql-faq
LIBEXEC=/usr/local/libexec/ssql-faq
FILTER_UNIT=ssql-faq-ollama-filter.service
# The faq user is uid 1000 in the container, so the log it writes to the
# shifted state mount is owned by uid 1000 on the host (you) and you can
# read it. That holds for that mount only: the container's processes are
# unprivileged uids (1000000+) on the host.
FAQ_UID=1000

say() { printf '== %s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
repo() { git -C "$HERE" rev-parse --show-toplevel; }

stage() {
	local r
	r=$(repo)
	say "stage: $STAGE from HEAD"
	local rev
	rev=$(git -C "$r" rev-parse --short=8 HEAD)
	if [ -n "$(git -C "$r" status --porcelain -- doc README.md CHANGELOG.md cmd/ssql-playground/data scripts/faq scripts/docsearch)" ]; then
		# A trial beside the running FAQ (SSQL_FAQ_PORT) may run uncommitted
		# code; the docs are still HEAD's, and the revision says so.
		[ "${SSQL_FAQ_DIRTY:-}" = 1 ] || die "uncommitted changes in the docs or the faq: the public copy is built from HEAD; commit first (or SSQL_FAQ_DIRTY=1 for a trial)"
		rev=$rev+dirty
	fi
	(cd "$HERE" && go test ./... >/dev/null) || die "go test fails in scripts/faq"
	rm -rf "$STAGE"
	mkdir -p "$STAGE/app/bin" "$STAGE/app/repo/doc/research"
	# The committed user docs and sample data only: no journals, no claude/
	# notes, no research docs, no source.
	git -C "$r" archive HEAD README.md CHANGELOG.md go.mod 'doc/*.md' doc/codelab-data cmd/ssql-playground/data |
		tar -x -C "$STAGE/app/repo"
	# A pathspec's * crosses /, so doc/*.md brought the research docs too.
	find "$STAGE/app/repo/doc" -mindepth 2 -name '*.md' -delete
	mkdir -p "$STAGE/app/repo/doc/research" # docsearch finds its root by go.mod and doc/research
	cp "$r/.docsearch-cache.jsonl" "$STAGE/app/repo/" 2>/dev/null || true
	(cd "$r" && CGO_ENABLED=0 go build -trimpath -tags slim -ldflags "-s -w" -o "$STAGE/app/bin/ssql" ./cmd/ssql)
	(cd "$HERE" && CGO_ENABLED=0 go build -trimpath -o "$STAGE/app/bin/ssql-faq" .)
	(cd "$r/scripts/docsearch" && CGO_ENABLED=0 go build -trimpath -o "$STAGE/app/bin/docsearch" .)
	echo "$rev" >"$STAGE/app/REVISION"
	cp "$HERE/ssql-faq-public.service" "$HERE/$FILTER_UNIT" "$STAGE/"
	# Embed the copy's chunks now, as you, so the service's first question
	# does not: the service sees the app tree read-only.
	(cd "$STAGE/app/repo" && "$STAGE/app/bin/docsearch" -k 1 warm-up >/dev/null)
	echo "   staged $(cat "$STAGE/app/REVISION"): $(du -sh "$STAGE" | cut -f1)"
}

# filter installs the host's Ollama filter from the stage: a system unit
# under a dynamic user (DFC171 §5), so it needs root.
filter() {
	[ "$(id -u)" = 0 ] || die "filter needs root: sudo $0 filter"
	local src=${SUDO_USER:+$(getent passwd "$SUDO_USER" | cut -d: -f6)/.cache/ssql-faq-stage}
	[ -x "$src/app/bin/ssql-faq" ] || die "no stage at $src: run $0 stage first, as you"
	say "filter: $FILTER_UNIT on 127.0.0.1:$FILTER_PORT"
	install -d -m 755 "$LIBEXEC"
	install -m 755 "$src/app/bin/ssql-faq" "$LIBEXEC/ssql-faq"
	install -m 644 "$src/$FILTER_UNIT" "/etc/systemd/system/$FILTER_UNIT"
	systemctl daemon-reload
	systemctl enable "$FILTER_UNIT" >/dev/null 2>&1
	systemctl restart "$FILTER_UNIT"
	local code=""
	for _ in $(seq 20); do
		code=$(curl -s -o /dev/null -w '%{http_code}' -d '{"model":"x"}' "http://127.0.0.1:$FILTER_PORT/api/pull" || true)
		[ "$code" = 403 ] && break
		sleep 0.5
	done
	[ "$code" = 403 ] || die "the filter answered /api/pull with '$code', want 403"
}

base() {
	say "base: $IMAGE from ubuntu:24.04"
	local b=$CT-builder
	lxc delete --force "$b" >/dev/null 2>&1 || true
	lxc launch ubuntu:24.04 "$b" >/dev/null
	lxc exec "$b" -- cloud-init status --wait >/dev/null 2>&1 || true
	lxc exec "$b" -- bash -euc '
		export DEBIAN_FRONTEND=noninteractive
		apt-get -qq update
		apt-get -qq -y upgrade >/dev/null
		apt-get -qq -y install bubblewrap >/dev/null
		# Nothing listening but the FAQ: no ssh server, no snapd.
		apt-get -qq -y purge openssh-server snapd >/dev/null 2>&1 || true
		apt-get -qq -y autoremove >/dev/null
		userdel --remove ubuntu 2>/dev/null || true
		useradd --create-home --uid 1000 --shell /usr/sbin/nologin faq
		loginctl enable-linger faq
		apt-get -qq clean'
	lxc stop "$b"
	lxc image delete "$IMAGE" >/dev/null 2>&1 || true
	lxc publish "$b" --alias "$IMAGE" >/dev/null
	lxc delete "$b"
}

asfaq() {
	lxc exec "$CT" --user $FAQ_UID --group $FAQ_UID --cwd /home/faq --env XDG_RUNTIME_DIR=/run/user/$FAQ_UID --env HOME=/home/faq -- "$@"
}

# install_ct, not install: a function hides the command of its name from
# the whole script, and filter and retire-host use coreutils install.
install_ct() {
	say "install: $CT from $IMAGE (host 127.0.0.1:$HOST_WEB_PORT)"
	[ -x "$STAGE/app/bin/ssql-faq" ] || die "run $0 stage first"
	lxc image info "$IMAGE" >/dev/null 2>&1 || die "no image $IMAGE: run $0 base"
	systemctl is-active --quiet "$FILTER_UNIT" || die "the Ollama filter is not running: sudo $0 filter"
	mkdir -p "$STATE"
	chmod 700 "$STATE"
	lxc delete --force "$CT" >/dev/null 2>&1 || true
	lxc init "$IMAGE" "$CT" >/dev/null
	lxc config set "$CT" boot.autostart=true security.nesting=true limits.memory=4GiB limits.cpu=4 limits.processes=2000
	lxc config device add "$CT" eth0 none >/dev/null
	lxc config device add "$CT" web proxy listen=tcp:127.0.0.1:$HOST_WEB_PORT connect=tcp:127.0.0.1:$WEB_PORT >/dev/null
	lxc config device add "$CT" ollama proxy bind=instance listen=tcp:127.0.0.1:11434 connect=tcp:127.0.0.1:$FILTER_PORT >/dev/null
	lxc config device add "$CT" state disk source="$STATE" path=/var/lib/ssql-faq shift=true >/dev/null
	lxc start "$CT"
	for _ in $(seq 30); do lxc exec "$CT" -- test -d /run/user/$FAQ_UID 2>/dev/null && break; sleep 1; done
	lxc exec "$CT" -- mkdir -p "$APP"
	tar -C "$STAGE/app" -cf - . | lxc exec "$CT" -- tar -C "$APP" -xf -
	lxc exec "$CT" -- bash -euc "
		chown -R root:root $APP && chmod -R u=rwX,go=rX $APP
		chown faq:faq /var/lib/ssql-faq && chmod 0700 /var/lib/ssql-faq
		install -d -o faq -g faq /home/faq/.cache /home/faq/.config/systemd/user
	"
	lxc file push "$STAGE/ssql-faq-public.service" "$CT/home/faq/.config/systemd/user/ssql-faq.service" --uid $FAQ_UID --gid $FAQ_UID >/dev/null
	asfaq systemctl --user daemon-reload
	asfaq systemctl --user enable --now ssql-faq.service >/dev/null 2>&1
	say "waiting for the service (its warm-up loads the model)"
	for _ in $(seq 90); do
		curl -s -o /dev/null "http://127.0.0.1:$HOST_WEB_PORT/api/health" -H "Host: localhost" && break
		sleep 2
	done
	curl -sf "http://127.0.0.1:$HOST_WEB_PORT/api/health" -H "Host: localhost" | sed 's/^/   /' ||
		die "the service did not come up: lxc exec $CT -- journalctl --user-unit ssql-faq -n 30 (as faq: $0 logs)"
	echo
	echo "   app $(lxc exec "$CT" -- cat $APP/REVISION)"
}

# probe asserts the walls from inside the container. Each check prints ok
# or FAIL; any FAIL fails the script. Watch a check fail before trusting it
# (DFC174 §4).
probe() {
	say "probe: $CT"
	local fails=0
	must() { # name, then a command that must succeed
		local name=$1
		shift
		if "$@" >/dev/null 2>&1; then echo "   ok    $name"; else echo "   FAIL  $name"; fails=$((fails + 1)); fi
	}
	refused() { ! asfaq timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2"; }
	must "no network card but lo" bash -c "[ \"\$(lxc exec $CT -- ls /sys/class/net)\" = lo ]"
	must "nesting on (the jail needs it)" bash -c "[ \"\$(lxc config get $CT security.nesting)\" = true ]"
	must "the filter answers a chat with $MODEL" bash -c "lxc exec $CT --user $FAQ_UID --group $FAQ_UID -- curl -sf -o /dev/null -d '{\"model\":\"$MODEL\",\"messages\":[],\"keep_alive\":\"30m\"}' http://127.0.0.1:11434/api/chat"
	must "the filter refuses /api/pull" bash -c "[ \"\$(lxc exec $CT -- curl -s -o /dev/null -w '%{http_code}' -d '{\"model\":\"x\"}' http://127.0.0.1:11434/api/pull)\" = 403 ]"
	must "the filter refuses another model" bash -c "[ \"\$(lxc exec $CT -- curl -s -o /dev/null -w '%{http_code}' -d '{\"model\":\"llama3\",\"messages\":[]}' http://127.0.0.1:11434/api/chat)\" = 403 ]"
	must "no route to the LAN" refused 192.168.4.132 22
	must "no route to the tailnet" refused 100.106.137.79 22
	must "no route to the internet" refused 1.1.1.1 443
	for p in 11435 11436 8765 8484 8487 22; do
		must "host loopback :$p unreachable" refused 127.0.0.1 $p
	done
	must "no home directory of Ross's" bash -c "! lxc exec $CT -- test -e /home/rossc"
	must "the app tree is read-only to faq" bash -c "! asfaq touch $APP/bin/x"
	must "a jailed pipeline runs on the sample data" bash -c "[ \"\$(curl -s -H 'Host: localhost' -H 'Content-Type: application/json' -d '{\"question\":\"how many employees are in each department?\"}' http://127.0.0.1:$HOST_WEB_PORT/api/ask | jq -r '.status + \" \" + .ran_on')\" = 'verified sample' ]"
	must "the service refuses a tailnet address" bash -c "! curl -s --max-time 3 -o /dev/null http://100.106.137.79:$HOST_WEB_PORT/"
	must "the log reached the host, readable by you" test -r "$STATE/questions.jsonl"
	# systemd-resolved's stub (127.0.0.53%lo, .54) listens too: no NIC, nothing to resolve to.
	must "nothing listens in the container but the FAQ and the proxy" bash -c "[ \"\$(lxc exec $CT -- ss -tlnH | awk '{print \$4}' | grep -v '^127\.0\.0\.5[34][:%]' | sort | tr '\n' ' ')\" = '127.0.0.1:11434 127.0.0.1:$WEB_PORT ' ]"
	[ "$fails" = 0 ] || die "$fails check(s) failed"
}

status() {
	say "Ollama filter (host)"
	echo "   $FILTER_UNIT: $(systemctl is-active "$FILTER_UNIT")"
	say "container"
	lxc list "$CT" -c ns --format csv | sed 's/^/   /'
	say "service"
	asfaq systemctl --user --no-pager status ssql-faq.service 2>&1 | sed -n '1,3p'
	say "health (today's answered and refused questions)"
	curl -s --max-time 5 -H 'Host: localhost' "http://127.0.0.1:$HOST_WEB_PORT/api/health" | sed 's/^/   /'
	echo
	say "today's answers by status ($STATE/questions.jsonl)"
	if [ -s "$STATE/questions.jsonl" ]; then
		jq -r --arg d "$(date -u +%F)" 'select(has("status") and .time >= $d) | .status' "$STATE/questions.jsonl" | sort | uniq -c | sed 's/^/ /'
	else
		echo "   nothing asked yet"
	fi
	say "Funnel (on: $0 funnel on)"
	tailscale funnel status 2>&1 | grep -A1 ":$FUNNEL_PORT" || echo "   off on :$FUNNEL_PORT"
}

funnel() {
	case ${1:-} in
	on) tailscale funnel --bg --https=$FUNNEL_PORT "http://127.0.0.1:$WEB_PORT" ;;
	off) tailscale funnel --https=$FUNNEL_PORT off ;;
	*) die "funnel on|off" ;;
	esac
}

# retire-host removes the host instance the container replaces (DFC169
# §11.4: the ssql-faq user, its user unit, its nftables rule). Its logs are
# copied first to $STATE/host-instance/, owned by whoever ran sudo, and
# review.sh -old reads them. The Ollama filter stays.
retire_host() {
	[ "$(id -u)" = 0 ] || die "retire-host needs root: sudo $0 retire-host"
	[ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ] || die "run it through sudo, as the owner of the logs"
	local user=ssql-faq home=/var/lib/ssql-faq owner_home dest
	owner_home=$(getent passwd "$SUDO_USER" | cut -d: -f6)
	dest=$owner_home/.local/state/ssql-faq-public/host-instance
	if getent passwd "$user" >/dev/null; then
		say "retire-host: copying the host instance's logs to $dest"
		install -d -o "$SUDO_USER" -g "$SUDO_USER" -m 700 "$owner_home/.local/state/ssql-faq-public" "$dest"
		for f in "$home/.local/state/ssql-faq/questions.jsonl.1" "$home/.local/state/ssql-faq/questions.jsonl"; do
			[ -f "$f" ] && install -o "$SUDO_USER" -g "$SUDO_USER" -m 600 "$f" "$dest/"
		done
		say "retire-host: stopping the host instance"
		systemctl --user -M "$user@" disable --now ssql-faq-public.service 2>/dev/null || true
		loginctl disable-linger "$user" || true
		loginctl terminate-user "$user" 2>/dev/null || true
	fi
	say "retire-host: removing its network rule"
	systemctl disable --now ssql-faq-net.service 2>/dev/null || true
	rm -f /etc/systemd/system/ssql-faq-net.service /etc/ssql-faq/public.nft
	rmdir /etc/ssql-faq 2>/dev/null || true
	nft delete table inet ssql_faq 2>/dev/null || true
	systemctl daemon-reload
	if getent passwd "$user" >/dev/null; then
		say "retire-host: removing the $user user and $home"
		for _ in $(seq 20); do pgrep -u "$user" >/dev/null || break; sleep 0.5; done
		pgrep -u "$user" >/dev/null && die "$user still has processes: $(pgrep -u "$user" -a | head -3)"
		userdel "$user"
		rm -rf "$home"
		getent group "$user" >/dev/null && groupdel "$user"
	fi
	if ss -tlnH "sport = :$WEB_PORT" | grep -q .; then
		die "something still listens on :$WEB_PORT"
	fi
	echo "   done: 127.0.0.1:$WEB_PORT is free for the container; now, as you: $0 install && $0 probe"
}

# check asks the public FAQ, at its Funnel address (or URL), what a visitor
# and a terminal would: the page, a question as a script (DFC169 §12.20),
# the refusals that need no model, and a ?q=&columns= link in headless
# Chrome (§12.19). Two questions reach the model and the log. It never runs
# the script it gets back: that comes from a model.
check() {
	local url=${1:-} fails=0 tmp code
	if [ -z "$url" ]; then
		url=$(tailscale funnel status --json | jq -r --arg p "http://127.0.0.1:$WEB_PORT" '. as $s | .AllowFunnel // {} | keys[] |
			select($s.Web[.].Handlers["/"].Proxy == $p) | "https://" + .' | head -1)
		[ -n "$url" ] || die "check: no Funnel address proxies to 127.0.0.1:$WEB_PORT; give the URL: $0 check URL"
	fi
	url=${url%/}
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' RETURN
	pass() { echo "PASS  $*"; }
	fail() {
		echo "FAIL  $*"
		fails=$((fails + 1))
	}
	echo "checking $url"
	# A request that gets no answer writes no file: start each one empty.
	touch "$tmp/page.html" "$tmp/health" "$tmp/r" "$tmp/answer.sh" "$tmp/dom.html"

	# The page, and whether its script is HEAD's.
	code=$(curl -s -o "$tmp/page.html" -w '%{http_code}' --max-time 15 "$url/") || code=000
	if [ "$code" = 200 ] && grep -q 'function fromLink' "$tmp/page.html"; then
		pass "the page (200, with ?q=/&columns= links)"
	else
		fail "the page: HTTP $code, or no fromLink in it"
	fi
	sed -n '/^<script>$/,/^<\/script>$/p' "$tmp/page.html" >"$tmp/served.js"
	git -C "$(repo)" show HEAD:scripts/faq/page.html | sed -n '/^<script>$/,/^<\/script>$/p' >"$tmp/head.js"
	if [ "$code" != 200 ]; then
		: # no page to compare
	elif cmp -s "$tmp/served.js" "$tmp/head.js"; then
		echo "      its script is HEAD's ($(git -C "$(repo)" rev-parse --short=8 HEAD)); the app is $(lxc exec "$CT" -- cat $APP/REVISION 2>/dev/null)"
	else
		echo "NOTE  its script differs from HEAD's: stage and install to bring it up to date"
	fi
	code=$(curl -s -o "$tmp/health" -w '%{http_code}' --max-time 15 "$url/api/health") || code=000
	if [ "$code" = 200 ] && jq -e '.public == true' "$tmp/health" >/dev/null 2>&1; then
		pass "health says public: $(jq -c '{model, busy, today}' "$tmp/health")"
	else
		fail "health: HTTP $code, or not the public FAQ"
	fi

	# Refusals that need no model.
	code=$(curl -s -o "$tmp/r" -w '%{http_code}' --max-time 15 --json '{"question":""}' "$url/api/ask?format=sh") || code=000
	if [ "$code" = 400 ] && grep -qx "echo 'ssql FAQ: ask a question' >&2" "$tmp/r" && [ "$(tail -1 "$tmp/r")" = "exit 1" ]; then
		pass "an empty question: 400, a script that says why and exits 1"
	else
		fail "an empty question: HTTP $code: $(head -c 200 "$tmp/r")"
	fi
	code=$(curl -s -o "$tmp/r" -w '%{http_code}' --max-time 15 --json '{"question":"x"}' "$url/api/ask?format=html") || code=000
	[ "$code" = 400 ] && pass "an unknown format: 400" || fail "an unknown format: HTTP $code"
	code=$(curl -s -o "$tmp/r" -w '%{http_code}' --max-time 15 -H 'Content-Type: text/plain' -d '{"question":"x"}' "$url/api/ask") || code=000
	[ "$code" = 415 ] && pass "a POST that is not JSON (a cross-site form): 415" || fail "a POST that is not JSON: HTTP $code"

	# A question as a script: its shape only.
	code=$(curl -s -o "$tmp/answer.sh" -w '%{http_code}' --max-time 180 \
		--json '{"question":"how many employees are in each department?"}' "$url/api/ask?format=sh") || code=000
	if [ "$code" = 200 ] && [ "$(head -1 "$tmp/answer.sh")" = '#!/bin/bash' ] &&
		grep -qx '# how many employees are in each department?' "$tmp/answer.sh" &&
		tail -1 "$tmp/answer.sh" | grep -q '^ssql from employees\.csv |'; then
		pass "a question as a script: $(tail -1 "$tmp/answer.sh")"
	else
		fail "a question as a script: HTTP $code:"
		sed 's/^/        /' "$tmp/answer.sh"
	fi

	# A link with your columns, in a browser.
	local chrome
	chrome=$(command -v google-chrome || command -v chromium || command -v google-chrome-stable || true)
	if [ -z "$chrome" ]; then
		echo "SKIP  a ?q=&columns= link: no chrome/chromium"
	else
		timeout 240 "$chrome" --headless=new --disable-gpu --no-sandbox --user-data-dir="$tmp/chrome" \
			--virtual-time-budget=180000 --dump-dom \
			"$url/?q=total+amount+per+customer&columns=order_id,customer,amount" >"$tmp/dom.html" 2>/dev/null || true
		if grep -q '<span class="badge verified">checked against your columns' "$tmp/dom.html"; then
			pass "a ?q=&columns= link: $(grep -o 'ssql from data\.csv[^<]*' "$tmp/dom.html" | head -1)"
		else
			fail "a ?q=&columns= link: no answer checked against the columns ($(grep -o '<span class="badge [^"]*">[^<]*' "$tmp/dom.html" | grep -v esc | head -1))"
		fi
	fi

	if [ "$fails" -gt 0 ]; then
		echo "check: $fails failed" >&2
		return 1
	fi
	echo "check: all passed"
}

case ${1:-} in
stage) stage ;;
filter) filter ;;
base) base ;;
install) install_ct ;;
probe) probe ;;
status) status ;;
check) check "${2:-}" ;;
funnel) funnel "${2:-}" ;;
retire-host) retire_host ;;
*)
	sed -n '2,19p' "$0"
	exit 2
	;;
esac
