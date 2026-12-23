#!/usr/bin/env bash
# Keeps a current copy of GitHub's runner for the light runners. Theirs cannot
# update itself, because each container is thrown away, and GitHub sends no jobs
# to a runner more than thirty days behind. Looks once a day. When it cannot
# look it says so, and the copy that is here stays in use.
set -euo pipefail
base=/srv/af-ci/light/programs
mkdir -p "$base"
exec 9> "$base/.lock"
flock 9
if [ -e "$base/current" ] && [ -n "$(find "$base/.looked" -mmin -1380 2>/dev/null)" ]; then exit 0; fi

case "$(uname -m)" in x86_64) arch=x64 ;; aarch64) arch=arm64 ;; *) echo "no runner for $(uname -m)" >&2; exit 1 ;; esac
release="$(curl -fsS -m 30 https://api.github.com/repos/actions/runner/releases/latest)"
version="$(jq -r '.tag_name | ltrimstr("v")' <<< "$release")"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "GitHub named no version" >&2; exit 1; }
if [ ! -d "$base/$version" ]; then
  name="actions-runner-linux-$arch-$version.tar.gz"
  digest="$(jq -r --arg name "$name" '.assets[] | select(.name == $name) | .digest' <<< "$release")"
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "GitHub published no checksum for $name" >&2; exit 1; }
  new="$(mktemp -d "$base/.new.XXXXXX")"
  trap 'rm -rf "$new"' EXIT
  curl -fsSL -m 600 -o "$new/runner.tgz" "https://github.com/actions/runner/releases/download/v$version/$name"
  echo "${digest#sha256:}  $new/runner.tgz" | sha256sum -c - > /dev/null
  mkdir "$new/files"
  tar -xzf "$new/runner.tgz" -C "$new/files" --no-same-owner
  chmod 0755 "$new/files"
  touch "$new/files"
  mv "$new/files" "$base/$version"
fi
ln -sfn "$version" "$base/.next"
mv -T "$base/.next" "$base/current"
touch "$base/.looked"
# A waiting container still uses the copy it started with, so two older stay.
find "$base" -mindepth 1 -maxdepth 1 -type d -name '[0-9]*' -printf '%T@ %p\n' | sort -rn | tail -n +4 | cut -d' ' -f2- | xargs -r rm -rf
