#!/usr/bin/env bash
#
# T154: watchdog for the launchd services the local memory banks depend on.
#
# launchd restarts a KeepAlive service forever (no StartLimitBurst) and tells no
# one (no OnFailure), and a dead instance looks the same as a slow one from the
# prompt hook. Run every few minutes by a launchd agent (memory-watchdog.plist),
# it compares each service with the previous pass and raises a macOS
# notification, plus a line in the log, when:
#   - a service is not loaded in launchd at all;
#   - `runs` grew by more than MEMORY_WATCHDOG_RESTARTS in one pass (restart loop);
#   - a health URL failed MEMORY_WATCHDOG_HEALTH_PASSES passes in a row
#     (one timeout is normal for these instances);
#   - the shared embedder is down: one alert, instance health alerts held back;
#   - a periodic job's last exit code is non-zero;
#   - the watchdog itself did not run for more than 3 intervals.
# Each condition alerts once when it starts; recovery is logged, not notified.
#
# Usage: memory-watchdog.sh [--self-check] [config]
#   --self-check  only print a line if the watchdog has stopped running
#                 (for a prompt hook); notifies nothing, writes nothing.
#
# Must stay compatible with /bin/bash 3.2: launchd runs it with the system PATH.

set -euo pipefail

SELF_CHECK=0
if [ "${1:-}" = "--self-check" ]; then
	SELF_CHECK=1
	shift
fi

CONFIG="${1:-${MEMORY_WATCHDOG_CONFIG:-$(cd "$(dirname "$0")" && pwd)/memory-watchdog.conf}}"
STATE_DIR="${MEMORY_WATCHDOG_STATE_DIR:-$HOME/Library/Application Support/agent-memory-mcp/memory-watchdog}"
STATE="$STATE_DIR/state.tsv"
LOG="${MEMORY_WATCHDOG_LOG:-$STATE_DIR/watchdog.log}"
INTERVAL="${MEMORY_WATCHDOG_INTERVAL:-300}"
RESTARTS="${MEMORY_WATCHDOG_RESTARTS:-2}"
HEALTH_PASSES="${MEMORY_WATCHDOG_HEALTH_PASSES:-3}"
HEALTH_TIMEOUT="${MEMORY_WATCHDOG_HEALTH_TIMEOUT:-5}"
LAUNCHCTL="${MEMORY_WATCHDOG_LAUNCHCTL:-launchctl}"
CURL="${MEMORY_WATCHDOG_CURL:-curl}"
OSASCRIPT="${MEMORY_WATCHDOG_OSASCRIPT:-osascript}"
SYSCTL="${MEMORY_WATCHDOG_SYSCTL:-sysctl}"

NOW="$(date +%s)"
DOMAIN="gui/$(id -u)"

log() {
	printf '%s %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$*" >>"$LOG"
}

alert() {
	local msg
	log "ALERT $*"
	msg="$(printf '%s' "$*" | sed 's/[\\"]/\\&/g')"
	"$OSASCRIPT" -e "display notification \"$msg\" with title \"Memory watchdog\"" </dev/null >/dev/null 2>&1 ||
		log "notification failed"
}

mtime() {
	stat -f %m "$1" 2>/dev/null || stat -c %Y "$1"
}

# Last wake from sleep, epoch seconds; 0 if unknown. launchd does not run the
# agent while the Mac sleeps, so a night's sleep is not a stopped watchdog.
wake_time() {
	local sec
	sec="$("$SYSCTL" -n kern.waketime 2>/dev/null </dev/null | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p')" || true
	echo "${sec:-0}"
}

# Prints a message when the previous pass is older than 3 intervals of awake time.
stale_message() {
	local last since gap
	if [ ! -f "$STATE" ]; then
		return 0
	fi
	last="$(mtime "$STATE")"
	since="$last"
	if [ "$(wake_time)" -gt "$since" ]; then
		since="$(wake_time)"
	fi
	gap=$((NOW - since))
	if [ "$gap" -gt $((3 * INTERVAL)) ]; then
		echo "memory watchdog did not run for $((gap / 60)) min (interval ${INTERVAL}s)"
	fi
}

if [ "$SELF_CHECK" = 1 ]; then
	stale_message
	exit 0
fi

mkdir -p "$STATE_DIR"
touch "$LOG"

stale="$(stale_message)"
if [ -n "$stale" ]; then
	alert "$stale"
fi

