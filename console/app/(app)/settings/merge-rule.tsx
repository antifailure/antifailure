"use client";

import { useState } from "react";
import { Button, Card, CardSkeleton, ErrorState, Field, LinkButton, selectClass } from "@/components/ui";
import { ApiError, rest, useApi } from "@/lib/api";
import { ruleOf } from "@/lib/changeshapes";

const path = "/enterprise/merge-rule";

async function readRule(init: Parameters<typeof rest>[1]) {
  const rule = ruleOf(await rest(path, init));
  if (!rule) throw new ApiError("Could not read the approval rule.", 502, "INVALID_RULE");
  return rule;
}

export function MergeRuleCard({ csrf }: { csrf: string }) {
  const state = useApi(() => readRule({ cache: "no-store" }), []);
  const [selection, setSelection] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const saved = state.data?.selection;
  const value = selection ?? saved;

  async function save() {
    if (busy || !csrf || !value) return;
    setBusy(true);
    setMessage("");
    try {
      const rule = await readRule({ method: "PUT", csrf,
        body: value === "off" ? { enabled: false } : { enabled: true, requiredRole: value } });
      setSelection(null);
      setMessage(rule.pending ? "Saved. Some checks still need an update on GitHub." : "Saved.");
      state.reload();
    } catch (e) {
      setMessage(e instanceof ApiError ? e.message : "Could not save the rule. Try again.");
    } finally {
      setBusy(false);
    }
  }

  if (state.error?.status === 404 || state.error?.status === 403) return null;
  return (
    <Card title="Approval before merge" note="A second person must approve each change before the Antifailure check passes.">
      <div className="space-y-4 p-4 text-[13px] leading-6">
        {state.error?.status === 402 ? (
          <p>Approval is inactive because this installation needs an active licence.</p>
        ) : state.error ? <ErrorState error={state.error} retry={state.reload} /> :
          !state.data ? <CardSkeleton count={1} /> : !state.data.entitled ? (
            <div className="flex flex-wrap items-center gap-3">
              <p>Approval is inactive. Team and Enterprise include this rule.</p>
              <LinkButton href="/plan" variant="secondary">View plans</LinkButton>
            </div>
          ) : (
            <div className="flex flex-wrap items-end gap-3">
              <Field label="Who must approve">
                <select className={`${selectClass} mt-1.5 w-full`} value={value} disabled={busy}
                  onChange={(event) => { setSelection(event.target.value); setMessage(""); }}>
                  <option value="off">Off</option>
                  <option value="member">Member, admin or owner</option>
                  <option value="admin">Admin or owner</option>
                  <option value="owner">Owner</option>
                </select>
              </Field>
              <Button variant="primary" busy={busy} disabled={!csrf || saved === value} onClick={save}>Save rule</Button>
            </div>
          )}
        {message && <p role="status">{message}</p>}
        <p className="max-w-[62ch] text-muted">GitHub only blocks the merge where Antifailure is a required check. In the
          repository, open Settings, Rules, Rulesets and add <strong className="text-ink">Antifailure</strong> under
          required status checks.</p>
      </div>
    </Card>
  );
}
