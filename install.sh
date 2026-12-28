#!/bin/sh
{
# Antifailure installer.
#
# Downloads the newest build for this platform (or the one AF_VERSION names),
# checks it against the published checksum, and puts the binary and the runner
# where af expects them.
#
# Written in POSIX sh rather than bash, because the machine somebody pipes this
# into is as likely to be an Alpine container as a laptop, and a script that
# needs bash on a machine without it fails with a syntax error rather than a
# message.
#
# EVERYTHING BELOW THE FIRST LINE IS ONE COMMAND, between the brace above and
# the one on the last line. It is not indented, because the brace is there for
# the way sh reads this file and not for anything the script does. sh runs a
# script it is being piped as it reads it, one command at a time, so a download
# that stopped part way used to be an installer that ran part way: curl failed,
# sh had already run what arrived, and the end of the stream read as the end of
# the script. A cut between the command that swaps the runner in and the one
# that writes af left an upgrade holding the new runner under the old af, and
# exited 0 with nothing printed after "Checksum verified". A command in braces
# is not run until its closing brace has been read, so a script that did not
# all arrive is a syntax error where it stops, and nothing in it has happened.
#
# The brace opens on the second line, above this comment, for the same reason.
# Opened below the header, it would leave every cut inside the header holding
# nothing but comment, which sh runs as an empty script and reports as a
# success. A piece no longer than the first line is the one kind that can
# still do that, and it runs nothing either.
set -eu

REPO="antifailure/antifailure"
# AF_VERSION is latest (the default), a build id, or an older release tag. The
# version block below says what each one resolves to, and refuses anything else
# before a single request is made.
VERSION="${AF_VERSION:-latest}"
PREFIX="${AF_PREFIX:-$HOME/.antifailure}"
BIN_DIR="${AF_BIN_DIR:-$PREFIX/bin}"

say() { printf '%s\n' "$*"; }
die() { printf 'antifailure: %s\n' "$*" >&2; exit 1; }

need() {
  command -v "$1" >/dev/null 2>&1 || die "$1 is required and was not found"
}

# Before anything is asked for or written. Arguments were once ignored, so
# --help installed the newest build and added a line to the reader's profile.
if [ $# -gt 0 ]; then
  case "$1" in
    -h | --help)
      cat <<'USAGE'
Installs af on this machine. Run it without arguments:

  curl -fsSL https://antifailure.dev/install.sh | sh

Settings are environment variables, given to sh:

  AF_VERSION=latest       the build or release to install
  AF_PREFIX=DIR           where to install (default: ~/.antifailure)
  AF_BIN_DIR=DIR          where to put af (default: AF_PREFIX/bin)
  AF_NO_MODIFY_PATH=1     do not add af to your shell profile

  curl -fsSL https://antifailure.dev/install.sh | AF_NO_MODIFY_PATH=1 sh

Nothing was installed.
USAGE
      exit 0
      ;;
    *) die "this installer takes no arguments, and it was given $1. Nothing was installed. Run it with --help to see its settings." ;;
  esac
fi

need uname
need tar
# probe_url asks a URL what it answers, WITHOUT following a redirect and
# without -f, and prints "<status> <location>". The location is empty unless the
# answer was a redirect.
#
# -f is the reason this exists. It prints nothing and exits non zero for every
# status from 400 up, so a caller reading its output cannot tell a refusal from
# an empty answer, and a caller inside a pipeline or a command substitution does
# not see the exit status either. That is exactly how a rate limited 403 came
# out of this script as "no release was found": see the version block below.
#
# 000 is what curl writes when it never got an answer at all, and that stays the
# contract for both implementations, because "the server said no" and "nothing
# said anything" are different facts and every message below depends on which
# one it has. `|| answer=` at the call site rather than `|| echo 000`: curl
# writes the 000 itself, and #574 landed here once already with a message
# reading "returned 000000" because both did it.
if command -v curl >/dev/null 2>&1; then
  fetch() { curl -fsSL "$1" -o "$2"; }
  # -m bounds it, because this runs to explain a failure and an explanation
  # that hangs is worse than the failure. The body is one redirect's worth of
  # nothing, so thirty seconds is not a limit any working network reaches.
  probe_url() { curl -sS -m 30 -o /dev/null -w '%{http_code} %{redirect_url}' "$1" 2>/dev/null; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -qO "$2" "$1"; }
  # THERE ARE TWO WGETS AND ONLY ONE OF THEM CAN ANSWER THIS.
  #
  # GNU wget reports a status and a Location, in its own log, which is read back
  # below. BusyBox wget, which is the wget Alpine ships and therefore the wget on
  # most machines that have no curl, has no option that prints either: its option
  # parser refuses an unknown option outright rather than ignoring it, so the GNU
  # invocation would not run at all. Asking which one this is costs one process
  # and is the difference between resolving a version on Alpine and refusing to.
  if wget --version 2>&1 | grep -q 'GNU Wget'; then
    # -q silences the server response as well, so -nv is the quietest setting
    # that still prints the headers, and --max-redirect=0 stops it following the
    # redirect whose target is the answer. A machine that never got a response
    # leaves wget with no status line, where curl prints 000, so awk supplies the
    # 000 and the two tools keep one contract. --tries, because wget retries
    # twenty times by default and a diagnosis must not take minutes.
    probe_url() {
      wget -nv -S --max-redirect=0 --tries=2 --timeout=30 -O /dev/null "$1" 2>&1 | awk '
        /^[ \t]*HTTP\/[0-9.]+[ \t]+[0-9][0-9][0-9]/ { status = $2 }
        /^[ \t]*[Ll]ocation:[ \t]*/ { location = $2 }
        END { if (status == "") status = "000"; print status, location }'
    }
  else
    # A status and no location, which is all this wget will ever give. It follows
    # the redirect itself and says nothing about it, so a request that arrives
    # reads as the 200 the followed page answered; a request that does not arrive
    # leaves its status in its own error line, which is the one thing it does
    # print: `wget: server returned error: HTTP/1.1 403 Forbidden`. The empty
    # location is what sends the version lookup to its second way of asking.
    probe_url() {
      wget -q -O /dev/null "$1" 2>/dev/null && { printf '200 '; return 0; }
      pu_code=$(wget -q -O /dev/null "$1" 2>&1 \
        | sed -n 's|.*HTTP/[0-9.]* \([0-9][0-9][0-9]\).*|\1|p' | head -1)
      [ -n "$pu_code" ] || pu_code=000
      printf '%s ' "$pu_code"
    }
  fi
