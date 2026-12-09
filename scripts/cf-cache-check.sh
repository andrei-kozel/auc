#!/usr/bin/env bash
# M5-11 "Done when" 1 (docs/architecture/m5-design.md §4.1, §10.1): repeat visits to the public
# pages are answered by Cloudflare. Requests every public page URL and its JSON twice and
# checks the second answer of each:
#   HTML, hashed assets, history JSON  → cf-cache-status: HIT
#   /live                              → HIT or EXPIRED with Age ≤ 2
# With METRICS_URL set (the origin's /metrics, reachable from here), it also reads
# auc_http_requests_total{group="public"} before and after the history requests and fails if
# the origin counted any of them.
#
# Usage: scripts/cf-cache-check.sh <base-url> <handle> [auctionId]
#   e.g. scripts/cf-cache-check.sh https://auc-test.example.com cool_streamer
# Env:   METRICS_URL  origin metrics URL (optional)
#        TYPE         auction/lot type for the type-filtered URLs (default games)
# Exit:  0 all checks passed, 1 a check failed, 2 usage error.
# Needs: bash, curl, grep, sed. It sends GET requests only.
set -euo pipefail

if [[ $# -lt 2 || $# -gt 3 ]]; then
	sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
fi
base=${1%/}
handle=$2
auction=${3:-}
type=${TYPE:-games}
ua="auc-cf-cache-check/1"
fail=0

# headers <url>: prints the response headers of a GET (body discarded).
headers() {
	curl -sS -o /dev/null -D - -A "$ua" --compressed --max-time 30 "$1" | tr -d '\r'
}

# header <name> <headers>: the value of one header, empty when it is absent.
header() {
	{ grep -i "^$1:" <<<"$2" || true; } | head -n1 | sed -E 's/^[^:]+:[[:space:]]*//'
}

status_of() {
	head -n1 <<<"$1" | awk '{print $2}'
}

# check <kind> <url>: kind is hit (must be HIT) or live (HIT/EXPIRED, age ≤ 2).
check() {
	local kind=$1 url=$2 first second cs age code
	first=$(headers "$url") || { echo "FAIL $url: request failed"; fail=1; return; }
	second=$(headers "$url") || { echo "FAIL $url: request failed"; fail=1; return; }
	cs=$(header cf-cache-status "$second")
	age=$(header age "$second")
	code=$(status_of "$second")
	if [[ $kind == live ]]; then
		if [[ ($cs == HIT || $cs == EXPIRED) && ${age:-0} -le 2 ]]; then
			printf 'ok   %-7s age=%-3s %s %s\n' "$cs" "${age:-0}" "$code" "$url"
		else
			printf 'FAIL %-7s age=%-3s %s %s (want HIT or EXPIRED, age ≤ 2)\n' "${cs:-none}" "${age:-}" "$code" "$url"
			fail=1
		fi
		return
	fi
	if [[ $cs == HIT ]]; then
		printf 'ok   %-7s %s %s\n' "$cs" "$code" "$url"
	else
		printf 'FAIL %-7s %s %s (want HIT; cache-control: %s)\n' "${cs:-none}" "$code" "$url" "$(header cache-control "$second")"
		fail=1
	fi
}

# public_requests: the origin's count of public-group requests (sum over labels).
public_requests() {
	curl -sS --max-time 10 "$METRICS_URL" |
		{ grep '^auc_http_requests_total{' | grep 'group="public"' || true; } |
		awk '{s += $NF} END {printf "%d\n", s}'
}

# The SPA HTML of the public routes and the assets it references.
pages=("$base/@$handle")
[[ -n $auction ]] && pages+=("$base/@$handle/auctions/$auction")
html=$(curl -sS -A "$ua" --compressed --max-time 30 "$base/@$handle")
mapfile -t assets < <(grep -oE '(src|href)="/assets/[^"]+"' <<<"$html" | sed -E 's/^(src|href)="//; s/"$//' | sort -u)

# The JSON every public page requests (m5-design §3.1), canonical queries only.
api="$base/api/public/s/$handle"
json=("$api" "$api/auctions" "$api/auctions?type=$type" "$api/participants" "$api/lots?type=$type" "$base/api/public/config")
[[ -n $auction ]] && json+=("$api/auctions/$auction")

before=""
if [[ -n ${METRICS_URL:-} ]]; then
	# Warm every URL once so the counter only sees what the edge passes on afterwards.
	for u in "${pages[@]}" "${json[@]}"; do curl -sS -o /dev/null -A "$ua" --max-time 30 "$u" || true; done
	before=$(public_requests)
fi

echo "# HTML"
for u in "${pages[@]}"; do check hit "$u"; done
echo "# assets (${#assets[@]})"
for a in "${assets[@]}"; do check hit "$base$a"; done
echo "# history JSON"
for u in "${json[@]}"; do check hit "$u"; done

if [[ -n $before ]]; then
	after=$(public_requests)
	if [[ $after -eq $before ]]; then
		echo "ok   origin public requests unchanged ($before)"
	else
		echo "FAIL origin counted $((after - before)) public requests during the history checks"
		fail=1
	fi
fi

echo "# live board"
check live "$api/live"

if [[ $fail -ne 0 ]]; then
	echo "cf-cache-check: FAILED"
	exit 1
fi
echo "cf-cache-check: passed"
