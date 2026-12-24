"use client";

import { type ReactNode, useState } from "react";
import { Tried } from "./Tried";
import "./agent-chat.css";

type Line = { code: string; means: string };
type Talk = {
  ask: string;
  /** what the agent did, how it went, and the real tool of ours that it called */
  tried: [did: string, result: string, tool: string];
  plan: string;
  file: string;
  was: Line;
  now: Line;
  again: [did: string, result: string];
};

/**
 * Three questions for a coding agent. The tool names are the ones it really calls (engine/internal/mcp), and every
 * line of code says beside it what it means, so the chat can be followed without knowing any of it.
 */
const TALKS: Talk[] = [
  {
    ask: "Is this change safe to ship?",
    tried: ["Tried the change.", "Checkout stops.", "rehearse_migration_safety"],
    plan: "Not yet. I’ll do it in small steps, so nobody has to wait.",
    file: "orders.sql",
    was: { code: "ALTER COLUMN total_cents TYPE bigint;", means: "Everybody waits" },
    now: { code: "ADD COLUMN total_cents_new bigint;", means: "Nobody waits" },
    again: ["Tried it again.", "Safe to ship."],
  },
  {
    ask: "Can customers still pay?",
    tried: ["Tried to buy something.", "Can’t pay.", "run_browser_workflows"],
    plan: "No. The Pay button is switched off. I’ll turn it back on.",
    file: "checkout.tsx",
    was: { code: "<button disabled>Pay</button>", means: "Nobody can press it" },
    now: { code: "<button>Pay</button>", means: "Works again" },
    again: ["Tried again.", "The order goes through."],
  },
  {
    ask: "Can it handle a crowd?",
    tried: ["Sent a crowd.", "Orders load too slowly.", "run_load_test"],
    plan: "Not yet. It loads every order at once. I’ll load one page at a time.",
    file: "orders.ts",
    was: { code: "getOrders()", means: "Loads every order" },
    now: { code: "getOrders({ first: 20 })", means: "Loads the first 20" },
    again: ["Sent the crowd again.", "It stays fast."],
  },
];

/** One thing the agent did: whether it worked, what it was, and the tool it called. */
function Call({ bad, tool, children }: { bad?: boolean; tool: string; children: ReactNode }) {
  return (
    <li className={bad ? "call bad" : "call"}>
      <Tried bad={bad} />
      <span>{children}</span>
      <code>{tool}</code>
    </li>
  );
}

/**
 * All three answers are in the page from the server and lie on each other, so the chat is there without a script and
 * nothing moves when another one is chosen. A press only changes attributes; the lines then come in with CSS.
 */
export function AgentChat() {
  const [asked, setAsked] = useState(0);
  const [presses, setPresses] = useState(0);
  return (
    <figure className="chat">
      <figcaption>Example chat</figcaption>
      <div className="talks">
        {TALKS.map(({ ask, tried: [did, result, tool], plan, file, was, now, again }, n) => (
          <ol key={ask} data-shown={n === asked || undefined} data-play={n === asked && presses ? (presses % 2 ? "a" : "b") : undefined}>
            <li className="you">{ask}</li>
            <Call tool="start_environment">Copied your app</Call>
            <Call bad tool={tool}>
              {did} <b>{result}</b>
            </Call>
            <li>{plan}</li>
            <li className="edit">
              <p>
                Edited <b>{file}</b>
              </p>
              <del>
                <code>{was.code}</code> <small>{was.means}</small>
              </del>
              <ins>
                <code>{now.code}</code> <small>{now.means}</small>
              </ins>
            </li>
            <Call tool={tool}>
              {again[0]} <b>{again[1]}</b>
            </Call>
          </ol>
        ))}
      </div>
      <div className="type" aria-hidden="true">
        <span>Ask your agent</span>
        <svg viewBox="0 0 32 32">
          <circle cx="16" cy="16" r="16" />
          <path d="M16 23V10M10 15.5L16 9.5l6 6" />
        </svg>
      </div>
      <div className="asks" role="group" aria-label="Questions to try">
        {TALKS.map(({ ask }, n) => (
          <button
            key={ask}
            type="button"
            aria-pressed={n === asked}
            onClick={() => {
              setAsked(n);
              setPresses(presses + 1);
            }}
          >
            {ask}
          </button>
        ))}
      </div>
      <p className="said" role="status" data-cms-skip>
        {presses ? `${TALKS[asked]!.tried.slice(0, 2).join(" ")} ${TALKS[asked]!.plan} ${TALKS[asked]!.again.join(" ")}` : ""}
      </p>
    </figure>
  );
}