else
  die "curl or wget is required and neither was found"
fi

# status_of and location_of split one probe_url answer, and they exist because
# ${answer#* } returns the whole string when there is no space in it, which
# would report a status where a location belongs.
status_of() {
  case "$1" in
    "") printf '000' ;;
    *) printf '%s' "${1%% *}" ;;
  esac
}

location_of() {
  case "$1" in
    *' '*) printf '%s' "${1#* }" ;;
    *) printf '' ;;
  esac
}

# why_not says what the server answered rather than what we had hoped for.
#
# Every download failure in this script used to name the conclusion it had
# jumped to: an archive that did not arrive "could not be downloaded", and a
# checksums.txt that did not arrive "was not published for $VERSION". Both
# sentences are true of a 404 and false of a timeout, a proxy, a DNS failure and
# a rate limit, and the reader has no way to tell which one they are holding. So
# the URL is asked what happened, and that is what is reported.
#
# $2 is a noun phrase for the thing that did not arrive, $3 is what its absence
# means for this install. The extra request is only ever made on the way to an
# error, so nothing on the working path pays for it.
why_not() {
  wn_url=$1
  wn_what=$2
  wn_then=$3
  wn_answer=$(probe_url "$wn_url") || wn_answer=""
  wn_status=$(status_of "$wn_answer")
  case "$wn_status" in
    000)
      printf '%s' "nothing answered at $wn_url, so $wn_what did not arrive and $wn_then. Check that this machine can reach github.com, then run this again"
      ;;
    403|429)
      printf '%s' "github.com answered $wn_status for $wn_url, which is what it tells an address that has asked for too much, so $wn_what did not arrive and $wn_then. Wait and run this again"
      ;;
    404)
      # A 404 on a release asset has two causes and they send the reader in
      # opposite directions. `AF_VERSION=v1.6` is a typo and there is no such
      # release; a real version with no archive for this platform is a gap in
      # the release. Saying "release v1.6 does not include the build for darwin
      # arm64" to the first one sends somebody hunting a platform problem, which
      # is this whole change's defect in a smaller sentence. The release page
      # answers which it is, and asking costs one request on a path that has
      # already failed.
      wn_tag=$(probe_url "https://github.com/$REPO/releases/tag/$TAG") || wn_tag=""
      case "$(status_of "$wn_tag")" in
        404)
          printf '%s' "there is no release $TAG: github.com answered 404 for $wn_url and for https://github.com/$REPO/releases/tag/$TAG, and $wn_then. The releases that do exist are listed at https://github.com/$REPO/releases"
          ;;
        2*|3*)
          printf '%s' "github.com answered 404 for $wn_url, so release $TAG does not include $wn_what and $wn_then. What it does include is listed at https://github.com/$REPO/releases/tag/$TAG"
          ;;
        *)
          # The release page could not be read either, so which of the two this
          # is was not established and is not asserted.
          printf '%s' "github.com answered 404 for $wn_url, so $wn_what did not arrive and $wn_then"
          ;;
      esac
      ;;
    *)
      printf '%s' "github.com answered $wn_status for $wn_url, so $wn_what did not arrive and $wn_then"
      ;;
  esac
}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  # Git Bash, MSYS2 and Cygwin all answer uname with the name of their own
  # layer rather than "windows", so without this a Windows user who reached for
  # the one line install they already knew was told to build from source,
  # about a platform that has a release. WSL answers linux and installs the
  # Linux build, which is the right one for it.
  mingw*|msys*|cygwin*)
    die "this is Windows, which has its own installer. In PowerShell, run: irm https://antifailure.dev/install.ps1 | iex" ;;
  *) die "$os is not a platform this release supports; build from source with 'go build ./engine/cmd/af'" ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) die "$arch is not an architecture this release supports" ;;
esac

