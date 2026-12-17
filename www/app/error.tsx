"use client";

import { useEffect } from "react";
import { Button } from "@/components/layout/Button";
import { Container } from "@/components/layout/Container";

// Keep a recoverable page if a client component fails to render.
export default function Error({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  useEffect(() => {
    // Server-side digests are the only handle on what actually failed in
    // production, so keep it where somebody debugging can find it.
    console.error("[antifailure] render failed", error.digest ?? "", error);
  }, [error]);

  // No SiteLayout: the header and footer are part of what may have failed to
  // render, so this stands on its own and keeps the way out short.
  return (
    <main
      id="main"
      tabIndex={-1}
      className="flex min-h-screen flex-col justify-center bg-white py-40 safe-paddings text-[#0c0d0d] xl:py-28 md:py-16"
    >
      <Container size="860" className="w-full">
        <h1 className="font-title text-6xl leading-[0.95] font-medium tracking-extra-tight text-balance xl:text-[56px] lg:text-5xl md:text-4xl">
          We could not load this page.
        </h1>
        <p className="mt-6 max-w-[54ch] text-xl leading-snug tracking-extra-tight text-gray-new-30 md:mt-4 md:text-lg">
          Try again, or open the documentation. If the problem continues, send us a report.
        </p>

        {error.digest ? (
          <p className="mt-6 font-mono text-sm tracking-extra-tight text-gray-new-40">
            Reference <span className="text-[#0c0d0d]">{error.digest}</span>
          </p>
        ) : null}

        <div className="mt-9 flex flex-wrap items-center gap-4 md:flex-col md:items-stretch md:gap-y-3">
          <Button theme="filled" onClick={reset}>
            Try again
          </Button>
          <Button theme="outlined" href="/docs">
            Read the documentation
          </Button>
          <a
            href="https://github.com/antifailure/antifailure/issues/new"
            className="inline-flex min-h-11 items-center justify-center text-base tracking-extra-tight text-gray-new-30 underline decoration-gray-new-30/40 underline-offset-4 transition-colors duration-200 hover:text-[#0c0d0d] hover:decoration-[#0c0d0d]"
          >
            Report it
          </a>
        </div>
      </Container>
    </main>
  );
}