has_flag() { # flags flag
	case ",$1," in *",$2,"*) return 0 ;; esac
	return 1
}

field() { # text key: value of the first "key = value" line
	printf '%s\n' "$1" | awk -v k="$2 = " '{ sub(/^[[:space:]]+/, "") } index($0, k) == 1 { print substr($0, length(k) + 1); exit }'
}

NEW_STATE="$STATE.tmp"
: >"$NEW_STATE"
EMBEDDER_DOWN=""

# The embedder goes first so its state is known when the instances are checked.
ENTRIES="$(awk '!/^[[:space:]]*#/ && NF && $2 == "embedder"' "$CONFIG"; awk '!/^[[:space:]]*#/ && NF && $2 != "embedder"' "$CONFIG")"

while read -r label kind url; do
	if [ -z "$label" ]; then
		continue
	fi
	prev=""
	if [ -f "$STATE" ]; then
		prev="$(awk -F'\t' -v l="$label" '$1 == l { print; exit }' "$STATE")"
	fi
	prev_runs="$(printf '%s' "$prev" | cut -f2)"
	prev_fails="$(printf '%s' "$prev" | cut -f3)"
	prev_flags="$(printf '%s' "$prev" | cut -f4)"
	flags=""
	fails=0

	out="$("$LAUNCHCTL" print "$DOMAIN/$label" </dev/null 2>/dev/null)" || out=""
	if [ -z "$out" ]; then
		if ! has_flag "$prev_flags" missing; then
			alert "$label is not loaded in launchd"
		fi
		printf '%s\t%s\t%s\t%s\n' "$label" "${prev_runs:--}" 0 missing >>"$NEW_STATE"
		continue
	fi
	if has_flag "$prev_flags" missing; then
		log "recovered: $label is loaded again"
	fi

	runs="$(field "$out" runs)"
	exit_code="$(field "$out" "last exit code")"
	case "$runs" in '' | *[!0-9]*) runs="-" ;; esac

	case "$prev_runs" in '' | *[!0-9]*) ;; *)
		if [ "$runs" != "-" ]; then
			delta=$((runs - prev_runs))
			if [ "$delta" -lt 0 ]; then
				log "$label: runs went from $prev_runs to $runs (service was reloaded)"
			elif [ "$delta" -gt "$RESTARTS" ]; then
				flags="$flags,loop"
				if ! has_flag "$prev_flags" loop; then
					alert "restart loop: $label started $delta times since the last pass (last exit code: $exit_code)"
				fi
			elif has_flag "$prev_flags" loop; then
				log "recovered: $label restart loop stopped (runs $runs)"
			fi
		fi
		;;
	esac

	if [ "$kind" = "job" ]; then
		case "$exit_code" in 0 | '' | '(never exited)')
			if has_flag "$prev_flags" exit; then
				log "recovered: $label exited with 0"
			fi
			;;
		*)
			flags="$flags,exit"
			if ! has_flag "$prev_flags" exit; then
				alert "$label failed: last exit code $exit_code"
			fi
			;;
		esac
	fi

	if [ -n "$url" ]; then
		if "$CURL" -fsS -o /dev/null --max-time "$HEALTH_TIMEOUT" "$url" </dev/null >/dev/null 2>&1; then
			if has_flag "$prev_flags" health; then
				log "recovered: $label answers $url"
			fi
		else
			case "$prev_fails" in '' | *[!0-9]*) prev_fails=0 ;; esac
			fails=$((prev_fails + 1))
			if [ "$fails" -ge "$HEALTH_PASSES" ]; then
				if [ "$kind" = "embedder" ]; then
					EMBEDDER_DOWN="$label"
					flags="$flags,health"
					if ! has_flag "$prev_flags" health; then
						alert "embedder $label does not answer $url for $fails passes: all memory banks are stalled"
					fi
				elif [ -n "$EMBEDDER_DOWN" ] && ! has_flag "$prev_flags" health; then
					log "$label does not answer $url for $fails passes (held back: embedder $EMBEDDER_DOWN is down)"
				else
					flags="$flags,health"
					if ! has_flag "$prev_flags" health; then
						alert "$label does not answer $url for $fails passes"
					fi
				fi
			fi
		fi
	fi

	printf '%s\t%s\t%s\t%s\n' "$label" "$runs" "$fails" "${flags#,}" >>"$NEW_STATE"
done <<EOF
$ENTRIES
EOF

mv -f "$NEW_STATE" "$STATE"
