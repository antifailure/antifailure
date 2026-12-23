#!/usr/bin/env bash
# Says whether a red dogfood run is red for the interface inspection alone.
#
#   tools/dogfood/only-findings.sh <folder with the report and the record>
#
# Such a run may leave a pull request green for now. Every other red stays red: a
# run that broke says nothing about the change, and anything else that dogfood
# finds is as good as before. What this cannot recognise is red too.
set -euo pipefail

dir="${1:?the folder with the report and the record}"
broke() { echo "::error title=Dogfood is red::$1"; exit 1; }

for f in dogfood-report.md dogfood-report.json dogfood-record.json; do
  [ -s "$dir/$f" ] || broke "The run left no $f."
done
jq -e . "$dir/dogfood-report.json" >/dev/null 2>&1 || broke "The report cannot be read."

# What is let off is the interface inspection and nothing else, because only its
# answers change on the same code. A workflow that failed, a check, a rule about
# the data or about security, or a difference that the oracle found is red.
#
# 8 is the exit code of af for a check that judged and said no. Every other code
# but 0 means that it could not judge.
bad="$(jq -r --slurpfile report "$dir/dogfood-report.json" '
  # Each of these was there in one run and gone in the next, on the same code. A
  # kind goes in only after that was seen, and all of them go once it is mended.
  # Any other kind is red, also one that is new, such as ui.still_signed_in.
  ["ui.layout_shift", "ui.server_error", "ui.message_too_brief",
   "ui.blank_page", "ui.no_recovery", "ui.hidden_until_hover"] as $comes_and_goes
  | $report[0] as $r
  | [$r.Findings[] | select(.Level == "fail") | .Rule] as $failed
  | [ (if (.steps | type) != "array" or ([.steps[] | select(.name == "ci" and .exit_code == 8)] | length) != 1
         then "af ci did not end with a verdict" else empty end),
      (.steps[] | select(.name != "ci" and .exit_code != 0) | "\(.name) ended with \(.exit_code)"),
      ([.steps[].name] as $ran | ("oracle", "scenarios") | select(. as $step | $ran | index($step) | not) | "\(.) did not run"),
      (.steps[] | select(.over_budget == true) | "\(.name) took longer than it may"),
      (if .swept != true or (.events["env.destroyed"] // 0) < 1 then "what it made was not cleaned up" else empty end),
      (if ((.leaked // []) | length) > 0 or (.events["resource.leaked"] // 0) > 0 then "it left something behind" else empty end),
      ((.findings // ["the record says nothing about the run itself"])[]),
      (if ($failed | length) == 0 then "it was red for something that is not a finding" else empty end),
      ($failed | unique[] | select(. as $rule | $comes_and_goes | index($rule) | not) | "\(.) is not known to come and go"),
      ($r.Findings[] | select(.Level == "fail" and (.Rule == "ui.unverified" or .NotChecked == true or .not_checked == true)) | "\(.Rule) says that the interface was not looked at"),
      ($r.Workflows[] | select(.Verdict != "pass") | "the workflow \(.Name) came out \(.Verdict)"),
      (($r.Checks // [])[] | select(.Verdict != "pass") | "the check \(.Name) came out \(.Verdict)"),
      (($r.Invariants // [])[] | select(.Held != true) | "the rule about the data \(.Name) does not hold")
    ] | join(", ")' "$dir/dogfood-record.json" 2>/dev/null)" || broke "The record or the report cannot be read."
[ -z "$bad" ] || broke "This is more than a finding that comes and goes: $bad."
echo "The run went to its end, and found only what is known to come and go."
