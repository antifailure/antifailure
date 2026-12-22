import type { Metadata } from "next";
import Link from "next/link";
import { Lede, Standalone } from "@/components/ui";

/** This one is a server component already, so it needs no layout of its own. */
export const metadata: Metadata = { title: "That page is not here" };

export default function NotFound() {
  return (
    <Standalone title="That page is not here">
      <Lede>
        Nothing in the console has this address. The link may be out of date.
      </Lede>
      <div className="mt-6">
        <Link
          href="/environments"
          className="inline-flex h-11 items-center justify-center rounded-md bg-ink px-4 text-[14px] font-medium text-white transition-colors hover:bg-[#2b2b2b]"
        >
          Go to environments
        </Link>
      </div>
    </Standalone>
  );
}
