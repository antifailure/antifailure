#!/usr/bin/env bash
# Registers the runners up to <count> that are not registered yet. The
# registration token comes on stdin and reaches the container by environment, so
# it is in no shell history and it is never printed.
#
#   gh api -X POST repos/<owner>/<repo>/actions/runners/registration-token --jq .token | register.sh <count>
set -euo pipefail
image=af-ci-runner:current # built here by install.sh, never pulled

count="${1:?how many runners}"
[ "$(id -u)" -eq 0 ] || { echo "run this as root" >&2; exit 1; }
IFS= read -r token
[ -n "$token" ] || { echo "no registration token on stdin" >&2; exit 1; }

for i in $(seq 1 "$count"); do
  dir="/home/runner/r$i"
  if [ -f "$dir/.runner" ]; then continue; fi
  install -d -o 1001 -g 1001 "$dir"
  RUNNER_TOKEN="$token" docker run --rm --entrypoint bash -e RUNNER_TOKEN --user 1001:1001 -v "$dir:/home/runner/actions" "$image" -c "
    cp -a --no-preserve=ownership /opt/actions-runner-dist/. /home/runner/actions/
    cd /home/runner/actions
    ./config.sh --unattended --replace --url https://github.com/antifailure/antifailure \
      --token \"\$RUNNER_TOKEN\" --name af-ci-$i --no-default-labels --labels af-ci --work /home/runner/work" > /dev/null
  echo "registered af-ci-$i"
done
