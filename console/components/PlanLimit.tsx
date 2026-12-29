"use client";

import { planLimit } from "@/lib/subscription";
import { may } from "@/lib/roles";
import { useSessionContext } from "@/components/session";
import { LinkButton } from "@/components/ui";

/** The way on after a refusal that names the plan, for the people who may change it. */
export function PlanLimit({ message }: { message: string | null }) {
  const session = useSessionContext();
  if (!planLimit(message) || !may(session.data?.role, "billing.manage")) return null;
  return (
    <div className="mt-3 w-full">
      <LinkButton href="/plan" variant="secondary">See plans</LinkButton>
    </div>
  );
}
