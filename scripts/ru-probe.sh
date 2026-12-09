#!/usr/bin/env bash
# M5-11 (docs/architecture/m5-design.md §10.1): how the public pages load from the network
# this runs on (run it from Russian networks: a VPS at a Russian provider, a home ISP, mobile).
# For the HTML of /@handle, each asset it references and each public JSON it requests, prints
# a Markdown table of curl timings, size and HTTP version, and flags every transfer larger than
# 16 KB that took longer than 5 s (the throttling signature reported for Cloudflare in Russia,
# ADR-0009). Paste the table into docs/architecture/russia-check.md.
#
# Usage: scripts/ru-probe.sh <base-url> <handle>
#   e.g. scripts/ru-probe.sh https://auc-test.example.com cool_streamer
# Env:   TYPE  auction/lot type for the type-filtered URLs (default games)
# Exit:  0 nothing flagged, 1 at least one slow large transfer, 2 usage error.
# Needs: bash, curl, grep, sed, awk. GET requests only.
set -euo pipefail

if [[ $# -ne 2 ]]; then
	sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
fi
base=${1%/}
handle=$2
type=${TYPE:-games}
ua="auc-ru-probe/1"
flag_bytes=16384
flag_seconds=5

html=$(curl -sS -A "$ua" --compressed --max-time 60 "$base/@$handle")
mapfile -t assets < <(grep -oE '(src|href)="/assets/[^"]+"' <<<"$html" | sed -E 's/^(src|href)="//; s/"$//' | sort -u)
api="/api/public/s/$handle"
urls=("/@$handle")
for a in "${assets[@]}"; do urls+=("$a"); done
urls+=("$api" "$api/auctions" "$api/participants" "$api/lots?type=$type" "$api/live" "/api/public/config")

flagged=0
echo "Probe of $base from $(hostname) at $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo
echo "| URL | HTTP | status | cache | connect s | TLS s | first byte s | total s | bytes | flag |"
echo "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |"
for u in "${urls[@]}"; do
	hdrs=$(mktemp)
	out=""
	curl_rc=0
	out=$(curl -sS -o /dev/null -D "$hdrs" -A "$ua" --compressed --max-time 120 \
		-w '%{http_version} %{http_code} %{time_connect} %{time_appconnect} %{time_starttransfer} %{time_total} %{size_download}' \
		"$base$u") || curl_rc=$?
	if [[ -z "$out" ]]; then
		out="- 000 0 0 0 0 0"
	fi
	cache=$(tr -d '\r' <"$hdrs" | { grep -i '^cf-cache-status:' || true; } | head -n1 | sed -E 's/^[^:]+:[[:space:]]*//')
	rm -f "$hdrs"
	read -r ver code conn tls ttfb total size <<<"$out"
	flag=""
	if awk -v s="$size" -v t="$total" -v b="$flag_bytes" -v l="$flag_seconds" 'BEGIN { exit !(s > b && t > l) }'; then
		flag="SLOW"
		flagged=1
	elif [[ $curl_rc -ne 0 ]]; then
		flag="ERR($curl_rc)"
		flagged=1
	fi
	echo "| \`$u\` | $ver | $code | ${cache:--} | $conn | $tls | $ttfb | $total | $size | $flag |"
done
echo
if [[ $flagged -ne 0 ]]; then
	echo "Flagged: transfers over $flag_bytes bytes that took over ${flag_seconds} s."
	exit 1
fi
echo "Nothing flagged (no transfer over $flag_bytes bytes took over ${flag_seconds} s)."