tmp=$(mktemp -d)
# Removed whether this succeeded or not. A half downloaded archive left in
# /tmp is the kind of thing somebody finds a year later and cannot explain.
#
# Made here rather than after the version is known, because the second way of
# asking which build is the newest needs somewhere to put a file.
#
# CTRL-C STOPS THE INSTALLER, and it used to be a pause. This was one trap for
# EXIT, INT and TERM, and a trap that does not exit is a handler that RESUMES:
# sh, bash, dash and zsh all removed $tmp and went on to the next command. An
# interrupt during the download killed curl, the script asked github.com again
# about a download that had not failed, and then said that github.com had not
# delivered the build, with exit status 1. So a person who pressed Ctrl-C was
# told the release was broken, and a script that ran this could not tell that
# it had been cancelled.
#
# Each signal is now cleaned up after and then raised again with its own
# handler removed, so the installer dies of the signal it was sent, which is
# what lets whatever ran it stop as well. abandon undoes a placement that is
# part way through; see placing below.
trap 'rm -rf "$tmp"' EXIT
trap '{ abandon || :; }; trap - EXIT INT; kill -INT $$' INT
trap '{ abandon || :; }; trap - EXIT TERM; kill -TERM $$' TERM
placing=""
renaming=""
abandon() {
  rm -rf "$tmp"
  # The rename that puts af in place and the line that clears placing are two
  # commands, and a trap runs between commands, so a signal can arrive with af
  # already replaced and placing still set. Rolling the runner back then would
  # pair the old runner with the new af. Once the rename has begun, the
  # temporary af still existing is what says it did not complete: mv consumes
  # it on success and leaves it on failure.
  if [ -n "$placing" ] && [ -n "$renaming" ] && [ ! -e "$BIN_DIR/.af.new.$$" ]; then
    placing=""
    [ -z "$runner_aside" ] || rm -rf "$runner_aside"
  fi
  [ -n "$placing" ] || return 0
  rm -f "$BIN_DIR/.af.new.$$"
  if [ -e "$staged" ]; then
    # Stopped before the new runner took its place: it goes, and the old one
    # comes back if it had already been moved aside.
    rm -rf "$staged"
    if [ -n "$runner_aside" ] && [ ! -e "$runner_dir" ]; then
      mv "$runner_aside" "$runner_dir" 2>/dev/null || true
    fi
  else
    restore_runner
  fi
}

# Which build is the newest, and what each kind of version token names.
#
# Two shapes of token name a release here, and the download needs two facts from
# either one. TAG is the release tag the download URL is built from. BARE is the
# version part of the archive name, antifailure_<BARE>_<os>_<arch>.tar.gz.
#
#   build-<id>   a build of one commit on main, for example
#                build-20261212-153045-1a2b3c4. BARE is the bare id.
#   v<semver>    a release from before builds existed, for example v1.10.0. BARE
#                is the semver without its v, 1.10.0.
#
# The id is YYYYMMDD-HHMMSS-<sha7>, from the commit's committer date and the first
# seven hex digits of its sha. Every green commit on main is published as a build
# and promoted to latest, so latest is the newest build. The newest three stay
# published, and the last one of each of the last seven days. The older semver releases were removed on 2026-12-22, and that shape
# is still read so that asking for one gets a clear answer about it.
#
# is_build_id and set_tag_fields check the shape only. set_tag_fields sets TAG and
# BARE for a tag of either shape and returns 1 for anything else. Every value that
# reaches it has already been checked against the characters a tag is made of,
# because the result is pasted into a URL below.
is_build_id() {
  case "$1" in
    [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) return 0 ;;
    *) return 1 ;;
  esac
}
set_tag_fields() {
  case "$1" in
    build-*)
      stf_bare=${1#build-}
      is_build_id "$stf_bare" || return 1
      ;;
    v[0-9]*.*)
      stf_bare=${1#v}
      case "$stf_bare" in *[!0-9A-Za-z._+-]*) return 1 ;; esac
      ;;
    *) return 1 ;;
  esac
  TAG=$1
  BARE=$stf_bare
}

