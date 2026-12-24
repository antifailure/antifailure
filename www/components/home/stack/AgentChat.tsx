"use client";

import { useEffect, useRef, useState } from "react";
import LINKS from "@/constants/links";
import { Board, Cell } from "@/components/stack/kit";
import { Shot, type ShotName } from "./Shot";
import { Tried } from "./Tried";
import "./agent-chat.css";

const TESTERS: { name: string; text: string; more: string; href: string; shot: ShotName; alt: string }[] = [
  {
    name: "Tell an agent what to do.",
    text: "“Invite a friend.” It does that on every change.",
    more: "How to write a task",
    href: LINKS.agents,
    shot: "task",
    alt: "An agent stands beside a web page with a form and a button.",
  },
  {
    name: "Or let it look around.",
    text: "It shows you where people get stuck.",
    more: "How exploring works",
    href: LINKS.exploration,
    shot: "maze",
    alt: "An agent finds its way through a maze to a green flag.",
  },
  {
    name: "Then send a crowd.",
    text: "Simulated people try it on old phones.",
    more: "What the crowd finds",
    href: LINKS.interface,
    shot: "crowd",
    alt: "A crowd of people with phones in front of a page of your app.",
  },
];

/** One step of a test. The box explains it (title, text, result); the chat gives it one short line (doing, then said). */
type Step = { title: string; text: string; shot: ShotName; result: string; doing: string; said: string };
type Talk = {
  ask: string;
  /** copy, try, fix, try again: the second is the one that goes wrong */
  steps: [Step, Step, Step, Step];
};

/** The questions under the chat, in words for somebody who has never tested software. The boxes do the explaining. */
const TALKS: Talk[] = [
  {
    ask: "Will my update break the app?",
    steps: [
      {
        title: "We copy your app.",
        text: "Your real app is not touched.",
        shot: "appCopy",
        result: "Copied",
        doing: "Copying your app",
        said: "Copied your app",
      },
      {
        title: "We try the update.",
        text: "Your app freezes and customers wait.",
        shot: "updateFrozen",
        result: "Your app froze",
        doing: "Trying the update",
        said: "The update froze your app",
      },
      {
        title: "Your AI fixes it.",
        text: "The app keeps running while it updates.",
        shot: "updateFixed",
        result: "Fixed",
        doing: "Fixing the update",
        said: "Fixed the update",
      },
      {
        title: "We try it again.",
        text: "This time nobody has to wait.",
        shot: "updateSafe",
        result: "Safe to go live",
        doing: "Trying it again",
        said: "Safe to go live",
      },
    ],
  },
  {
    ask: "Can customers still pay?",
    steps: [
      {
        title: "We copy your app.",
        text: "No real card is ever charged.",
        shot: "appCopy",
        result: "Copied",
        doing: "Copying your app",
        said: "Copied your app",
      },
      {
        title: "An AI goes shopping.",
        text: "It clicks and types like a customer.",
        shot: "payStuck",
        result: "It can’t pay",
        doing: "An AI is shopping",
        said: "The Pay button is stuck",
      },
      {
        title: "Your AI fixes it.",
        text: "The Pay button works again.",
        shot: "payFixed",
        result: "Fixed",
        doing: "Fixing the Pay button",
        said: "Fixed the Pay button",
      },
      {
        title: "It goes shopping again.",
        text: "This time the order goes through.",
        shot: "payDone",
        result: "Safe to go live",
        doing: "Shopping again",
        said: "Safe to go live",
      },
    ],
  },
  {
    ask: "Can it handle a big crowd?",
    steps: [
      {
        title: "We copy your app.",
        text: "Your real customers notice nothing.",
        shot: "appCopy",
        result: "Copied",
        doing: "Copying your app",
        said: "Copied your app",
      },
      {
        title: "We send a crowd.",
        text: "Pretend customers, all at once.",
        shot: "crowdStuck",
        result: "Too slow",
        doing: "Sending a crowd",
        said: "Your app got too slow",
      },
      {
        title: "Your AI fixes it.",
        text: "It finds the slow part and speeds it up.",
        shot: "crowdFixed",
        result: "Fixed",
        doing: "Fixing the slow part",
        said: "Fixed the slow part",
      },
      {
        title: "We send them again.",
        text: "This time your app stays fast.",
        shot: "crowdFlows",
        result: "Safe to go live",
        doing: "Sending them again",
        said: "Safe to go live",
      },
    ],
  },
];

const KEY = 24; // one typed letter
const SEND = 260; // the finished question stands in the field before it is sent
/** How long each of the four steps takes. The color of its drawing comes in over the same time. */
const TIMES = [1300, 1900, 2000, 1700];
const DONE = TIMES.length;

/** What the chat says before anybody asks. */
const BEFORE = ["Copied your app", "Customers couldn’t pay", "Fixed it", "Safe to go live"];

/** One line of an answer: what the agent is doing, then how it went. The second of the four goes wrong. */
function Line({ i, at, doing, said }: { i: number; at: number; doing?: string; said: string }) {
  const done = at > i;
  return (
    <li className={i === 1 && done ? "call bad" : "call"} data-later={i > at || undefined}>
      {done ? <Tried bad={i === 1} /> : <i className="busy" />}
      <span>{done ? said : doing}</span>
    </li>
  );
}

