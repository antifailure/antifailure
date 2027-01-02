"use client";

import { Suspense, useState } from "react";
import { useSearchParams } from "next/navigation";
import { CardSkeleton, Empty, ErrorState, LinkButton, Page } from "@/components/ui";
import { useSessionContext } from "@/components/session";
import { ApiError, rest, useApi } from "@/lib/api";
import { approvalOnlyOf, recordOf } from "@/lib/changeshapes";
import { ApprovalForm, RecordView } from "../record-view";

function Record({ id }: { id: string }) {
  const [saved, setSaved] = useState(false);
  const state = useApi(async () => {
    const body = await rest(`/enterprise/changes/${encodeURIComponent(id)}`, { cache: "no-store" });
    const target = approvalOnlyOf(body, id);
    if (target) return { target };
    const record = recordOf(body);
    if (!record) throw new ApiError("The record is incomplete.", 502, "INVALID_RECORD");
    return { record };
  }, [id]);
  if (state.data?.target) {
    const target = state.data.target;
    return (
      <Page title={`${target.repository}#${target.number}`}>
        <div className="max-w-2xl space-y-4 break-words">
          <p>Checks passed for attempt {target.attempt} of <code className="break-all">{target.headSha}</code>
            {" "}into <code className="break-all">{target.baseRef}</code>.</p>
          {saved ? <p role="status">Approval saved for this attempt.</p>
            : <ApprovalForm target={target} onSaved={() => setSaved(true)} />}
        </div>
      </Page>
    );
  }
  if (state.data?.record) return <RecordView change={state.data.record} reload={state.reload} />;
  return (
    // The way back is above the record, because what is under it waits for it.
    <Page title="Change record" actions={<LinkButton href="/changes" variant="secondary">All changes</LinkButton>}>
      {state.error ? <ErrorState error={state.error} retry={state.reload} /> : <CardSkeleton />}
    </Page>
  );
}

function Selected() {
  const id = useSearchParams().get("id");
  const org = useSessionContext().data?.orgId;
  if (!id || !/^[a-f\d-]{36}$/i.test(id)) {
    return <Page title="Change record"><Empty title="Choose a change" action={<LinkButton href="/changes">All changes</LinkButton>} /></Page>;
  }
  return <Record key={`${org}:${id}`} id={id} />;
}

export default function ChangeRecordPage() {
  return <Suspense fallback={<CardSkeleton />}><Selected /></Suspense>;
}