# Resolving "latest" without asking a rate limited API.
#
# THIS TOLD PEOPLE THERE WAS NO RELEASE WHEN THE TRUTH WAS THAT WE COULD NOT ASK.
# It read api.github.com/repos/$REPO/releases/latest, which allows an
# unauthenticated caller SIXTY requests an hour PER IP ADDRESS and answers 403
# once that is spent. `curl -f` turned the 403 into an empty string, the sed and
# head pipeline swallowed the exit status, and the empty version then fell into a
# die reading "no release was found; set AF_VERSION to install a specific one".
# The one thing we knew for certain was that no answer had arrived; the one thing
# the reader was told was the thing we did not know.
#
# It is not a rare corner. Sixty per hour is shared by everybody behind one
# address, so a corporate NAT, a cloud network and any shared CI runner reach it
# without doing anything unusual, and the advertised one line install is the
# first thing a stranger runs. Our own CI hit it on #576: the job that installs
# the way a customer's workflow does runs this eleven times, and its first
# invocation was told the product has no releases.
#
# github.com/$REPO/releases/latest answers the same question by redirecting to
# releases/tag/<tag>. It is the website rather than the API, it needs no token
# and it carries no per address budget, so the case that broke cannot happen.
#
# Serving the version from antifailure.dev instead was considered and refused.
# Every green commit on main is published as a build and promoted to latest, so
# releases/latest is already the newest build, and a version file on the site
# would be a second copy of that same fact, written at a different moment. An
# installer that quietly installs a build older than the one it was asked for is
# worse than one that says it could not ask.
TAG=""
BARE=""
if [ "$VERSION" = "latest" ]; then
  latest_url="https://github.com/$REPO/releases/latest"
  # `|| answer=` rather than a bare assignment: an assignment from a command
  # substitution carries that command's exit status, and set -e would leave
  # through it without saying anything, which is the shape of the defect above.
  answer=$(probe_url "$latest_url") || answer=""
  status=$(status_of "$answer")
  location=$(location_of "$answer")

  # A redirect is the one part of this exchange the far end chooses, so what
  # comes back is treated as input rather than as a version. It is only ever
  # used to build URLs on github.com that this script composes itself, and the
  # archive is still checked against its published checksum either way, but a
  # segment carrying a slash or a query string would compose a URL nobody
  # intended. Anything outside the characters a git tag is made of is no answer,
  # and so is a tag that is neither a build tag nor a semver release tag.
  refused=0
  # Where the redirect landed, because the three places it can land are three
  # different facts. A tag is the answer. The releases page is a repository that
  # has published nothing. ANYWHERE ELSE is not evidence about the repository at
  # all: it is what a proxy with its own certificate, a sign-in portal in front of
  # a network, or a repository that has been renamed answers with, and blaming the
  # product for it would be this script's own defect in a smaller sentence.
  landed=""
  case "$location" in
    */releases/tag/?*)
      tag=${location##*/}
      case "$tag" in
        *[!0-9A-Za-z._+-]*) refused=1 ;;
        *) set_tag_fields "$tag" || refused=1 ;;
      esac
      ;;
    */releases|*/releases/) landed=index ;;
    ?*) landed=elsewhere ;;
  esac

  # A SECOND WAY TO ASK, for an answer that carried no redirect to read.
  #
  # BusyBox wget cannot report a Location at all, and it is the wget on Alpine,
  # which this script's own header names as a machine somebody pipes it into. The
  # version lookup that reads a redirect would refuse there, and the lookup this
  # replaced did not, so this branch is the difference between fixing a defect and
  # trading it for a different one.
  #
  # github.com serves the newest release's own assets under
  # releases/latest/download/<name>, so checksums.txt for that release arrives
  # through a redirect any tool follows silently, with no header reading and no
  # API. Every archive it names carries the version token in its file name, in the
  # same convention the download URL is composed from, so that token is the
  # answer. A build id is the token of a build and a semver is the token of a
  # legacy release, and set_tag_fields tells them apart exactly as it does for the
  # redirect. A token that is neither is no answer.
  #
  # It is also what answers if the redirect ever stops being a redirect, which is
  # why the trigger is an answer with no tag in it rather than a particular tool.
  if [ -z "$TAG" ] && [ "$refused" = 0 ] && [ -z "$landed" ]; then
    case "$status" in
      2*|3*)
        if fetch "https://github.com/$REPO/releases/latest/download/checksums.txt" \
            "$tmp/latest-checksums.txt" 2>/dev/null; then
          tok=$(sed -n 's/^[0-9a-f]\{64\}  *antifailure_\([0-9][0-9A-Za-z.+-]*\)_[a-z0-9]*_[a-z0-9]*\.tar\.gz$/\1/p' \
            "$tmp/latest-checksums.txt" | head -1)
          if [ -n "$tok" ]; then
            if is_build_id "$tok"; then
              set_tag_fields "build-$tok" || :
            else
              set_tag_fields "v$tok" || :
            fi
          fi
        fi
        ;;
    esac
  fi

  # Every answer gets its own sentence. They used to share one, and the one they
  # shared named the single thing that was never true when it printed.
  if [ -z "$TAG" ]; then
    pick="Set AF_VERSION to a build id or a release tag from https://github.com/$REPO/releases to install a specific one"
    # What was refused is deliberately not quoted back. It came from a redirect,
    # so it is somebody else's bytes, and an installer that prints them to a
    # terminal prints whatever control characters they hold.
    [ "$refused" = 0 ] \
      || die "$latest_url pointed at something that is not a build or release tag, so which build is the newest could not be established. $pick"
    case "$status" in
      000)
        die "nothing answered at $latest_url, so which build is the newest could not be established. Check that this machine can reach github.com, then run this again. $pick"
        ;;
      403|429)
        die "github.com answered $status for $latest_url, which is what it tells an address that has asked for too much, so which build is the newest could not be established. Wait and run this again. $pick"
        ;;
      404)
        die "github.com answered 404 for $latest_url, so there is no $REPO to install from, or it is not public"
        ;;
      *)
        case "$landed" in
          index)
            die "github.com answered $status for $latest_url and pointed at the list of releases rather than at one, so $REPO has published no build to install. $pick"
            ;;
          elsewhere)
            die "$latest_url was answered with $status and a redirect to somewhere that is not a release, which is what a proxy or a sign-in portal in front of this network answers with, so which build is the newest could not be established. $pick"
            ;;
          *)
            die "github.com answered $status for $latest_url and named no build, so which build is the newest could not be established. $pick"
            ;;
        esac
        ;;
    esac
  fi
else
  # A pin. Both spellings of a build id are accepted, and so is a bare semver,
  # which gets the v its release tag carries. Anything else is refused here,
  # before any request is made, because the value is pasted into URLs below.
  pin=$VERSION
  if is_build_id "$pin"; then
    pin="build-$pin"
  fi
  case "$pin" in
    [0-9]*.*) pin="v$pin" ;;
  esac
  set_tag_fields "$pin" \
    || die "AF_VERSION=$VERSION is not a version this installer can install. Use latest, a build id such as 20261212-153045-1a2b3c4 (with or without its build- prefix), or an older release tag such as v1.10.0 (with or without the v)."
fi

# A build is the newest thing this installer can install, and the message that
# says what was installed depends on which kind it was.
case "$TAG" in
  build-*) is_build=1 ;;
  *) is_build=0 ;;
esac

name="antifailure_${BARE}_${os}_${arch}"
base="https://github.com/$REPO/releases/download/$TAG"

say "Downloading $name"
# The third answer this script used to collapse into one: a release that exists
# and has no build for this platform is not the same as a network that dropped
# the download, and "could not download" was said to both.
#
# 2>/dev/null, and it is the whole point of the line rather than tidiness. curl
# is invoked with -sS, which is silent but SHOWS errors, so a refused archive
# printed `curl: (56) The requested URL returned error: 404` at the reader
# immediately BEFORE the sentence below, which was written to replace exactly
# that kind of noise. The number in it is curl's own error code and not the
# status: the same 404 came out as 22 through one path and 56 through another,
# so a reader who takes it for an HTTP status is reading a different number
# every time. why_not re-asks the URL and reports the status itself, so nothing
# is lost by silencing the tool, and the two other fetch call sites in this
# script already silence it. This one was the odd one out.
fetch "$base/$name.tar.gz" "$tmp/$name.tar.gz" 2>/dev/null \
  || die "$(why_not "$base/$name.tar.gz" "the build for $os $arch" "nothing was installed")"

