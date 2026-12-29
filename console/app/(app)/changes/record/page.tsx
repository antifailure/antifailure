"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { CardSkeleton, Empty, ErrorState, LinkButton, Page } from "@/components/ui";
import { useSessionContext } from "@/components/session";
import { ApiError, rest, useApi } from "@/lib/api";
import { recordOf } from "@/lib/changeshapes";
import { RecordView } from "../record-view";

function Record({ id }: { id: string }) {
  const state = useApi(async () => {
    const record = recordOf(await rest(`/enterprise/changes/${encodeURIComponent(id)}`, { cache: "no-store" }));
    if (!record) throw new ApiError("The record is incomplete.", 502, "INVALID_RECORD");
    return record;
  }, [id]);
  if (state.data) return <RecordView change={state.data} reload={state.reload} />;
  return (
    <Page title="Change record">
      {state.error ? <ErrorState error={state.error} retry={state.reload} /> : <CardSkeleton />}
      <LinkButton href="/changes" variant="secondary">All changes</LinkButton>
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
