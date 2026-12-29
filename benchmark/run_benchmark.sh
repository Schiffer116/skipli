#!/usr/bin/env bash
# Runs one Benchmark: creates the environment, waits for the load generator to
# finish, writes the report to benchmark/results/<time>/ and destroys the
# environment, whether or not it succeeded.
# Usage: AWS_PROFILE=<profile> benchmark/run_benchmark.sh [terraform options]
#   such as -var server_instance_type=t4g.small, given to both apply and destroy
set -euo pipefail
cd "$(dirname "$0")/.."
options=(-var-file=env/dev.tfvars "$@")

export AWS_PROFILE=${AWS_PROFILE:-iamadmin-general}
for command in aws terraform go jq; do
  command -v "$command" >/dev/null || { echo "$command is not installed" >&2; exit 1; }
done
aws sts get-caller-identity >/dev/null

infrastructure() { terraform -chdir=infra/benchmark "$@"; }
output() { infrastructure output -raw "$1"; }

destroy() {
  local status=$?
  trap - EXIT
  echo "Destroying the environment"
  if ! infrastructure destroy -auto-approve "${options[@]}" >"$results/destroy.log" 2>&1; then
    tail -20 "$results/destroy.log" >&2
    echo "NOT DESTROYED, and still costing money. Run:" >&2
    echo "  terraform -chdir=infra/benchmark destroy ${options[*]}" >&2
    exit 1
  fi
  rm "$results/destroy.log"
  exit "$status"
}

# Has the server upload its utilization record, now that no load depends on it.
collect_server_utilization() {
  local server command_id
  server=$(output server_instance_id)
  command_id=$(aws ssm send-command --region "$region" --instance-ids "$server" \
    --document-name AWS-RunShellScript --query Command.CommandId --output text \
    --parameters "commands=[\"aws s3 cp --region $region --only-show-errors /opt/skipli/utilization.csv s3://$bucket/results/server_utilization.csv\"]")
  aws ssm wait command-executed --region "$region" --instance-id "$server" --command-id "$command_id"
}

(cd api && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -tags lambda.norpc -trimpath -ldflags="-s -w" -o bin/bootstrap ./cmd/skipli)
infrastructure init -input=false -reconfigure -backend-config=env/dev.s3.tfbackend

results=$PWD/benchmark/results/$(date -u +%Y-%m-%dT%H%MZ)
mkdir -p "$results"
trap destroy EXIT
trap 'exit 130' INT TERM
# Shows the plan and asks before it creates anything.
infrastructure apply "${options[@]}"

region=$(output region)
bucket=$(output bucket)
table=$(output table_name)

echo "Running; the load steps take about 10 minutes, after a few minutes of preparation"
deadline=$((SECONDS + 2700))
until status=$(aws s3 cp --region "$region" "s3://$bucket/results/status" - 2>/dev/null); do
  if [ "$SECONDS" -gt "$deadline" ]; then status="timed out"; break; fi
  sleep 30
done
collect_server_utilization || echo "The server's utilization could not be collected" >&2
aws s3 cp --region "$region" --recursive --only-show-errors "s3://$bucket/results/" "$results"
if [ "$status" != complete ]; then
  echo "The Benchmark $status; see $results/load_generator.log" >&2
  exit 1
fi

started=$(jq -s 'map(.started) | min' "$results/steps.jsonl")
ended=$(jq -s 'map(.ended) | max' "$results/steps.jsonl")
echo "Waiting for CloudWatch to receive the table's last metrics"
sleep 240

# The sum of a CloudWatch metric over a period, or 0 without data.
metric_sum() {
  local region=$1 namespace=$2 name=$3 dimension=$4 from=$5 to=$6 period=$7
  aws cloudwatch get-metric-statistics --region "$region" --namespace "$namespace" --metric-name "$name" \
    --dimensions "$dimension" --start-time "$from" --end-time "$to" --period "$period" \
    --statistics Sum --output json | jq '[.Datapoints[].Sum] | add // 0'
}
table_sum() { metric_sum "$region" AWS/DynamoDB "$1" "Name=TableName,Value=$table" "$started" "$ended" 60; }
lambda_sum() {
  metric_sum "$region" AWS/Lambda "$1" Name=FunctionName,Value=SkipliAPI "$(($(date +%s) - 60 * 86400))" "$(date +%s)" 86400
}

jq -n \
  --arg commit "$(git describe --always --dirty)" \
  --arg region "$region" \
  --arg server "$(output server_instance_type)" \
  --arg load_generator "$(output load_generator_instance_type)" \
  --argjson read_units "$(table_sum ConsumedReadCapacityUnits)" \
  --argjson write_units "$(table_sum ConsumedWriteCapacityUnits)" \
  --argjson read_throttles "$(table_sum ReadThrottleEvents)" \
  --argjson write_throttles "$(table_sum WriteThrottleEvents)" \
  --argjson lambda_milliseconds "$(lambda_sum Duration)" \
  --argjson lambda_invocations "$(lambda_sum Invocations)" \
  '{commit: $commit, region: $region, server: $server, load_generator: $load_generator,
    read_units: $read_units, write_units: $write_units, throttles: ($read_throttles + $write_throttles),
    lambda_milliseconds: $lambda_milliseconds, lambda_invocations: $lambda_invocations,
    lambda_gigabytes: 0.5}' > "$results/environment.json"

(cd api && go run ./cmd/benchmark-report "$results" ../benchmark/prices.json) | tee "$results/report.md"