# The checksum is checked rather than assumed, and there is no path through
# this block that installs an unverified archive.
#
# IT USED TO FAIL OPEN THREE WAYS, and README told people it did not. A missing
# checksums.txt printed a warning and installed; a machine with neither shasum
# nor sha256sum printed a warning and installed; a checksums.txt with no line
# for this archive skipped the comparison in silence. Only a positive mismatch
# stopped anything. Every one of those is the case an attacker arranges: the
# whole point of tampering with a download is that you also control what else
# the same server hands out, so "the checksum file was not there" is not the
# benign case, it is the interesting one.
#
# A warning inside `curl | sh` is worth nothing anyway. It scrolls past on a
# machine that is already executing the thing being warned about.
#
# The cost of closing it is real and it is small: an installer that stops on a
# release with no checksums.txt. Both published releases have one, the release
# workflow builds it from the per-artifact .sha256 files and signs it with
# sigstore, and it verifies the archives against it before publishing. So this
# refuses nothing that exists today, and it refuses everything that should be
# refused tomorrow.
# Three tools rather than two. openssl reports either "SHA256(f)= hash" or
# "SHA2-256(f)= hash" depending on its major version, so the hash is taken as
# the last field rather than by matching the label.
need_sum() {
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  else
    return 1
  fi
}

# "no checksums.txt was published for $VERSION" is what this said for a network
# that dropped the file as well, which is the same lie the version lookup told:
# a refusal is reported as a fact about the release. It still refuses either way,
# and that is the point of the block above, but the reader is now told which of
# the two they have, because only one of them is worth running again.
fetch "$base/checksums.txt" "$tmp/checksums.txt" 2>/dev/null \
  || die "$(why_not "$base/checksums.txt" "checksums.txt" "the download cannot be verified, so this refuses to install")"

expected=$(grep " $name.tar.gz\$" "$tmp/checksums.txt" | awk '{print $1}' | head -1)
[ -n "$expected" ] \
  || die "checksums.txt for $TAG names no $name.tar.gz, so the download cannot be verified; refusing to install"

actual=$(need_sum "$tmp/$name.tar.gz") \
  || die "no sha256 tool was found, so the download cannot be verified; install one of shasum, sha256sum or openssl and run this again"

[ -n "$actual" ] \
  || die "the sha256 tool on this machine produced no hash, so this download cannot be verified; refusing to install"
[ "$actual" = "$expected" ] \
  || die "the download does not match its published checksum; refusing to install"
say "Checksum verified"

# Everything below unpacks and places what the archive holds, and every step of
# it reports its own failure.
#
# It used to let `set -e` deliver somebody else's error, which turned out not to
# be true either. `A || { B && C; }` is an AND-OR list, and this machine's
# /bin/sh does not apply -e to it at all: with no af inside the archive, cp
# printed "No such file or directory" and the script went on to print
# "Installed ... to $BIN_DIR/af", write the profile line, and exit 0. So a
# release assembled wrong reported a successful install of a file that was not
# there. Each step is an explicit `if !` now, for that reason.
tar -C "$tmp" -xzf "$tmp/$name.tar.gz" 2>/dev/null \
  || die "$name.tar.gz could not be unpacked, although it matched its published checksum; the release archive is damaged, so please report it at https://github.com/$REPO/issues"

# The archive is checked against what it promises before anything is placed. A
# hash proves the bytes arrived intact; it says nothing about the release having
# been assembled with every file in it, and that is a mistake made at build time
# rather than in transit, so the hash cannot see it.
#
# Only the files without which the install does not work. The runner's
# package-lock.json is checked separately below and NOT required, and the
# distinction is not a softening: this script ships on every push to main,
# independently of release.yml, so it runs against releases that were built
# before it existed. Every archive up to and including v0.1.1 shipped no
# lockfile, and requiring one here would have refused `curl ... | AF_VERSION=v0.1.1
# sh` outright, turning a dependency pinning defect into an installer that
# installs nothing. Refuse what cannot be verified; say what is missing where
# the thing still works.
for want in af runner/src/main.ts runner/package.json; do
  [ -e "$tmp/$name/$want" ] \
    || die "$name.tar.gz unpacked with no $want in it, so this release is incomplete; refusing to install, and please report it at https://github.com/$REPO/issues"
done

# Said loudly and once, rather than silently or fatally. Without the lockfile
# `af runner install` resolves the version ranges in package.json afresh, so the
# runner this release was tested with is not the runner it runs, and two people
# installing one release get two different trees. af runner check reports the
# same thing about the installed tree.
unpinned=0
[ -e "$tmp/$name/runner/package-lock.json" ] || unpinned=1

# Guarded, and each directory on its own, because one unguarded mkdir was the
# last raw tool error left in this script. `mkdir -p "$BIN_DIR" "$PREFIX"` under
# set -e printed `mkdir: /some/path: Permission denied` at the reader and exited,
# with none of this script's own words, straight after "Checksum verified". The
# die below cannot cover it: that one fires when the FILE cannot be written into
# a directory that already exists, and says nothing about a directory that could
# not be created. Two arguments to one mkdir also printed the SAME line twice
# whenever BIN_DIR sits under PREFIX, which is the default, and BSD mkdir creates
# the second argument before set -e stops the script, so an unwritable BIN_DIR
# left an empty PREFIX behind as well as an unexplained failure.
mkdir -p "$BIN_DIR" 2>/dev/null \
  || die "$BIN_DIR could not be created, so nothing was installed; check that you can write to it, or set AF_PREFIX or AF_BIN_DIR to somewhere you can"

