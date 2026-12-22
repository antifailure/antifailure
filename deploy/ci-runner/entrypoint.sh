#!/usr/bin/env bash
# Starts this container's Docker daemon, then the runner as an ordinary user.
set -euo pipefail

[ -f /home/runner/actions/.runner ] || { echo "no registered runner is mounted at /home/runner/actions" >&2; exit 1; }

# A control group cannot both hold processes and hand memory and CPU limits to
# groups below it, so everything here moves down one level first. Without this
# a container started with a size is refused.
if [ -f /sys/fs/cgroup/cgroup.controllers ]; then
  mkdir -p /sys/fs/cgroup/init
  for _ in 1 2 3 4 5; do
    xargs -rn1 < /sys/fs/cgroup/cgroup.procs > /sys/fs/cgroup/init/cgroup.procs 2>/dev/null || true
    sed -e 's/ / +/g' -e 's/^/+/' < /sys/fs/cgroup/cgroup.controllers \
      > /sys/fs/cgroup/cgroup.subtree_control 2>/dev/null && break
    sleep 0.2
  done
fi

rm -f /var/run/docker.pid /var/run/docker/containerd/containerd.pid
# Docker Hub refuses a machine that downloads as often as this one, so images
# come from the copy kept here, then from Google's public copy of Docker Hub.
dockerd --registry-mirror=http://172.17.0.1:5000 --registry-mirror=https://mirror.gcr.io > /var/log/dockerd.log 2>&1 &
dockerd=$!
for _ in $(seq 1 60); do
  docker info > /dev/null 2>&1 && break
  kill -0 "$dockerd" 2>/dev/null || break
  sleep 1
done
docker info > /dev/null 2>&1 || { echo "dockerd never answered:" >&2; tail -40 /var/log/dockerd.log >&2; exit 1; }

for dir in go-build go-mod npm ms-playwright; do install -d -o runner -g runner "/cache/$dir"; done
install -d -o runner -g runner /home/runner/.cache /home/runner/.config /home/runner/work

# Where GitHub's own machines work. A cache is filed under the path it was saved
# from, so with any other folder here a pull request never found what main had
# saved and built its images from nothing. Set at every start, because a runner
# registered earlier still names the old folder.
sed -i 's#"workFolder": *"[^"]*"#"workFolder": "/home/runner/work"#' /home/runner/actions/.runner
grep -q '"workFolder": "/home/runner/work"' /home/runner/actions/.runner \
  || { echo "the runner's work folder could not be set" >&2; exit 1; }

# A job killed with the last container could not clean up after itself.
sudo -u runner /usr/local/bin/af-job-hook.sh

cd /home/runner/actions
# Job control on, because a script starts its background commands deaf to the
# interrupt the runner needs to close its session. Without that GitHub refuses
# the next start for minutes, saying a session already exists.
set -m
setpriv --reuid=runner --regid=runner --init-groups env HOME=/home/runner USER=runner ./run.sh &
runner=$!
set +m
trap 'pkill -INT -x Runner.Listener || true' TERM INT
rc=0
while kill -0 "$runner" 2>/dev/null; do wait "$runner" && rc=0 || rc=$?; done
kill "$dockerd" 2>/dev/null || true
wait "$dockerd" 2>/dev/null || true
exit "$rc"
