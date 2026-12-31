#!/usr/bin/env bash
# Compares two versions of the API on this machine: the whole server under a
# workload on one processor core with 2 GB of memory, then each request by
# itself. Nothing reaches AWS. Needs Linux with systemd.
# Usage: benchmark/compare_revisions.sh <before> <after>
#   Each is a git revision, or a directory for uncommitted work, such as ".".
#   The same one twice shows the noise of the measurement.
# Usage: benchmark/compare_revisions.sh <version>
#   Compares the workload's assumptions instead: how the results of one version
#   move when each is changed. Takes about ten minutes.
# Environment: WORKLOAD, realistic (default) or small, which figures from before
#   January 2027 are for. SETTINGS, changes to it such as
#   "sockets=10000 returningShare=0.98"; api/internal/workload/settings.json
#   describes them. ROUNDS (default 6), SERVER_CORE (default 3) and OTHER_CORES,
#   for the load generator and the DynamoDB stand-in (default 0-2,4-7).
# Only one measurement runs on this machine at a time; others wait (run_alone.sh).
# requests/s falls when other programs use SERVER_CORE (core-% shows how much
# of it the API got); cpu-us/request hardly does, so judge by that.
set -euo pipefail
[ $# -eq 1 ] || [ $# -eq 2 ] || { sed -n '2,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0" >&2; exit 2; }
[ -n "${MEASURING_ALONE:-}" ] || exec "$(dirname "$0")/run_alone.sh" "$0" "$@"
rounds=${ROUNDS:-6} server_core=${SERVER_CORE:-3} other_cores=${OTHER_CORES:-0-2,4-7}
versions=("$@")
names=(before after)
measurement=(-core "$server_core" -rounds "$rounds" -workload "${WORKLOAD:-realistic}")
for setting in ${SETTINGS:-}; do measurement+=(-set "$setting"); done

for i in "${!versions[@]}"; do
  if [ -d "${versions[i]}" ]; then versions[i]=$(cd "${versions[i]}" && pwd); fi
done
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'for tree in "$work"/tree_*; do [ ! -d "$tree" ] || git worktree remove --force "$tree"; done; rm -rf "$work"' EXIT

build() {
  local name=$1 tree=$2
  if [ ! -d "$tree" ]; then
    git worktree add --quiet --detach "$work/tree_$name" "$tree"
    tree=$work/tree_$name
  fi
  cd "$tree/api"
  go build -tags lambda.norpc -trimpath -ldflags="-s -w" -o "$work/$name" ./cmd/skipli
  # Revisions from before the Go benchmarks have only the server compared.
  if [ -f internal/server/request_benchmark_test.go ]; then
    go test -c -o "$work/$name.test" ./internal/server
  fi
}
(cd api && go build -o "$work/server-measurement" ./cmd/server-measurement)
mkdir "$work/server" "$work/requests"
if [ $# -eq 1 ]; then
  (build before "${versions[0]}")
  taskset --cpu-list "$other_cores" "$work/server-measurement" "${measurement[@]}" -assumptions \
    -output "$work/server" "unchanged=$work/before"
  exit
fi
(build before "${versions[0]}") & before=$!
(build after "${versions[1]}") & after=$!
wait "$before"
wait "$after"

taskset --cpu-list "$other_cores" "$work/server-measurement" "${measurement[@]}" \
  -output "$work/server" "before=$work/before" "after=$work/after"
if [ -f "$work/before.test" ] && [ -f "$work/after.test" ]; then
  for ((round = 0; round < rounds; round++)); do
    for name in "${names[@]}"; do
      taskset --cpu-list "$server_core" "$work/$name.test" -test.run '^$' -test.bench '^BenchmarkRequest$' \
        -test.benchtime 0.2s >>"$work/requests/$name.txt"
    done
  done
fi

benchstat() { go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261209194708-331cfee220ce "$@"; }
for measured in server requests; do
  [ -f "$work/$measured/before.txt" ] || continue
  echo
  (cd "$work/$measured" && benchstat before.txt after.txt)
done