# The runner source goes where `af runner install` looks for one, and af looks
# relative to ITSELF: <bin>/runner or <bin>/../share/antifailure/runner, never
# under AF_PREFIX. So it is placed beside the bin directory, which for the
# default layout is $PREFIX/share/antifailure/runner exactly as before, and for
# AF_BIN_DIR=~/.local/bin is ~/.local/share/antifailure/runner.
#
# It used to go under $PREFIX whatever AF_BIN_DIR said, so an install into a
# custom bin directory reported success with a runner af could not find, and
# `af runner install` answered AF-AGT-004 naming two paths, neither of which
# was where this script had just put it.
share_dir="$(cd "$BIN_DIR/.." 2>/dev/null && pwd)/share/antifailure"
runner_dir="$share_dir/runner"

# AN UPGRADE THAT FAILS PART WAY LEAVES WHAT WAS THERE. The new runner is copied
# beside the old one first, where a failure changes nothing. Then the old runner
# is moved aside, the new one takes its name, af is written, and only once both
# are in place is the old runner removed. Any failure on the way puts back what
# it moved. This used to rm -rf the old runner before copying the new one, after
# af had already been replaced, so a copy that failed left a new af and no
# runner at all.
staged="$runner_dir.new.$$"
runner_aside=""
restore_runner() {
  rm -rf "$runner_dir"
  [ -z "$runner_aside" ] || mv "$runner_aside" "$runner_dir" 2>/dev/null
  rm -rf "$staged"
}
# From here until af is in place an interrupt has something to undo, and the
# signal handlers near the top undo it the same way the failures below do.
placing=1
if ! { mkdir -p "$share_dir" && cp -R "$tmp/$name/runner" "$staged"; } 2>/dev/null; then
  rm -rf "$staged"
  die "the runner could not be written to $share_dir, so nothing was installed; check that you can write to it, or set AF_BIN_DIR to somewhere you can"
fi
if [ -e "$runner_dir" ]; then
  runner_aside="$runner_dir.old.$$"
  if ! mv "$runner_dir" "$runner_aside" 2>/dev/null; then
    rm -rf "$staged"
    die "the runner already in $share_dir could not be moved aside, so nothing was installed; check that you can write to it"
  fi
fi
if ! mv "$staged" "$runner_dir" 2>/dev/null; then
  restore_runner
  die "the runner could not be put in place in $share_dir, so nothing was installed; check that you can write to it"
fi

# af is written to a temporary name in the same directory and renamed over the
# old one, so the old af stays whole until the new one is complete. A rename
# within a directory is atomic, and a running af keeps the file it opened.
if ! { cp "$tmp/$name/af" "$BIN_DIR/.af.new.$$" && chmod 0755 "$BIN_DIR/.af.new.$$" \
       && renaming=1 && mv -f "$BIN_DIR/.af.new.$$" "$BIN_DIR/af"; } 2>/dev/null; then
  rm -f "$BIN_DIR/.af.new.$$"
  restore_runner
  die "af could not be written to $BIN_DIR, so nothing was installed; check that you can write to it, or set AF_PREFIX to somewhere you can"
fi
placing=""
[ -z "$runner_aside" ] || rm -rf "$runner_aside"

# A tree left at the old location by an earlier installer is a source with no
# dependencies, and af test finds it before it finds anything else. Removing it
# turns a mysterious node failure into AF-AGT-004, whose remediation now works.
# Never the runner just placed, which is the same directory when AF_BIN_DIR is
# the prefix itself.
if [ -d "$PREFIX/runner" ] && [ ! -d "$PREFIX/runner/node_modules" ] \
   && [ "$(cd "$PREFIX/runner" && pwd)" != "$(cd "$runner_dir" && pwd)" ]; then
  rm -rf "$PREFIX/runner"
fi

say ""
if [ "$is_build" = 1 ]; then
  say "Installed antifailure build $BARE to $BIN_DIR/af"
else
  say "Installed antifailure $BARE to $BIN_DIR/af"
fi
# AF_VERSION goes after the pipe, on sh: written before curl it reaches curl
# and not the installer, which then installs the newest build anyway.
say "To pin this build later: curl -fsSL https://antifailure.dev/install.sh | AF_VERSION=$TAG sh"
if [ "$unpinned" = 1 ]; then
  say ""
  say "warning: $TAG shipped no runner/package-lock.json, so af runner install"
  say "will resolve the runner's dependency ranges as they are today rather than"
  say "installing what this release was tested with. af runner check reports it."
fi

