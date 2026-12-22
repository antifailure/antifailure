#!/usr/bin/env bash
# Moves the shared caches between the fast disk, which is emptied when the
# machine is turned off, and the permanent one.
#
#   storage.sh load   at start: make the directories, unpack the caches
#   storage.sh save   before turning off: pack them again
set -euo pipefail

fast=/mnt/af-ci
kept=/srv/af-ci

case "${1:?load or save}" in
  load)
    mountpoint -q /mnt || { echo "/mnt is not the local disk" >&2; exit 1; }
    install -d -o 1001 -g 1001 "$fast" "$fast/work" "$fast/cache"
    install -d "$fast/docker" "$kept/registry"
    for i in $(seq 1 32); do install -d -o 1001 -g 1001 "$fast/work/$i"; done
    if [ -z "$(ls -A "$fast/cache")" ] && [ -f "$kept/cache.tar.zst" ]; then
      tar -C "$fast/cache" -I 'zstd -T0' -xf "$kept/cache.tar.zst" || {
        echo "the saved caches could not be read, so this start is a cold one" >&2
        find "$fast/cache" -mindepth 1 -delete
        rm -f "$kept/cache.tar.zst"
      }
    fi
    ;;
  save)
    [ -n "$(ls -A "$fast/cache" 2>/dev/null)" ] || exit 0
    # Written beside the old one and swapped in, so being turned off half way
    # leaves the last good copy.
    tar -C "$fast/cache" -I 'zstd -T0 -3' -cf "$kept/cache.tar.zst.new" .
    mv "$kept/cache.tar.zst.new" "$kept/cache.tar.zst"
    ;;
  *) echo "usage: storage.sh load|save" >&2; exit 2 ;;
esac