/** A box of the board while a question is being answered. It lies over what the box says otherwise. */
function StepBox({ talk, i, at, wide }: { talk: Talk; i: number; at: number; wide?: boolean }) {
  const { title, text, shot, result } = talk.steps[i]!;
  const state = at < i ? "next" : at === i ? "now" : "done";
  const sizes = wide ? "(max-width: 860px) 88vw, 520px" : "(max-width: 860px) 88vw, 300px";
  return (
    <div className={wide ? "cell step" : "cell tester step"} data-state={state} data-cms-skip style={{ animationDelay: `${i * 60}ms` }}>
      <div>
        <h3>
          {i + 1}. {title}
        </h3>
        <p className="cell-text">{text}</p>
        <p className={i === 1 ? "result bad" : "result"}>
          {state === "done" ? <Tried bad={i === 1} /> : <i className="busy" />}
          {state === "done" ? result : state === "now" ? "Working on it" : "Next"}
        </p>
      </div>
      <div className="art" aria-hidden="true" style={{ transitionDuration: `${TIMES[i]}ms` }}>
        <Shot name={shot} sizes={sizes} first />
        <Shot name={shot} sizes={sizes} first className="lit" />
      </div>
    </div>
  );
}

/**
 * An example chat with a coding agent, and four boxes around it. A press on a question plays its answer: the boxes
 * become the four steps of that test, and each gets its color while the chat says the same thing. Another press
 * starts the other question at once. With reduced motion the finished answer is there straight away.
 */
export function AgentChat() {
  const [asked, setAsked] = useState<number | null>(null); // the question the board shows
  const [round, setRound] = useState(0); // goes up with every press, so the same question starts from the beginning
  const [typing, setTyping] = useState<number | null>(null);
  const [letters, setLetters] = useState(0);
  const [at, setAt] = useState(0);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const first = useRef<HTMLButtonElement>(null);
  useEffect(() => () => clearTimeout(timer.current), []);

  const run = (step: number) => {
    setAt(step);
    if (step < DONE) timer.current = setTimeout(() => run(step + 1), TIMES[step]);
  };
  const ask = (n: number) => {
    clearTimeout(timer.current);
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) {
      setAsked(n);
      setRound((r) => r + 1);
      setAt(DONE);
      return;
    }
    const { length } = TALKS[n]!.ask;
    const type = (count: number) => {
      setLetters(count);
      timer.current = setTimeout(
        () => {
          if (count < length) return type(count + 1);
          setTyping(null);
          setAsked(n);
          setRound((r) => r + 1);
          run(0);
        },
        count < length ? KEY : SEND,
      );
    };
    setTyping(n);
    type(1);
  };
  const reset = () => {
    clearTimeout(timer.current);
    setTyping(null);
    setAsked(null);
    first.current?.focus({ preventScroll: true });
  };

  const talk = asked === null ? null : TALKS[asked]!;
  const chosen = typing ?? asked;
  const box = (i: number, wide?: boolean) => talk && <StepBox key={`${round}-${i}`} talk={talk} i={i} at={at} wide={wide} />;
  return (
    <Board>
      <div className="two lean" data-asked={talk ? "" : undefined}>
        <Cell
          title="Your coding agent checks first."
          text="Connect Claude Code, Cursor or Codex once. It finds what broke and fixes it."
        >
          <Shot name="machine" alt="Code changes go into a machine with the Antifailure logo. One is turned away with a cross, the others leave with a check mark." sizes="(max-width: 860px) 88vw, 520px" />
          <p className="more">
            <a href={LINKS.mcp}>Connect your agent</a>
          </p>
          {box(0, true)}
        </Cell>
        <figure className="chat">
          <figcaption>
            Example chat
            {talk && (
              <button type="button" data-cms-skip onClick={reset}>
                Start over
              </button>
            )}
          </figcaption>
          <div className="talks">
            <ol className="before">
              <li className="you">Is this change safe?</li>
              {BEFORE.map((said, i) => (
                <Line key={said} i={i} at={DONE} said={said} />
              ))}
            </ol>
            {talk && (
              <ol key={round} className="now" data-at={at} data-cms-skip>
                <li className="you">{talk.ask}</li>
                {talk.steps.map(({ doing, said }, i) => (
                  <Line key={said} i={i} at={at} doing={doing} said={said} />
                ))}
              </ol>
            )}
          </div>
          <div className="type" aria-hidden="true" data-typing={typing !== null || undefined}>
            <span>{typing === null ? "Ask your agent" : TALKS[typing]!.ask.slice(0, letters)}</span>
            <svg viewBox="0 0 32 32">
              <circle cx="16" cy="16" r="16" />
              <path d="M16 23V10M10 15.5L16 9.5l6 6" />
            </svg>
          </div>
          <div className="asks" role="group" aria-label="Questions to try" data-cms-skip>
            {TALKS.map((t, n) => (
              <button key={t.ask} ref={n === 0 ? first : undefined} type="button" aria-pressed={chosen === n} onClick={() => ask(n)}>
                {t.ask}
              </button>
            ))}
          </div>
          <p className="said" role="status" data-cms-skip>
            {talk && at === DONE ? talk.steps.map((step) => `${step.said}.`).join(" ") : ""}
          </p>
        </figure>
      </div>
      <div className="three" data-asked={talk ? "" : undefined}>
        {TESTERS.map(({ name, text, more, href, shot, alt }, i) => (
          <article className="cell tester" key={name}>
            <div>
              <h3>{name}</h3>
              <p className="cell-text">{text}</p>
              <p className="more">
                <a href={href}>{more}</a>
              </p>
            </div>
            <Shot name={shot} alt={alt} sizes="(max-width: 860px) 88vw, 300px" />
            {box(i + 1)}
          </article>
        ))}
      </div>
    </Board>
  );
}