# ---------------------------------------------------------------------------
# Putting af where the shell will actually find it.
#
# This block used to be two blocks that did not talk to each other. The first
# tested whether BIN_DIR was on PATH and, on the miss, printed an export line.
# The second then printed three bare `af` commands to run next, unconditionally.
# So the script knew af was unreachable and told the reader to run it three
# times anyway, and all three said "command not found". The export it printed
# was session only besides, so a reader who did paste it lost af again on
# closing the terminal, with nothing having said that would happen.
#
# The first fix printed better instructions and left the writing to the reader.
# That was still the wrong shape: an install that ends in homework is an install
# that failed, and every comparable tool has concluded the same. So the default
# now finishes the job. One export line, appended to the profile the login shell
# actually reads, printed in full so nothing is a surprise and anybody can undo
# it by deleting the line it just showed them.
#
# Prompting first is not available: a script piped into sh has consumed stdin,
# and there is no terminal to ask on. What makes taking the action without
# asking acceptable is that it is one line, it is shown, it is reversible, and
# AF_NO_MODIFY_PATH=1 declines it in advance. What makes NOT taking it
# unacceptable is that the alternative is the bug this block exists to fix.
#
# Every branch below ends in commands that work. Where PATH was set up, they are
# bare. Where it was declined, could not be written, or the shell is one this
# does not know, they carry the full path instead, because printing `af doctor`
# to somebody who cannot run `af doctor` is the whole defect.
# ---------------------------------------------------------------------------

# AF_PREFIX with no HOME set is a real combination inside a container, and this
# has to reach the end without dereferencing HOME when it is not there. An empty
# $home would also turn every "$home"/* pattern below into /*, which matches
# every absolute path, so each one is guarded.
home=${HOME:-}

# The line written into a profile names $HOME rather than the expanded path, so
# a home directory that moves does not leave a dead entry behind.
path_ref=$BIN_DIR
under_home=0
if [ -n "$home" ]; then
  case "$BIN_DIR" in
    "$home"/*)
      path_ref="\$HOME/${BIN_DIR#"$home"/}"
      under_home=1
      ;;
  esac
fi
export_line="export PATH=\"$path_ref:\$PATH\""
fish_line="fish_add_path \"$path_ref\""

display_path() {
  if [ -n "$home" ]; then
    case "$1" in
      "$home"/*) printf '~/%s\n' "${1#"$home"/}" ;;
      *) printf '%s\n' "$1" ;;
    esac
  else
    printf '%s\n' "$1"
  fi
}

on_path() {
  case ":$PATH:" in
    *":$BIN_DIR:"*) return 0 ;;
    *) return 1 ;;
  esac
}

# Which file a new terminal reads is a per shell question, and now that this
# writes by default, getting it wrong is worse than the bug: a line appended to
# ~/.bashrc on a zsh machine is a silent failure wearing the costume of a fix.
#
# $SHELL is the login shell, which is the one a new terminal will start. The
# shell running this script is sh either way, so $0 would say nothing useful. A
# container that runs this with no SHELL at all is common enough to be worth the
# second lookup; bash in sh mode fills SHELL in from the passwd entry by itself,
# so getent only matters where /bin/sh is dash.
shell_path=${SHELL:-}
if [ -z "$shell_path" ] && command -v getent >/dev/null 2>&1; then
  shell_path=$(getent passwd "$(id -u)" 2>/dev/null | cut -d: -f7)
fi
shell_name=${shell_path##*/}

profile=""
profile_line=""
session_line=""
case "${home:+$shell_name}" in
  zsh)
    profile="${ZDOTDIR:-$home}/.zshrc"
    profile_line=$export_line
    session_line=$export_line
    ;;
  bash)
    # macOS terminals start login shells, which read .bash_profile and never
    # .bashrc unless something sources it. Linux terminals start interactive
    # non login shells, which read .bashrc and never .bash_profile.
    if [ "$os" = "darwin" ]; then
      profile="$home/.bash_profile"
    else
      profile="$home/.bashrc"
    fi
    profile_line=$export_line
    session_line=$export_line
    ;;
  fish)
    # fish_add_path rather than a set -gx line, because it both persists and
    # applies to the shell it runs in, so fish is the one shell where the
    # profile line and the line that fixes this terminal are the same command.
    # It also refuses to add a path twice by itself.
    profile="$home/.config/fish/config.fish"
    profile_line=$fish_line
    session_line=$fish_line
    ;;
esac

# Both spellings, because a reader who added the line by hand may well have
# written the expanded path where this writes $HOME. Missing that would append a
# duplicate on every run, and this runs by default now.
in_profile() {
  [ -n "$profile" ] && [ -f "$profile" ] || return 1
  grep -qF "$BIN_DIR" "$profile" 2>/dev/null && return 0
  grep -qF "$path_ref" "$profile" 2>/dev/null && return 0
  return 1
}

# One command rather than three.
#
# This printed `af doctor`, `af runner install` and `af init`, in that order,
# which was right about the order and wrong about the shape. Three commands is a
# sequence, a sequence can be interrupted, and nothing in it told somebody who
# came back an hour later which of the three they had already run. Worse, the
# list stopped at the third: `af init` writes a manifest and leaves the reader
# in front of a manifest with no idea that `af up` comes next.
#
# `af setup` is the whole path. It skips what is already done, so running it
# again after an interruption continues where it stopped, and it is the first
# step the README, the documentation and `af` itself name. It writes files, so
# it is never put on the line the reader pastes to fix this terminal: that line
# is pasted wherever they happen to be, and this has to run in their project.
next_steps() {
  say "  af setup           run this in your project. It does the whole first run"
}
# The same command for a branch that could not put af on the PATH, so the reader
# gets something that runs rather than a name that will not resolve.
next_steps_full() {
  say "     $1/af setup"
}

# Said by the installer rather than left for af runner install to discover,
# because the installer knows now and the reader is reading now. A missing
# dependency named at the end of a successful install is a minute of somebody's
# time; the same one discovered three commands later is a bug report.
node_note() {
  command -v node >/dev/null 2>&1 && return 0
  say ""
  say "node was not found, and af runner install needs node 22.6 or newer."
  if [ "$os" = "darwin" ]; then
    say "Get it from https://nodejs.org, or with: brew install node"
  else
    say "Get it from https://nodejs.org, or from your distribution's packages."
  fi
}

