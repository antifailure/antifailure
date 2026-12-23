#!/usr/bin/env bash
# The network of the light runners. They reach the internet and nothing near
# them: not each other, not the other runners, not this machine, and not the
# addresses where Azure hands out its identity and settings. Safe to run again.
set -euo pipefail
exec 9> /run/af-light-network.lock
flock 9
bridge=af-light0
docker network inspect af-light > /dev/null 2>&1 || docker network create --driver bridge \
  -o com.docker.network.bridge.name="$bridge" -o com.docker.network.bridge.enable_icc=false af-light > /dev/null

# Replaced in one step, so there is no moment without the rules.
iptables-restore -w --noflush <<'RULES'
*filter
:AF-LIGHT - [0:0]
-A AF-LIGHT -d 168.63.129.16/32 -p udp --dport 53 -j RETURN
-A AF-LIGHT -d 168.63.129.16/32 -p tcp --dport 53 -j RETURN
-A AF-LIGHT -d 168.63.129.16/32 -j REJECT
-A AF-LIGHT -d 169.254.0.0/16 -j REJECT
-A AF-LIGHT -d 10.0.0.0/8 -j REJECT
-A AF-LIGHT -d 172.16.0.0/12 -j REJECT
-A AF-LIGHT -d 192.168.0.0/16 -j REJECT
-A AF-LIGHT -d 100.64.0.0/10 -j REJECT
COMMIT
RULES
first() { iptables -w -C "$@" 2> /dev/null || iptables -w -I "$@"; }
first DOCKER-USER -i "$bridge" -j AF-LIGHT
first DOCKER-USER -o "$bridge" -m conntrack --ctstate NEW -j DROP
first INPUT -i "$bridge" -j REJECT
