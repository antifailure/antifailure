#!/usr/bin/env bash
#
# The G8 forbidden token scan.
#
# Documentation is a product surface, and the tokens below are the ones that
# say a page was never finished: a note to the author, a slot nobody filled, a
# name that belongs to a person or a customer rather than to the product, an
# address that only resolves inside somebody's network, or an identifier that
# names a real cloud tenant.
#
# Usage:
#   tools/docs/forbidden.sh [path ...]
#
# With no paths it scans the documentation site and the repository's front
# door. Exit 0 means zero hits.

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# Overridable so the scan's own tests can drive it with their own files. The
# defaults are the repository's, which is what every real invocation uses.
exemptions="${AF_FORBIDDEN_EXEMPTIONS:-$root/tools/docs/forbidden-exemptions.tsv}"
extra="${AF_FORBIDDEN_EXTRA:-$root/tools/docs/forbidden-extra.txt}"

if [ "$#" -gt 0 ]; then
  targets=("$@")
else
  # The pages a user reads, and nothing else. docs/plan is the build log for
  # this repository rather than product documentation: it exists to record what
  # is unfinished, so scanning it for the word for unfinished would be a gate
  # that can only be passed by lying in it.
  targets=(
    "$root/docs/src/content/docs"
    "$root/examples"
    "$root/README.md"
    "$root/CONTRIBUTING.md"
    "$root/SECURITY.md"
    "$root/CODE_OF_CONDUCT.md"
  )
fi

# Every target has to be there. This dropped the ones that were not and only
# refused when none was left, so the day the documentation directory is renamed
# the scan would go on reading the README and the examples and report the same
# green line with a smaller number in it.
absent=0
for t in "${targets[@]}"; do
  if [ ! -e "$t" ]; then
    echo "forbidden: $t does not exist, so this check is looking in the wrong place. If the documentation moved, change the path in tools/docs/forbidden.sh; if you passed the path, correct it." >&2
    absent=$((absent + 1))
  fi
done
if [ "$absent" -gt 0 ]; then
  exit 1
fi

# Each rule is a name and an extended regular expression. Matching is case
# sensitive, because TODO and WIP are markers rather than words and a case
# insensitive scan would fire on "wip" inside an identifier. The prose words
# carry their sentence initial form explicitly instead, which is how "Lorem
# ipsum" is caught: it is always written that way and a bare lowercase rule
# missed it.
#
# Word boundaries are explicit: "hack" must not fire on "hackathon", and "xxx" must not fire on a
# hexadecimal digest that happens to contain it.
#
# The last three are classes rather than words. An address ending .internal,
# .corp, .lan or .local resolves on somebody's private network and nowhere
# else; a bare GUID in documentation is almost always a real subscription or
# tenant identifier that was pasted from a console.
#
# Two of the plan's tokens are scoped to their marker sense rather than matched
# as bare words, and the reason is that both are also product vocabulary here.
# The sandbox really does hand a container a placeholder credential, and a
# migration really does run against a temporary server. A gate that fired on
# those would be answered by rewording accurate documentation, which is the
# gate making the product worse. What is caught instead is the slot nobody
# filled and the note that says this is not the real thing yet.
rules=(
  'unfinished note|\<(TODO|TBD|FIXME|WIP)\>'
  'filler text|\<[Ll]orem\>'
  'a promise instead of a page|[Cc]oming soon'
  'an unfilled slot|(\[insert|\[placeholder|<placeholder|PLACEHOLDER|\{\{[A-Z_]{2,}\}\}|\<xxx\>|\[Object Object\])'
  'work marked as not the real thing|(\<[Hh]ack(y|s)?\>|[Tt]emporary (workaround|solution|fix|measure|shim|stub|answer)|[Ff]or the time being)'
  'an address that resolves only inside a private network|[a-z0-9-]+\.(internal|corp|lan|local)\>'
  'a subscription or tenant identifier|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}'
)

# Names of people and customers cannot be pattern matched, so they are listed.
# The file is the mechanism; what goes in it is a decision for whoever knows
# which names must never appear.
if [ -f "$extra" ]; then
  while IFS= read -r line; do
    case "$line" in ''|'#'*) continue ;; esac
    rules+=("a name that is not the product's|\\<${line}\\>")
  done < "$extra"
fi