# af runner install made a copy for this user, and af test runs that copy. An
# install of a new af leaves it as it was, so this says when the two differ.
runner_note() {
  copy="${HOME:-}/.antifailure/runner"
  [ -n "${HOME:-}" ] && [ -f "$copy/src/main.ts" ] || return 0
  old=$(cd "$runner_dir" && find src package.json package-lock.json tsconfig.json -type f 2>/dev/null \
    | while IFS= read -r f; do cmp -s "$f" "$copy/$f" || { echo old; break; }; done)
  [ -n "$old" ] || return 0
  say ""
  say "Browser checks still use the old runner in ~/.antifailure/runner. Replace it with:"
  say ""
  say "  af runner install"
}

wrote=""
reason=""
if [ -n "${GITHUB_PATH:-}" ]; then
  reason=ci
elif [ -n "${AF_NO_MODIFY_PATH:-}" ]; then
  reason=declined
elif in_profile; then
  reason=already
elif [ -z "$profile" ]; then
  reason=unknown_shell
elif on_path && [ "$under_home" = 0 ]; then
  # A directory the reader chose outside their home and has already put on
  # PATH is one they are managing themselves, and a line in their profile for
  # something that already works is the unrequested change worth not making.
  reason=managed
else
  # The braces matter. `printf ... >>"$profile" 2>/dev/null` applies the
  # redirections left to right, so the failing append reports "Permission
  # denied" to a stderr that has not been silenced yet, and the reader gets a
  # raw shell error above the message written to explain it.
  if mkdir -p "$(dirname "$profile")" 2>/dev/null \
    && { printf '\n# Added by the Antifailure installer. Delete this line to undo it.\n%s\n' \
           "$profile_line" >> "$profile"; } 2>/dev/null; then
    wrote=$profile
  else
    reason=write_failed
  fi
fi

say ""
if [ "$reason" = ci ]; then
  # Every step gets a fresh process and a fresh PATH, so the step that runs af
  # is never the one that installed it. GITHUB_PATH is what the runner reads
  # between steps, and appending is guarded because the runner replays this
  # file into every later step.
  grep -qxF "$BIN_DIR" "$GITHUB_PATH" 2>/dev/null \
    || printf '%s\n' "$BIN_DIR" >> "$GITHUB_PATH"
  say "Added $BIN_DIR to PATH for the rest of this job."
  say ""
  say "Next:"
  next_steps
elif [ -n "$wrote" ]; then
  say "Added this to $(display_path "$wrote"), so every new terminal finds af:"
  say ""
  say "  $profile_line"
  say ""
  say "Delete that line to undo it, or install with AF_NO_MODIFY_PATH=1 to skip"
  say "this step."
  if on_path; then
    say ""
    say "Next:"
    next_steps
  else
    say ""
    say "This terminal started before that line existed. Paste this to fix it here:"
    say ""
    say "     $session_line"
    say ""
    say "Next:"
    next_steps
  fi
elif [ "$reason" = already ] || [ "$reason" = managed ]; then
  if on_path; then
    say "Next:"
    next_steps
  else
    say "$(display_path "$profile") already puts af on the PATH. This terminal started"
    say "before that line existed. Paste this to fix it here:"
    say ""
    say "     $session_line"
    say ""
    say "Next:"
    next_steps
  fi
else
  # PATH was not set up and will not be, so nothing below may print a bare af.
  # Numbered anyway, because step 2 depends on step 1 in exactly the way the
  # original defect denied: the full paths work today, the bare names only
  # after the line above is in a file.
  case "$reason" in
    declined)
      if [ -n "$profile" ]; then
        say "AF_NO_MODIFY_PATH is set, so $(display_path "$profile") was left alone and af is"
        say "not on your PATH."
        say ""
        say "1. Add this line to it to put it there:"
      else
        say "AF_NO_MODIFY_PATH is set, so no profile was touched and af is not on your"
        say "PATH."
        say ""
        say "1. Add this line to the file your shell reads at startup:"
      fi
      ;;
    write_failed)
      say "$(display_path "$profile") could not be written, so af is not on your PATH."
      say ""
      say "1. Add this line to it, or to any file your shell reads at startup:"
      ;;
    *)
      if [ -z "$home" ]; then
        say "HOME is not set, so this installer cannot tell which file your shell reads"
        say "at startup, and it did not guess at one."
        say ""
        say "1. Add this line to that file:"
      elif [ -n "$shell_name" ]; then
        say "Your login shell is $shell_name, and this installer does not know how to make"
        say "that permanent for it, so it did not guess at a file."
        say ""
        say "1. Add this line to the file your shell reads at startup, which for a"
        say "   POSIX shell is usually ~/.profile:"
      else
        say "This installer could not tell which shell you use, because SHELL is not"
        say "set, so it did not guess at a file."
        say ""
        say "1. Add this line to the one your shell reads at startup, which is"
        say "   usually ~/.profile:"
      fi
      ;;
  esac
  say ""
  if [ "$shell_name" = "fish" ]; then
    say "     $fish_line"
  else
    say "     $export_line"
  fi
  say ""
  say "2. Until then af answers to its full path. Run this in your project. It does"
  say "   the whole first run:"
  say ""
  next_steps_full "$(display_path "$BIN_DIR")"
fi
node_note
runner_note
# The brace opened on the second line closes on the line below, and nothing may
# follow it, on that line or after it. Whatever did would be outside the brace,
# so a download that stopped just before it would run the whole installer and
# leave it out without a word, which is the defect the brace is for.
}
