"use client";

import { useEffect, useRef } from "react";

export type SheetId = "privacy";

export function ContentSheet({
  open,
  onClose,
}: {
  open: boolean;
  id: SheetId;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (open && !element.open) element.showModal();
    if (!open && element.open) element.close();
  }, [open]);

  return (
    <dialog
      ref={dialog}
      aria-labelledby="privacy-summary-title"
      onCancel={onClose}
      onClose={onClose}
      onClick={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
      className="fixed inset-0 m-auto max-h-[calc(100dvh-40px)] w-[calc(100%-40px)] max-w-[520px] overflow-y-auto rounded-[12px] border border-gray-new-90 bg-white p-0 text-[#0c0d0d] shadow-lg backdrop:bg-black/50"
    >
      <div className="p-7 sm:p-5" onClick={(event) => event.stopPropagation()}>
        <h2 id="privacy-summary-title" className="font-title text-[32px] leading-[0.95] font-medium tracking-extra-tight">Your privacy</h2>
        <p className="mt-4 text-base leading-normal tracking-extra-tight text-gray-new-30">Signing in uses your GitHub profile to identify you and create a session.</p>
        <ul className="mt-5 space-y-4 text-base leading-normal tracking-extra-tight text-gray-new-30">
          <li>Account records include your GitHub ID, name, login, avatar, and verified email. Session records include your IP address and browser.</li>
          <li>When enabled, website analytics include page counts and PostHog session replay. Typed values are masked before recording.</li>
          <li>Global Privacy Control, Do Not Track, and the measurement switch on the privacy page disable website measurement.</li>
          <li>Production snapshots and raw test data stay in your infrastructure by default.</li>
        </ul>
        <a href="/privacy" className="mt-6 inline-flex min-h-11 items-center text-base font-medium tracking-extra-tight underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d] focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-black">Read the full privacy notice →</a>
        <button type="button" onClick={onClose} className="mt-4 flex min-h-11 w-full items-center justify-center rounded-full bg-[#0c0d0d] px-5 text-base font-medium tracking-extra-tight text-white transition-colors duration-200 hover:bg-[#303236] focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-black">Close</button>
      </div>
    </dialog>
  );
}
