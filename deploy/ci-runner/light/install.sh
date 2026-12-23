#!/usr/bin/env bash
# Adds light runners to this machine. Run as root. It builds nothing and touches
# no other runner, and a light runner that is already running stays as it is.
#
#   install.sh <count>     a registration token comes on stdin
#
# The token is used to register and is in no container that runs a job.
set -euo pipefail
count="${1:?how many light runners}"
[ "$(id -u)" -eq 0 ] || { echo "run this as root" >&2; exit 1; }
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
home=/srv/af-ci/light
lib=/usr/local/lib/af-light
image=af-ci-runner:current
docker image inspect "$image" > /dev/null 2>&1 || { echo "$image is not here, ../install.sh builds it" >&2; exit 1; }

install -d -m 0755 "$lib"
install -m 0755 "$here"/{run,start,worker,container-is-fresh,check-job,network,programs}.sh \
  "$here"/../{job-started,job-allowed,guard-check}.sh "$lib/"
install -d -m 0755 "$home"
install -d -m 0700 "$home/registration" "$home/check"
"$lib/programs.sh"
"$lib/network.sh"

# Before anything takes a job: does a container keep a job in.
for file in .runner .credentials .credentials_rsaparams; do echo '{}' > "$home/check/$file"; chmod 0600 "$home/check/$file"; done
docker rm -f af-light-check > /dev/null 2>&1 || true
"$lib/run.sh" check || { echo "a job would not be kept apart, so nothing was started" >&2; exit 1; }

token=""
for i in $(seq 1 "$count"); do
  dir="$home/registration/$i"
  if [ -f "$dir/.runner" ]; then continue; fi
  if [ -z "$token" ]; then IFS= read -r token || true; fi
  [ -n "$token" ] || { echo "runner $i is not registered and no token came on stdin" >&2; exit 1; }
  rm -rf "$home/registration/.new"
  install -d -m 0700 "$home/registration/.new"
  RUNNER_TOKEN="$token" docker run --rm --network af-light --entrypoint bash -e RUNNER_TOKEN -e RUNNER_ALLOW_RUNASROOT=1 \
    -v "$(readlink -f "$home/programs/current"):/af/programs:ro" -v "$home/registration/.new:/out" "$image" -c "
      set -e
      cp -r /af/programs /opt/af-runner && cd /opt/af-runner
      ./config.sh --unattended --replace --disableupdate --no-default-labels --url https://github.com/antifailure/antifailure \
        --token \"\$RUNNER_TOKEN\" --name af-ci-light-$i --labels af-ci-light --work /home/runner/work > /dev/null
      install -m 0600 .runner .credentials .credentials_rsaparams /out/"
  mv "$home/registration/.new" "$dir"
  echo "registered af-ci-light-$i"
done

install -m 0644 "$here/af-light@.service" /etc/systemd/system/af-light@.service
systemctl daemon-reload
for i in $(seq 1 "$count"); do systemctl enable --now "af-light@$i" 2> /dev/null; done
systemctl list-units --no-legend 'af-light@*' | awk '{print $1, $4}'
