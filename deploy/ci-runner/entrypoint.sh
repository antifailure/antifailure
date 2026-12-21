#!/usr/bin/env bash
# Starts this container's Docker daemon, then the runner as an ordinary user.
set -euo pipefail

[ -f /home/runner/actions/.runner ] || { echo "no registered runner is mounted at /home/runner/actions" >&2; exit 1; }

# The machine's own Azure identity can start and stop the machine. Nothing a
# job runs has a use for it, so the address that hands out its token is closed
# to everything in here, and to containers a job starts.
iptables -I OUTPUT -d 169.254.169.254 -j REJECT
iptables -I FORWARD -d 169.254.169.254 -j REJECT

rm -f /var/run/docker.pid /var/run/docker/containerd/containerd.pid
dockerd > /var/log/dockerd.log 2>&1 &
dockerd=$!
for _ in $(seq 1 60); do
  docker info > /dev/null 2>&1 && break
  kill -0 "$dockerd" 2>/dev/null || break
  sleep 1
done
docker info > /dev/null 2>&1 || { echo "dockerd never answered:" >&2; tail -40 /var/log/dockerd.log >&2; exit 1; }
# Docker puts its own chains first, so the rule is repeated where it is read.
iptables -I DOCKER-USER -d 169.254.169.254 -j REJECT

for dir in go-build go-mod npm ms-playwright; do install -d -o runner -g runner "/cache/$dir"; done
install -d -o runner -g runner /home/runner/.cache /home/runner/.config

# A job killed with the last container could not clean up after itself.
sudo -u runner /usr/local/bin/af-job-hook.sh

cd /home/runner/actions
setpriv --reuid=runner --regid=runner --init-groups env HOME=/home/runner USER=runner ./run.sh &
runner=$!
trap 'pkill -INT -x Runner.Listener || true' TERM INT
rc=0
while kill -0 "$runner" 2>/dev/null; do wait "$runner" && rc=0 || rc=$?; done
kill "$dockerd" 2>/dev/null || true
wait "$dockerd" 2>/dev/null || true
exit "$rc"
