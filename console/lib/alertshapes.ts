// What the Alerts page says about a run of the timer and about a channel.

import type { Tone } from "./tone.ts";

export interface TimerRun {
  id: string;
  dueAt: string;
  state: string;
  verdict: string | null;
  detail: string | null;
}

export interface Channel {
  id: string;
  kind: "slack" | "webhook" | "mail";
  branch: string | null;
  host: string | null;
  last4: string | null;
  person: string | null;
  lastMessage: { state: string; error: string | null; at: string } | null;
}

export interface AlertSettings {
  repository: string;
  defaultBranch: string;
  canStoreAddress: boolean;
  canSendMail: boolean;
  timer: {
    time: string;
    timeZone: string;
    workflows: string[];
    workflowFile: string;
    nextAt: string;
  } | null;
  runs: TimerRun[];
  channels: Channel[];
  knownWorkflows: string[];
}

/** A run that was asked for and has no answer is never shown as a pass. */
export function runResult(run: Pick<TimerRun, "state" | "verdict">): { word: string; tone: Tone } {
  switch (run.state) {
    case "starting":
      return { word: "Starting", tone: "neutral" };
    case "asked":
      return { word: "Waiting", tone: "neutral" };
    case "running":
      return { word: "Running", tone: "neutral" };
    case "not_started":
      return { word: "Did not start", tone: "fail" };
    case "no_report":
      return { word: "No report", tone: "fail" };
  }
  switch (run.verdict) {
    case "pass":
      return { word: "Passed", tone: "pass" };
    case "fail":
      return { word: "Failed", tone: "fail" };
    case "flaky":
      return { word: "Flaky", tone: "warn" };
    case null:
      return { word: "Stopped", tone: "warn" };
    default:
      return { word: "No answer", tone: "warn" };
  }
}

export function runNote(run: Pick<TimerRun, "state" | "verdict" | "detail">): string {
  switch (run.state) {
    case "starting":
      return "GitHub is being asked to start it.";
    case "running":
      return "It reports here when it ends.";
    case "asked":
      return "GitHub was asked to start it. It reports here when it begins.";
    case "not_started":
      return run.detail ?? "The reason was not recorded.";
    case "no_report":
      return "Look at the Actions tab of the repository.";
  }
  switch (run.verdict) {
    case "pass":
      return "Every workflow passed.";
    case "fail":
      return "At least one workflow or rule failed. Runs has the details.";
    case "flaky":
      return "At least one workflow passed only on a second try.";
    case null:
      return "It was cancelled, ran out of time, or never had an environment.";
    default:
      return "At least one workflow could not be judged.";
  }
}

export function channelName(channel: Channel): string {
  if (channel.kind === "mail") return `Mail to ${channel.person ?? "a member"}`;
  if (channel.kind === "slack") return `Slack, ending in ${channel.last4}`;
  return `${channel.host}, ending in ${channel.last4}`;
}

export function lastMessage(channel: Channel): { word: string; tone: Tone } {
  switch (channel.lastMessage?.state) {
    case undefined:
      return { word: "Nothing sent yet", tone: "neutral" };
    case "sent":
      return { word: "Sent", tone: "pass" };
    case "given_up":
      return { word: "Not sent", tone: "fail" };
    default:
      return { word: "Trying again", tone: "warn" };
  }
}

/** The names a person typed, one for each comma or line. */
export function workflowNames(text: string): string[] {
  return [...new Set(text.split(/[,\n]/).map((s) => s.trim()).filter(Boolean))];
}

/** An instant on the clock of a time zone, such as "Wed, Dec 23, 02:30". */
export function onClock(iso: string, timeZone: string): string {
  return new Intl.DateTimeFormat("en-US", {
    timeZone, weekday: "short", month: "short", day: "numeric",
    hour: "2-digit", minute: "2-digit", hourCycle: "h23",
  }).format(new Date(iso));
}
