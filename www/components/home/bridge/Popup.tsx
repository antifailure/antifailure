"use client";

import { type ReactNode, useEffect, useRef, useState } from "react";
import "./bridge.css";

/** A button and what it opens over the page. Close, Esc and a press beside the popup all lead back. */
export function Popup({
  button,
  label,
  look = "",
  children,
}: {
  button: ReactNode;
  label: string;
  look?: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (!open) return;
    const page = document.documentElement;
    const before = page.style.overflow;
    dialog.current?.showModal();
    page.style.overflow = "hidden";
    return () => {
      page.style.overflow = before;
    };
  }, [open]);
  return (
    <>
      <button type="button" className={`go line ${look}`} data-cms-skip onClick={() => setOpen(true)}>
        {button}
      </button>
      {open && (
        <dialog
          ref={dialog}
          className="br-film"
          aria-label={label}
          data-cms-skip
          onClose={() => setOpen(false)}
          onClick={(e) => {
            // the dialog fills only its own box, so a press on the dialog itself is a press beside it
            if (e.target === e.currentTarget) dialog.current?.close();
          }}
        >
          <div className="br-box">
            {children}
            <button type="button" className="br-close" onClick={() => dialog.current?.close()}>
              Close
              <svg viewBox="0 0 14 14" aria-hidden="true">
                <path d="M1 1l12 12M13 1L1 13" />
              </svg>
            </button>
          </div>
        </dialog>
      )}
    </>
  );
}
