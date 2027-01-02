#!/usr/bin/env bash
# Runs the load steps of one Benchmark, each a line of <directory>/steps.jsonl,
# and the warm-ups before them, each a line of <directory>/warm_ups.jsonl.
#
# With REQUEST_RATE, holds that many requests per second for HOLD_SECONDS on
# the one count of SERVER_COUNTS. Without it, finds the Capacity of each count
# RUNS times: doubles the request rate until a step fails, then halves the
# interval between the last pass and the first failure REFINEMENTS times.
#
# Usage: run_load_steps.sh <results directory>
# Needs SERVER_URLS, USER_COUNT, USER_PASSWORD, USER_POOL_CLIENT_ID and
# UNCHANGED_SHARE, the share of board opens by a browser that holds the board as
# it is (unchangedShare in api/internal/workload/settings.json). With PROFILE_URLS, in the order of SERVER_URLS, the servers record profiles.
set -euo pipefail

results=$1
read -ra server_urls <<< "${SERVER_URLS:?}"
: "${UNCHANGED_SHARE:?}"
read -ra profile_urls <<< "${PROFILE_URLS:-}"
read -ra server_counts <<< "${SERVER_COUNTS:-${#server_urls[@]}}"
request_rate=${REQUEST_RATE:-}
hold_seconds=${HOLD_SECONDS:-300}
runs=${RUNS:-1}
refinements=${REFINEMENTS:-3}
# Per server, so every server count is measured equally finely.
first_rate=${FIRST_RATE:-200}
maximum_rate=${MAXIMUM_RATE:-12800}
recovery_seconds=${RECOVERY_SECONDS:-10}
step_seconds=${STEP_SECONDS:-60}
export PROFILE_SECONDS=${PROFILE_SECONDS:-20}
workload=$(dirname "$0")/workload.js
step=0

for count in "${server_counts[@]}"; do
  if [ "$count" -gt "${#server_urls[@]}" ]; then
    echo "$count servers were asked for, but there are ${#server_urls[@]}" >&2
    exit 1
  fi
done

for url in "${server_urls[@]}"; do
  ready=0
  for _ in $(seq 60); do
    # 401 is the API answering a request that has no session.
    if [ "$(curl -s -m 5 -o /dev/null -w '%{http_code}' "$url/api/me")" = 401 ]; then ready=1; break; fi
    sleep 5
  done
  [ "$ready" = 1 ] || { echo "the server did not answer at $url" >&2; exit 1; }
done

# run_workload <phase> <server count> <rate> <seconds> <summary file> [step name]
# Only a step with a name is profiled.
run_workload() {
  local profiled=
  if [ -n "${6:-}" ]; then profiled=${profile_urls[*]:0:$2}; fi
  SERVER_URLS=${server_urls[*]:0:$2} PROFILE_URLS=$profiled STEP_NAME=${6:-} STEP_SECONDS=$4 \
    k6 run --quiet --no-usage-report -e PHASE="$1" -e RATE="$3" -e SUMMARY_FILE="$5" "$workload"
}

# measure <run> <server count> <rate> <seconds>
# Whether the servers sustained a rate. k6 exits with 99 when a limit was
# exceeded; any other failure is a fault in the Benchmark itself.
measure() {
  local run=$1 count=$2 rate=$3 seconds=$4 name status=0
  step=$((step + 1))
  name=$(printf 'step-%02d-servers-%d-rate-%d' "$step" "$count" "$rate")
  run_workload measure "$count" "$rate" "$seconds" "$results/step.json" "$name" || status=$?
  if [ "$status" -ne 0 ] && [ "$status" -ne 99 ]; then
    echo "k6 exited with $status" >&2
    exit 1
  fi
  jq -c --arg name "$name" --argjson run "$run" --argjson passed "$([ "$status" -eq 0 ] && echo true || echo false)" \
    '. + {name: $name, run: $run, ended: (.started + .seconds), passed: $passed}' "$results/step.json" | tee -a "$results/steps.jsonl"
  rm "$results/step.json"
  sleep "$recovery_seconds"
  [ "$status" -eq 0 ]
}

# warm_up <server count> <rate>
warm_up() {
  echo "warming up with $1 server(s)"
  run_workload measure "$1" "$2" "$step_seconds" "$results/warm_up.json" || [ $? -eq 99 ]
  jq -c . "$results/warm_up.json" >> "$results/warm_ups.jsonl"
  rm "$results/warm_up.json"
}

# find_capacity <run> <server count>
find_capacity() {
  local run=$1 count=$2 passed=0 failed=0 rate=$((first_rate * $2))
  while [ "$rate" -le $((maximum_rate * count)) ]; do
    if measure "$run" "$count" "$rate" "$step_seconds"; then passed=$rate; else failed=$rate; break; fi
    rate=$((rate * 2))
  done
  if [ "$failed" -eq 0 ]; then
    echo "$count server(s), run $run: sustained the maximum rate"
    return
  fi
  for _ in $(seq "$refinements"); do
    rate=$(((passed + failed) / 2))
    if measure "$run" "$count" "$rate" "$step_seconds"; then passed=$rate; else failed=$rate; fi
  done
  echo "$count server(s), run $run: Capacity is $passed requests per second"
}

run_workload seed "${#server_urls[@]}" 1 1 /dev/null
# CloudWatch counts the table's units by the minute: keep those of seeding out
# of the minute in which the first warm-up starts.
sleep $((60 - $(date +%s) % 60))

if [ -n "$request_rate" ]; then
  count=${server_counts[0]}
  warm_up "$count" $((request_rate / 2))
  measure 1 "$count" "$request_rate" "$hold_seconds" || echo "$count server(s) did not sustain $request_rate requests per second"
  exit
fi

for count in "${server_counts[@]}"; do
  warm_up "$count" $((first_rate * count))
  for run in $(seq "$runs"); do find_capacity "$run" "$count"; done
done
