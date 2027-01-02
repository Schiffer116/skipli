#!/usr/bin/env bash
# Runs one Benchmark: shows its plan and expected cost, creates the environment
# once that is approved, waits for the load generator to finish, writes the
# report to benchmark/results/<time>/ and destroys the environment, whether or
# not it succeeded.
#
# Usage: AWS_PROFILE=<profile> benchmark/run_benchmark.sh [options] [terraform options]
#   --servers 1,2,4      find the Capacity of each of these numbers of servers
#   --rate 10000         hold this many requests per second instead, on one number of servers
#   --hold-seconds 300   for this long
#   --spot               use Spot servers; the load generator stays On-Demand
# Terraform options, such as -var table_warm_read_units=40000 (all are in
# infra/benchmark/variables.tf), are given to both plan and destroy.
set -euo pipefail
cd "$(dirname "$0")/.."

options=(-var-file=env/dev.tfvars)
while [ $# -gt 0 ]; do
  case $1 in
    --servers) options+=(-var "server_counts=[${2:?--servers needs a list such as 1,2,4}]"); shift 2 ;;
    --rate) options+=(-var "request_rate=${2:?--rate needs a number}"); shift 2 ;;
    --hold-seconds) options+=(-var "hold_seconds=${2:?--hold-seconds needs a number}"); shift 2 ;;
    --spot) options+=(-var server_purchase_option=spot); shift ;;
    *) options+=("$1"); shift ;;
  esac
done

export AWS_PROFILE=${AWS_PROFILE:-iamadmin-general}
for command in aws terraform go jq; do
  command -v "$command" >/dev/null || { echo "$command is not installed" >&2; exit 1; }
done
aws sts get-caller-identity >/dev/null

infrastructure() { terraform -chdir=infra/benchmark "$@"; }
output() { infrastructure output -raw "$1"; }
benchmark_report() { (cd api && go run ./cmd/benchmark-report "$@" "$prices"); }
prices=$PWD/benchmark/prices.json

destroy() {
  local status=$?
  trap - EXIT
  # Goes on without a terminal, and reports an interrupted destroy as one that failed.
  set +e
  trap : INT TERM HUP
  rm -rf "$temporary"
  echo "Destroying the environment"
  if ! infrastructure destroy -auto-approve "${options[@]}" >"$results/destroy.log" 2>&1; then
    tail -20 "$results/destroy.log" >&2
    echo "NOT DESTROYED, and still costing money. Run, in $PWD:" >&2
    echo "  terraform -chdir=infra/benchmark destroy$(printf ' %q' "${options[@]}")" >&2
    exit 1
  fi
  rm "$results/destroy.log"
  exit "$status"
}

# The servers that AWS reclaimed or is about to, or that stopped for another
# reason, such as their two-hour limit.
lost_servers() {
  {
    aws ec2 describe-instances --region "$region" --instance-ids "${servers[@]}" --output text \
      --query "Reservations[].Instances[] | [?State.Name!='running'].InstanceId" &&
      aws ec2 describe-spot-instance-requests --region "$region" --output text \
        --filters "Name=instance-id,Values=$(IFS=,; echo "${servers[*]}")" \
        --query "SpotInstanceRequests[?Status.Code!='fulfilled'].InstanceId"
  } | tr '\t' '\n' | sed '/^$/d' | sort -u
}

# Has the servers upload their utilization records and profiles, now that no
# load depends on them.
collect_server_results() {
  local command_id server failed=0
  command_id=$(aws ssm send-command --region "$region" --instance-ids "${servers[@]}" \
    --document-name AWS-RunShellScript --query Command.CommandId --output text \
    --parameters 'commands=["/opt/skipli/upload_results.sh"]') || return
  for server in "${servers[@]}"; do
    aws ssm wait command-executed --region "$region" --instance-id "$server" --command-id "$command_id" || failed=1
  done
  return "$failed"
}

# The sum of a CloudWatch metric over a period, or 0 without data.
metric_sum() {
  local region=$1 namespace=$2 name=$3 from=$4 to=$5 period=$6
  shift 6
  aws cloudwatch get-metric-statistics --region "$region" --namespace "$namespace" --metric-name "$name" \
    --dimensions "$@" --start-time "$from" --end-time "$to" --period "$period" \
    --statistics Sum --output json | jq '[.Datapoints[].Sum] | add // 0'
}

