#!/usr/bin/env bash
# Runs a command once no other measurement runs on this machine, so that they
# do not disturb each other. Waits as long as it takes, and says so.
# compare_revisions.sh does this by itself; put it before any other command
# that measures on a core of this machine. Inside such a command it does
# nothing.
# It does not hold back a shell started by such a command, which inherits
# MEASURING_ALONE, nor older copies of the scripts, which know no lock. A program
# that the command leaves running keeps the lock until it ends.
# Usage: benchmark/run_alone.sh <command> [argument...]
set -euo pipefail
[ $# -gt 0 ] || { sed -n '2,/^set/{/^set/d;s/^# \{0,1\}//;p}' "$0" >&2; exit 2; }
if [ -z "${MEASURING_ALONE:-}" ]; then
  # The system releases the lock when the last program of the command ends,
  # however it ends.
  lock=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/skipli_measurement.lock
  exec 9>>"$lock"
  if ! flock --nonblock 9; then
    echo "Waiting for the measurement that runs now: $(cat "$lock")" >&2
    flock 9
    echo "The other measurement has ended." >&2
  fi
  echo "$* (in $PWD, process $$, since $(date +%H:%M:%S))" >"$lock"
  export MEASURING_ALONE=1
fi
exec "$@"
