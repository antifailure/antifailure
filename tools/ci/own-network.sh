#!/usr/bin/env bash
# Runs a command in a network of its own, with nothing in it but localhost.
#
#   tools/ci/own-network.sh npm test
#
# Chromium drops every request that is waiting when the network of the machine
# changes (ERR_NETWORK_CHANGED). Docker changes it each time a container comes or
# goes, so a browser test beside Docker failed with nothing wrong. In here nothing
# comes or goes. A test that needs the internet cannot run this way.
#
# Where the machine does not allow it, the command runs as it always did, and the
# first line of the output says so.
set -euo pipefail
[ $# -gt 0 ] || { echo "own-network: no command given" >&2; exit 2; }

user=$(id -u); group=$(id -g)
if [ "$(uname -s)" = Linux ]; then
  # The outer step sets up localhost, which needs root inside. The inner one goes
  # back to the caller's own user, so a test of file permissions means something.
  up='ip link set lo up && exec unshare --user --map-user="$1" --map-group="$2" -- "${@:3}"'
  own=(unshare --user --map-root-user --net bash -c "$up" own-network "$user" "$group")
  if "${own[@]}" true 2>/dev/null; then exec "${own[@]}" "$@"; fi
fi
echo "own-network: this machine does not allow a separate network, so a change of its network can fail a browser test"
exec "$@"
