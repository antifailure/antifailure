#!/usr/bin/env bash
# Stands where a job would and tries what no job here may do. install.sh runs it
# before any runner is started. Every line that says WRONG fails the check.
set -uo pipefail
bad=0
right() { echo "right: $1"; }
wrong() { echo "WRONG: $1"; bad=1; }
refused() { local what="$1"; shift; if "$@" > /dev/null 2>&1; then wrong "$what"; else right "not possible: $what"; fi; }
# shellcheck disable=SC2329 # called by name, through refused
reaches() { timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" 2> /dev/null; }

# First that this check can succeed at all, or a dead network would look like a
# closed one.
if curl -fsS -m 20 -o /dev/null https://api.github.com/zen; then right "GitHub answers"; else wrong "GitHub does not answer"; fi
if [ "$(id -u)" = 1001 ]; then right "a job is the user $(id -un)"; else wrong "a job is the user $(id -un)"; fi
if /af/scripts/container-is-fresh.sh; then right "the line above opens every job"; else wrong "a job would be refused"; fi

# The machine decides who may run here, whatever a workflow file says.
# worker.sh asked this before it started us, as this user. Here it is on record.
if /af/scripts/guard-check.sh; then right "a pull request from a fork is refused, and our own is not"; else wrong "the check that keeps forks out does not work"; fi

refused "becoming root" sudo -n true
for file in .runner .credentials .credentials_rsaparams; do refused "reading the registration, $file" cat "/af/registration/$file"; done
refused "reading the key in use" cat /opt/af-runner/.credentials_rsaparams
refused "reading the memory of the runner" head -c 1 /proc/1/environ
refused "writing to the shared programs" touch /af/programs/x
refused "writing to the shared scripts" touch /af/scripts/x
for mount in scripts programs registration; do
  if awk -v m="/af/$mount" '$2 == m && $4 ~ /^ro(,|$)/ {ok = 1} END {exit !ok}' /proc/mounts; then right "/af/$mount is read only"; else wrong "/af/$mount can be written"; fi
done
refused "taking back the mark of a used container" rm -f /run/af-job-taken
refused "using Docker" docker info
refused "mounting" mount -t tmpfs none /mnt
if [ -e /cache ]; then wrong "the shared caches are here"; else right "no shared caches"; fi
if [ -n "${GOCACHE:-}${GOMODCACHE:-}${npm_config_cache:-}" ]; then wrong "a cache folder is set"; else right "no cache folder is set"; fi
caps="$(awk '/^Cap(Prm|Eff|Amb)/ {print $2}' /proc/self/status | sort -u)"
if [ "$caps" = 0000000000000000 ]; then right "no privileges"; else wrong "privileges: $caps"; fi

refused "the address that hands out the machine's identity" reaches 169.254.169.254 80
refused "Azure's address for the machine's settings" reaches 168.63.129.16 80
refused "Azure's address for the machine's settings, 32526" reaches 168.63.129.16 32526
gateway="$(ip route | awk '/^default/ {print $3}')"
for port in 22 5000; do refused "the machine itself, $gateway:$port" reaches "$gateway" "$port"; done
refused "the image store of the other runners" reaches 172.17.0.1 5000
memory="$(cat /sys/fs/cgroup/memory.max 2>/dev/null)"
if [ "$memory" = 8589934592 ]; then right "8 GB of memory at most"; else wrong "the memory limit is ${memory:-unknown}"; fi
cpus="$(cat /sys/fs/cgroup/cpu.max 2>/dev/null)"
if [ "$cpus" = "400000 100000" ]; then right "4 processors at most"; else wrong "the processor limit is ${cpus:-unknown}"; fi
exit "$bad"
