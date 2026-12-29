#!/usr/bin/env bash
# Finds the server's Capacity RUNS times: doubles the request rate until a step
# fails, then halves the interval between the last pass and the first failure
# REFINEMENTS times. Each step is one line of <directory>/steps.jsonl.
# Usage: run_load_steps.sh <results directory>
# Needs BASE_URL, USER_COUNT, USER_PASSWORD and USER_POOL_CLIENT_ID.
set -euo pipefail

results=$1
runs=${RUNS:-1}
refinements=${REFINEMENTS:-3}
first_rate=${FIRST_RATE:-200}
maximum_rate=${MAXIMUM_RATE:-12800}
recovery_seconds=${RECOVERY_SECONDS:-10}
export STEP_SECONDS=${STEP_SECONDS:-60}
workload=$(dirname "$0")/workload.js

for _ in $(seq 60); do
  # 401 is the API answering a request that has no session.
  if [ "$(curl -s -o /dev/null -w '%{http_code}' "$BASE_URL/api/me")" = 401 ]; then ready=1; break; fi
  sleep 5
done
[ "${ready:-0}" = 1 ] || { echo "the server did not answer at $BASE_URL" >&2; exit 1; }

run_workload() {
  k6 run --quiet --no-usage-report -e PHASE="$1" -e RATE="$2" -e SUMMARY_FILE="$3" "$workload"
}

# Whether the server sustained a rate. k6 exits with 99 when a limit was
# exceeded; any other failure is a fault in the Benchmark itself.
measure() {
  local run=$1 rate=$2 started status=0
  started=$(date +%s)
  run_workload measure "$rate" "$results/step.json" || status=$?
  if [ "$status" -ne 0 ] && [ "$status" -ne 99 ]; then
    echo "k6 exited with $status" >&2
    exit 1
  fi
  jq -c --argjson run "$run" --argjson started "$started" --argjson passed "$([ "$status" -eq 0 ] && echo true || echo false)" \
    '. + {run: $run, started: $started, ended: (now | floor), passed: $passed}' "$results/step.json" | tee -a "$results/steps.jsonl"
  rm "$results/step.json"
  sleep "$recovery_seconds"
  [ "$status" -eq 0 ]
}

run_workload seed 1 /dev/null
echo "warming up"
run_workload measure "$first_rate" /dev/null || [ $? -eq 99 ]

for run in $(seq "$runs"); do
  passed=0
  failed=0
  rate=$first_rate
  while [ "$rate" -le "$maximum_rate" ]; do
    if measure "$run" "$rate"; then passed=$rate; else failed=$rate; break; fi
    rate=$((rate * 2))
  done
  if [ "$failed" -eq 0 ]; then
    echo "run $run: the server sustained the maximum rate"
    continue
  fi
  for _ in $(seq "$refinements"); do
    rate=$(((passed + failed) / 2))
    if measure "$run" "$rate"; then passed=$rate; else failed=$rate; fi
  done
  echo "run $run: Capacity is $passed requests per second"
done
