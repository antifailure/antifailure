#!/usr/bin/env bash
# Turns this machine off after twenty minutes without a job, because it costs
# money for every minute it is on. A timer runs it every two minutes.
set -uo pipefail

idle_minutes=20
repo=antifailure/antifailure
state=/var/lib/af-ci
mkdir -p "$state"
now="$(date +%s)"

busy() { echo "$now" > "$state/last-busy"; exit 0; }

[ -f "$state/last-busy" ] || busy
# A job is running while any runner on this machine has a worker.
if pgrep -f Runner.Worker > /dev/null; then busy; fi
# A machine that was just started is waiting for the job that started it.
[ "$(cut -d. -f1 /proc/uptime)" -ge $((idle_minutes * 60)) ] || exit 0
quiet=$(( (now - $(cat "$state/last-busy")) / 60 ))
[ "$quiet" -ge "$idle_minutes" ] || exit 0

# A run that has just been told to use this machine has no worker yet, and
# turning off under it would leave its jobs waiting for nobody. An answer that
# cannot be read counts as a run, for twenty minutes more and no longer.
if [ "$quiet" -lt $((idle_minutes * 2)) ]; then
  for status in queued in_progress; do
    count="$(curl -fsS -m 10 "https://api.github.com/repos/$repo/actions/workflows/ci.yml/runs?event=pull_request&status=$status&per_page=1" | jq -r .total_count 2>/dev/null)"
    [ "$count" = 0 ] || { logger -t af-idle "staying on: ${count:-unknown} $status"; exit 0; }
  done
fi

logger -t af-idle "no job for $quiet minutes, turning off"
# The fast disk is emptied when the machine is turned off.
/usr/local/bin/af-ci-storage save || logger -t af-idle "the caches were not saved"
imds=http://169.254.169.254/metadata
id="$(curl -fsS -m 10 -H Metadata:true "$imds/instance/compute?api-version=2021-02-01" | jq -r .resourceId)"
token="$(curl -fsS -m 10 -H Metadata:true "$imds/identity/oauth2/token?api-version=2018-02-01&resource=https://management.azure.com/" | jq -r .access_token)"
# The token goes in on stdin, so it is in no process listing.
curl -fsS -m 30 -X POST -H @- -H "Content-Length: 0" \
  "https://management.azure.com${id}/deallocate?api-version=2024-07-01" <<< "Authorization: Bearer $token" \
  || logger -t af-idle "Azure refused to turn this machine off"
