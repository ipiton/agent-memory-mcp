#!/bin/bash
#
# T154: deploy/macos/memory-watchdog.sh against fake launchctl, curl, osascript
# and sysctl. Nothing of the machine is read or touched: no launchd, no network,
# no notifications. Runs the watchdog with /bin/bash, the 3.2 that launchd uses.
#
# Usage: scripts/memory-watchdog-smoke.sh

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WATCHDOG="$ROOT/deploy/macos/memory-watchdog.sh"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/memory-watchdog-smoke.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

FAKE="$WORK/fake"
BIN="$WORK/bin"
mkdir -p "$BIN" "$FAKE/svc" "$FAKE/down"

# fake/svc/<label> holds "runs last-exit-code"; no file = not loaded.
cat >"$BIN/launchctl" <<EOF
#!/bin/bash
f="$FAKE/svc/\${2##*/}"
if [ ! -f "\$f" ]; then echo "Could not find service" >&2; exit 113; fi
read -r runs code <"\$f"
printf '%s = {\n\tstate = running\n\truns = %s\n\tlast exit code = %s\n\tendpoints = {\n\t\tstate = active\n\t}\n}\n' "\${2##*/}" "\$runs" "\$code"
EOF
# fake/down/<port> present = that health URL times out.
cat >"$BIN/curl" <<EOF
#!/bin/bash
for url; do :; done
port="\${url##*:}"; port="\${port%%/*}"
if [ -f "$FAKE/down/\$port" ]; then exit 28; fi
EOF
cat >"$BIN/osascript" <<EOF
#!/bin/bash
printf '%s\n' "\$2" >>"$FAKE/notifications"
EOF
cat >"$BIN/sysctl" <<EOF
#!/bin/bash
printf '{ sec = %s, usec = 0 } Sat Nov 28 10:00:00 2026\n' "\$(cat "$FAKE/wake" 2>/dev/null || echo 0)"
EOF
chmod +x "$BIN"/*

CONFIG="$WORK/watchdog.conf"
cat >"$CONFIG" <<'EOF'
# test config
com.llamacpp.embeddinggemma     embedder  http://127.0.0.1:8090/health
sh.brew.agent-memory-mcp        http      http://127.0.0.1:18080/health
com.ipiton.moving-memory-http   http      http://127.0.0.1:18081/health
com.ipiton.playkot-memory-http  http      http://127.0.0.1:18082/health
com.llamacpp.logcap             job
EOF

STATE_DIR="$WORK/state"
FAILED=0

reset() {
	rm -rf "$STATE_DIR" "$FAKE/down"/* "$FAKE/notifications" "$FAKE/wake"
	for label in com.llamacpp.embeddinggemma sh.brew.agent-memory-mcp com.ipiton.moving-memory-http com.ipiton.playkot-memory-http; do
		echo "1 (never exited)" >"$FAKE/svc/$label"
	done
	echo "4 0" >"$FAKE/svc/com.llamacpp.logcap"
}

watchdog() { # [args]
	MEMORY_WATCHDOG_STATE_DIR="$STATE_DIR" MEMORY_WATCHDOG_INTERVAL=300 \
		MEMORY_WATCHDOG_RESTARTS=2 MEMORY_WATCHDOG_HEALTH_PASSES=3 \
		MEMORY_WATCHDOG_LAUNCHCTL="$BIN/launchctl" MEMORY_WATCHDOG_CURL="$BIN/curl" \
		MEMORY_WATCHDOG_OSASCRIPT="$BIN/osascript" MEMORY_WATCHDOG_SYSCTL="$BIN/sysctl" \
		/bin/bash "$WATCHDOG" "$@"
}

pass() { watchdog "$CONFIG"; }

notifications() {
	if [ -f "$FAKE/notifications" ]; then wc -l <"$FAKE/notifications" | tr -d ' '; else echo 0; fi
}

expect() { # name want-count [pattern]
	local got
	got="$(notifications)"
	if [ "$got" != "$2" ]; then
		echo "FAIL $1: $got notifications, want $2"
		[ -f "$FAKE/notifications" ] && sed 's/^/  | /' "$FAKE/notifications"
		FAILED=1
		return 0
	fi
	if [ -n "${3:-}" ] && ! grep -q "$3" "$FAKE/notifications"; then
		echo "FAIL $1: no notification matching '$3'"
		sed 's/^/  | /' "$FAKE/notifications"
		FAILED=1
		return 0
	fi
	echo "ok   $1"
}

# 1. Healthy services, stable runs: silence.
reset
pass
pass
expect "normal: two quiet passes" 0

# 2. runs jumps by more than K in one pass: one alert, not repeated while it loops.
reset
pass
echo "12 78" >"$FAKE/svc/com.ipiton.moving-memory-http"
pass
expect "restart loop: runs 1 -> 12" 1 "restart loop: com.ipiton.moving-memory-http started 11 times"
echo "25 78" >"$FAKE/svc/com.ipiton.moving-memory-http"
pass
expect "restart loop: still looping, no repeat" 1
echo "25 78" >"$FAKE/svc/com.ipiton.moving-memory-http"
pass
echo "40 78" >"$FAKE/svc/com.ipiton.moving-memory-http"
pass
expect "restart loop: stopped, then looping again" 2

# 3. A single restart (runs +1, +2) is not a loop.
reset
pass
echo "3 0" >"$FAKE/svc/sh.brew.agent-memory-mcp"
pass
expect "restart: runs +2 is not a loop" 0

# 4. Health: one or two failed passes are noise, N in a row alert once.
reset
touch "$FAKE/down/18082"
pass
pass
rm "$FAKE/down/18082"
pass
expect "health: two failures then ok" 0
touch "$FAKE/down/18082"
pass
pass
expect "health: two failures again" 0
pass
expect "health: third failure in a row" 1 "com.ipiton.playkot-memory-http does not answer"
pass
expect "health: fourth failure, no repeat" 1
rm "$FAKE/down/18082"
pass
expect "health: recovered silently" 1

# 5. Embedder down and every instance timing out: exactly one alert.
reset
touch "$FAKE/down/8090" "$FAKE/down/18080" "$FAKE/down/18081" "$FAKE/down/18082"
pass
pass
pass
pass
expect "embedder down: one alert for all banks" 1 "embedder com.llamacpp.embeddinggemma"
rm "$FAKE/down/8090"
pass
expect "embedder back, instances still down: they alert now" 4

# 6. State file older than 3 intervals: the watchdog did not run.
reset
pass
touch -t "$(date -v-30M +%Y%m%d%H%M)" "$STATE_DIR/state.tsv"
if [ -z "$(watchdog --self-check "$CONFIG")" ]; then
	echo "FAIL self-check: printed nothing for a 30 min old state"
	FAILED=1
fi
expect "self-check notifies nothing" 0
pass
expect "stale state: watchdog did not run" 1 "memory watchdog did not run for 30 min"
pass
expect "fresh state: no repeat" 1

# 7. Asleep is not stopped: a wake after the last pass resets the clock.
reset
pass
touch -t "$(date -v-120M +%Y%m%d%H%M)" "$STATE_DIR/state.tsv"
date -v-1M +%s >"$FAKE/wake"
pass
expect "stale state across sleep: silence" 0

# 8. A watched label that launchd does not know: one alert.
reset
rm "$FAKE/svc/com.ipiton.playkot-memory-http"
pass
pass
expect "not loaded: one alert" 1 "com.ipiton.playkot-memory-http is not loaded"

# 9. A periodic job failing: one alert.
reset
pass
echo "5 1" >"$FAKE/svc/com.llamacpp.logcap"
pass
pass
expect "job exit code 1: one alert" 1 "com.llamacpp.logcap failed: last exit code 1"

if [ "$FAILED" != 0 ]; then
	echo "memory-watchdog smoke FAILED"
	exit 1
fi
echo "memory-watchdog smoke passed"
