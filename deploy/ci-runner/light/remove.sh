#!/usr/bin/env bash
# Takes the light runners off this machine and touches no other runner. Run as
# root, after AF_CI_LIGHT is off. A light job that is running is given a minute.
# The runners stay in GitHub's list as offline until they are deleted there.
set -euo pipefail
[ "$(id -u)" -eq 0 ] || { echo "run this as root" >&2; exit 1; }
for unit in $(systemctl list-units --all --plain --no-legend 'af-light@*' | awk '{print $1}'); do
  systemctl disable --now "$unit"
done
docker ps -aq --filter name='^af-light-' | xargs -r docker rm -f > /dev/null
rm -f /etc/systemd/system/af-light@.service
systemctl daemon-reload
for rule in 'DOCKER-USER -i af-light0 -j AF-LIGHT' \
  'DOCKER-USER -o af-light0 -m conntrack --ctstate NEW -j DROP' 'INPUT -i af-light0 -j REJECT'; do
  # shellcheck disable=SC2086 # one argument per word
  while iptables -w -C $rule 2> /dev/null; do iptables -w -D $rule; done
done
iptables -w -F AF-LIGHT 2> /dev/null && iptables -w -X AF-LIGHT
if docker network inspect af-light > /dev/null 2>&1; then docker network rm af-light > /dev/null; fi
rm -rf /usr/local/lib/af-light /srv/af-ci/light /run/af-light-network.lock
echo "the light runners are gone from this machine"