hits=0
used=""
report() {
  local file=$1 line=$2 why=$3 text=$4
  local rel=${file#"$root"/}

  # An exemption is a path, the rule it excuses, and a reason. All three, so
  # that reading the file tells you why a hit was allowed rather than only
  # that somebody allowed it.
  if [ -f "$exemptions" ]; then
    while IFS=$'\t' read -r epath ewhy _; do
      case "$epath" in ''|'#'*) continue ;; esac
      if [ "$epath" = "$rel" ] && [ "$ewhy" = "$why" ]; then
        used="$used$epath	$ewhy
"
        return 0
      fi
    done < "$exemptions"
  fi

  printf '%s:%s: %s\n    %s\n' "$rel" "$line" "$why" "$text" >&2
  hits=$((hits + 1))
}

# Installed dependencies and build output are pruned rather than scanned.
# An example with a package.json puts thousands of other people's READMEs
# under node_modules, and this scan is about the documentation this project
# ships. Left in, the first JavaScript example turned a clean run into 98
# documents and five problems, none of them ours.
#
# A target that holds no document is refused, one target at a time, for the
# same reason a missing one is. A directory that exists and has nothing in it
# to read printed "0 documents, 0 forbidden tokens" and exited 0, and a
# documentation directory emptied by a move would have hidden behind the
# documents the other targets still hold.
files=""
for t in "${targets[@]}"; do
  found=$(find "$t" \
    \( -type d \( -name node_modules -o -name .next -o -name dist -o -name vendor \) -prune \) -o \
    -type f \( -name '*.md' -o -name '*.mdx' \) -print)
  if [ -z "$found" ]; then
    echo "forbidden: $t holds no .md or .mdx file, so this check is looking in the wrong place and read nothing there. Point it at where the documents are." >&2
    absent=$((absent + 1))
    continue
  fi
  files="$files$found
"
done
if [ "$absent" -gt 0 ]; then
  exit 1
fi
files=$(printf '%s' "$files" | sort -u)
count=$(printf '%s\n' "$files" | grep -c . || true)

# The documents as an argument list, so that the exit status this reads is
# grep's own. Through xargs a grep that found nothing and a grep that could not
# run both came back as 123.
docs=()
while IFS= read -r f; do
  docs+=("$f")
done <<< "$files"

broken=0
for rule in "${rules[@]}"; do
  why=${rule%%|*}
  pattern=${rule#*|}
  # 0 is a hit and 1 is none. Anything else is grep saying it could not do what
  # it was asked: an expression it cannot compile, a file it cannot read. That
  # went to /dev/null beside an `|| true`, so the rule matched nothing, said
  # nothing and passed. A name in forbidden-extra.txt with an unclosed bracket
  # in it was a name this scan never looked for.
  #
  # -H, because grep leaves the file name off when it is handed one file, and
  # the split below then read the line number as the path and the start of the
  # text as the line number. A page scanned by its own path was reported under
  # a number, and an exemption for it could never match.
  status=0
  found=$(grep -HnE -e "$pattern" -- "${docs[@]}") || status=$?
  if [ "$status" -gt 1 ]; then
    echo "forbidden: grep could not apply the rule \"$why\" and says why above, so no document was checked against it. Correct the expression, or the line of forbidden-extra.txt it was built from." >&2
    broken=$((broken + 1))
    continue
  fi
  while IFS= read -r hit; do
    [ -z "$hit" ] && continue
    file=${hit%%:*}
    rest=${hit#*:}
    line=${rest%%:*}
    text=${rest#*:}
    report "$file" "$line" "$why" "$text"
  done <<< "$found"
done
hits=$((hits + broken))

# An exemption that excuses nothing is a claim about the tree that stopped
# being true. Left alone it becomes a licence nobody granted.
if [ -f "$exemptions" ]; then
  stale=0
  while IFS=$'\t' read -r epath ewhy ereason; do
    case "$epath" in ''|'#'*) continue ;; esac
    if [ -z "$ereason" ]; then
      echo "forbidden: the exemption for $epath has no reason" >&2
      stale=$((stale + 1))
      continue
    fi
    case "$used" in
      *"$epath	$ewhy"*) ;;
      *)
        echo "forbidden: the exemption for $epath ($ewhy) matches nothing and can be deleted" >&2
        stale=$((stale + 1))
        ;;
    esac
  done < "$exemptions"
  hits=$((hits + stale))
fi

if [ "$hits" -gt 0 ]; then
  echo "forbidden: $count documents, $hits problems" >&2
  exit 1
fi
echo "forbidden: $count documents, 0 forbidden tokens"
