#!/usr/bin/env bash
# Compares two saved results of compare_revisions.sh, which may be from
# different days, and warns of what became clearly worse. It has to be both
# unlikely to be chance (benchstat, p < 0.05) and more than a comparison of a
# revision with itself has shown (the limits below).
# Usage: benchmark/compare_results.sh <before> [<after>]
#   Files; <after> is the newest saved "after" unless given. Without any, lists
#   the saved results.
# Ends with status 1 when something became worse, 2 when that cannot be judged.
# Times are only judged between results of the same machine and power supply,
# measured while other programs left the core alone.
# For a close look compare the revisions again side by side: a machine is not
# equally fast every day.
set -euo pipefail
results=${RESULTS_DIRECTORY:-${XDG_STATE_HOME:-$HOME/.local/state}/skipli/measurements}
if [ $# -eq 0 ]; then
  for file in "$results"/*.txt; do
    [ -f "$file" ] || { echo "There are no results in $results yet." >&2; exit 2; }
    echo "$file  $(sed -n 's/^workload: //p;/^workload/q' "$file")"
  done
  exit
fi
newest=("$results"/*_after_*.txt)
before=$1 after=${2:-${newest[-1]}}
for file in "$before" "$after"; do
  [ -f "$file" ] || { echo "There is no file $file." >&2; exit 2; }
done
echo "before: $before"
echo "after:  $after"

value() { sed -n "s/^$1: //p;/^Benchmark/q" "$2"; }
for key in settings load; do
  if [ "$(value $key "$before")" != "$(value $key "$after")" ]; then
    printf 'Not comparable, as the %s differ:\n%s\n%s\n' "$key" "$(value $key "$before")" "$(value $key "$after")" >&2
    exit 2
  fi
done
times=1
for key in program benchmarks; do # that measured
  if [ "$(value $key "$before")" != "$(value $key "$after")" ]; then
    echo "The version of the $key differs, so a small change may come from that." >&2
  fi
done
for key in machine power; do
  if [ "$(value $key "$before")" != "$(value $key "$after")" ]; then
    echo "The $key differs ($(value $key "$before"); $(value $key "$after")), so only counts are judged." >&2
    times=0
  fi
done
# others is the median share of the core that other programs took.
others() {
  awk '/^BenchmarkServer / { for (i = 3; i < NF; i += 2) if ($(i + 1) == "others-%") print $i }' "$1" | sort -n |
    awk '{ share[NR] = $1 } END { print NR ? int(share[int((NR + 1) / 2)]) : 0 }'
}
for file in "$before" "$after"; do
  if [ "$(others "$file")" -gt 10 ]; then
    echo "Other programs took $(others "$file")% of the core in $file, so only counts are judged." >&2
    times=0
  fi
done

benchstat() {
  (cd "$(dirname "$0")/../api" && go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261209194708-331cfee220ce \
    -ignore commit,measured,program,benchmarks,machine,power,settings,load,cpu "$@")
}
before=$(realpath "$before") after=$(realpath "$after")
echo
if ! benchstat "before=$before" "after=$after" || ! table=$(benchstat -format csv "before=$before" "after=$after" 2>/dev/null); then
  echo "Not judged: benchstat could not be run." >&2
  exit 2
fi
echo
for file in "$before" "$after"; do
  if [ "$(grep -c "^BenchmarkServer " "$file")" -lt 4 ]; then
    echo "Not judged: benchstat needs at least 4 measurements of each to rule out chance." >&2
    exit 2
  fi
done
awk -F, -v times="$times" '
  BEGIN {
    # The change in percent up to which a figure counts as unchanged.
    # requests/s and the response times depend on the other programs running;
    # cpu-us/request says the same more precisely.
    limit["cpu-us/request"] = 5; limit["cpu-sec/op"] = 10
    limit["requests/s"] = 10; limit["p95-ms"] = 20; limit["p99-ms"] = 20
    for (unit in limit) time[unit] = 1
    limit["peak-MB"] = limit["peak-B"] = 30
    # Counts, which hardly vary.
    limit["read-units/request"] = limit["write-units/request"] = 0.5
    limit["read-units/op"] = limit["write-units/op"] = 0.5
    limit["allocs/op"] = limit["B/op"] = limit["response-bytes/op"] = 1
    limit["response-KB/request"] = limit["unchanged-%"] = 5
    limit["live-messages/request"] = 20
    lower["requests/s"] = lower["unchanged-%"] = lower["live-messages/request"] = 1 # is worse
  }
  # A table has the columns before and after, or one of them.
  $1 == "" && ($2 == "before" || $2 == "after") { first = $2; next }
  $1 == "" && $3 == "CI" { unit = $2; next }
  $1 == "" || $1 == "geomean" || !(unit in limit) || first == "after" || $2 == "" { next }
  $4 == "" { printf "MISSING after: %s %s\n", $1, unit; unjudged = 1; next }
  time[unit] && !times { next }
  {
    change = $6 + 0
    if (unit in lower) change = -change
    split($7, chance, /[= ]/)
    fromZero = $2 == 0 && $4 > 0 && !(unit in lower) && chance[2] < 0.05
    if ($6 ~ /%$/ && change > limit[unit] || fromZero) {
      printf "WORSE: %s %s %s (more than the %s%% that is noise)\n", $1, unit, fromZero ? "0 -> " $4 : $6, limit[unit]
      worse = 1
    }
  }
  END {
    if (!worse) print times ? "Nothing became clearly worse." : "No count became clearly worse; times are not judged."
    exit worse ? 1 : unjudged || !times ? 2 : 0
  }' <<<"$table"