# A metric of the table during the load, together with its index, which
# CloudWatch counts apart.
table_sum() {
  local table_part index_part
  table_part=$(metric_sum "$region" AWS/DynamoDB "$1" "$started" "$ended" 60 "Name=TableName,Value=$table")
  index_part=$(metric_sum "$region" AWS/DynamoDB "$1" "$started" "$ended" 60 "Name=TableName,Value=$table" Name=GlobalSecondaryIndexName,Value=Member)
  jq -n "$table_part + $index_part"
}
lambda_sum() {
  metric_sum "$region" AWS/Lambda "$1" "$(($(date +%s) - 60 * 86400))" "$(date +%s)" 86400 Name=FunctionName,Value=SkipliAPI
}

(cd api && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -tags lambda.norpc -trimpath -ldflags="-s -w" -o bin/bootstrap ./cmd/skipli)
infrastructure init -input=false -reconfigure -backend-config=env/dev.s3.tfbackend

# The plan holds the test users' password, so it is not kept.
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
trap 'exit 130' INT TERM HUP
infrastructure plan -input=false -out="$temporary/plan" "${options[@]}"
infrastructure show -json "$temporary/plan" | jq .planned_values.outputs.settings.value > "$temporary/settings.json"
echo
benchmark_report estimate "$temporary/settings.json"
echo
read -r -p "Create this environment and run the Benchmark? Only 'yes' does: " answer
[ "$answer" = yes ] || { echo "Nothing was created"; exit 1; }

results=$PWD/benchmark/results/$(date -u +%Y-%m-%dT%H%MZ)
mkdir -p "$results"
cp "$temporary/settings.json" "$results/settings.json"
trap destroy EXIT
infrastructure apply -input=false "$temporary/plan"

region=$(output region)
bucket=$(output bucket)
table=$(output table_name)
mapfile -t servers < <(infrastructure output -json server_instance_ids | jq -r '.[]')

echo "Running, after a few minutes of preparation"
lost=
# Just before the machines shut themselves down.
deadline=$((SECONDS + 6900))
until status=$(aws s3 cp --region "$region" "s3://$bucket/results/status" - 2>/dev/null); do
  if [ "$SECONDS" -gt "$deadline" ]; then status="timed out"; break; fi
  lost=$(lost_servers) || lost=
  if [ -n "$lost" ]; then status="lost a server"; break; fi
  sleep "${POLL_SECONDS:-30}"
done
if [ -z "$lost" ]; then
  collect_server_results || echo "The results of some servers could not be collected" >&2
fi
aws s3 cp --region "$region" --recursive --only-show-errors "s3://$bucket/results/" "$results"
# Again, for a server lost since. Without an answer the results are not to be
# trusted either, so the script ends here.
if [ -z "$lost" ]; then lost=$(lost_servers); fi
if [ -z "$lost" ] && [ "$status" != complete ]; then
  echo "The Benchmark $status; see $results/load_generator.log" >&2
  exit 1
fi

read_units=0 write_units=0 read_throttles=0 write_throttles=0 lambda_milliseconds=0 lambda_invocations=0
if [ -z "$lost" ]; then
  # With the warm-ups, whose requests the report counts too.
  started=$(jq -s 'map(.started) | min' "$results/warm_ups.jsonl" "$results/steps.jsonl")
  # To the end of its last minute: CloudWatch leaves out a minute that is cut short.
  ended=$(jq -s '(map(.ended) | max) / 60 | ceil * 60' "$results/steps.jsonl")
  echo "Waiting for CloudWatch to receive the table's last metrics"
  sleep "${METRICS_SECONDS:-240}"
  read_units=$(table_sum ConsumedReadCapacityUnits)
  write_units=$(table_sum ConsumedWriteCapacityUnits)
  read_throttles=$(table_sum ReadThrottleEvents)
  write_throttles=$(table_sum WriteThrottleEvents)
  lambda_milliseconds=$(lambda_sum Duration)
  lambda_invocations=$(lambda_sum Invocations)
fi

jq -n \
  --arg commit "$(git describe --always --dirty)" \
  --arg lost "$lost" \
  --argjson read_units "$read_units" \
  --argjson write_units "$write_units" \
  --argjson read_throttles "$read_throttles" \
  --argjson write_throttles "$write_throttles" \
  --argjson lambda_milliseconds "$lambda_milliseconds" \
  --argjson lambda_invocations "$lambda_invocations" \
  '{commit: $commit, lost_servers: ($lost | split("\n") | map(select(. != ""))),
    read_units: $read_units, write_units: $write_units,
    read_throttles: $read_throttles, write_throttles: $write_throttles,
    lambda_milliseconds: $lambda_milliseconds, lambda_invocations: $lambda_invocations,
    lambda_gigabytes: 0.5}' > "$results/environment.json"

benchmark_report "$results" | tee "$results/report.md"
if [ -n "$lost" ]; then
  echo "INVALID: the Benchmark lost a server, so it has no result" >&2
  exit 1
fi
