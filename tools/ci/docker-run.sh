#!/usr/bin/env bash
# docker run, with the image fetched first and fetched again when that fails.
#
# A registry that refuses one download ended the job before any test had begun,
# and the job was red without having checked anything. Every image CI starts is
# named by its digest, and that is how it is found among the arguments.
set -euo pipefail
image=""
for arg in "$@"; do
  case "$arg" in *@sha256:*) image="$arg"; break ;; esac
done
[ -n "$image" ] || { echo "docker-run.sh: no image with a digest among the arguments" >&2; exit 2; }
for wait in 5 15 30 last; do
  docker pull --quiet "$image" > /dev/null && break
  [ "$wait" != last ] || { echo "$image could not be fetched in four tries" >&2; exit 1; }
  sleep "${DOCKER_RUN_WAIT:-$wait}"
done
exec docker run "$@"
