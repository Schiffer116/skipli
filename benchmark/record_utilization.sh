#!/usr/bin/env bash
# Appends this machine's processor and memory utilization to a CSV file every
# five seconds. It does nothing else: on a server with one processor, even
# uploading the file during a Benchmark takes enough time to change the result.
# Usage: record_utilization.sh <file>
set -euo pipefail

file=$1

read_processor() {
  # Total and idle (idle + iowait) time since boot.
  awk '/^cpu /{ total = 0; for (i = 2; i <= 9; i++) total += $i; print total, $5 + $6 }' /proc/stat
}

echo "time,processor_percent,memory_percent" > "$file"
read -r previous_total previous_idle < <(read_processor)
while sleep 5; do
  read -r total idle < <(read_processor)
  processor=$(awk -v t=$((total - previous_total)) -v i=$((idle - previous_idle)) \
    'BEGIN { printf "%.1f", (t > 0 ? 100 * (t - i) / t : 0) }')
  memory=$(awk '/^MemTotal/{ t = $2 } /^MemAvailable/{ a = $2 } END { printf "%.1f", 100 * (t - a) / t }' /proc/meminfo)
  echo "$(date +%s),$processor,$memory" >> "$file"
  previous_total=$total
  previous_idle=$idle
done
