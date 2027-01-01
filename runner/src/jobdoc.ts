// The job document the engine sends af-runner on standard input.
//
// It lives apart from main.ts because main.ts starts a run the moment it is
// imported. A test that wants to read the document the engine writes, and check
// that the fields the runner acts on survive the read, has to import the type
// and the parser from here without starting anything.

import type { Workflow } from './workflow.ts';
import type { Persona } from './login.ts';
import type { ResolvedDiversity } from './personality.ts';
import type { Goal } from './explore.ts';
import type { UIJobDoc } from './ui/types.ts';
import type { AccessObjectDoc } from './access.ts';
import type { OthersDoc } from './others.ts';
import type { GateDoc } from './gate.ts';
import type { Surface } from './drivers/driver.ts';
import type { TerminalWorkflow } from './drivers/terminal.ts';
import type { DesktopApp } from './drivers/desktop.ts';
import type { PagesDoc } from './pages/read.ts';

export interface JobDocument {
  readonly choiceService?: 'none' | 'local-v1' | 'postgres-v1';
  readonly decisions?: { readonly expected?: readonly string[] };
  readonly base_url: string;
  readonly artifacts: string;
  /** workflows and personas are optional on the way in even though the engine
   *  always sends both now.
   *
   *  A nil Go slice marshals as null, and `af explore` builds a document with
   *  no workflows in it, so every exploration ever run reached here as
   *  {"workflows": null} and died on `doc.workflows.length` before the browser
   *  opened. The engine sends [] as of the same change that added this, which
   *  is the strict half; this is the tolerant half, and it is what keeps a
   *  runner working against an engine that predates the fix. One malformed
   *  field must not take a whole run with it. */
  readonly workflows?: readonly Workflow[] | null;
  readonly personas?: readonly Persona[] | null;
  /** diversity is the resolved per-agent personality plan. Absent means one
   *  neutral agent per workflow, which is what every run did before the engine
   *  learned to send this. */
  readonly diversity?: ResolvedDiversity;
  /** goals are exploratory runs. Present for 'af explore', absent for
   *  'af test'. One entry point rather than two binaries, because the browser,
   *  the sign in and the evidence capture are the same in both and a second
   *  main is a second place for them to drift. */
  readonly goals?: readonly Goal[];
  /** ui asks for an inspection of the interface. Present for `af ui` and for a
   *  check whose manifest turns it on. */
  readonly ui?: UIJobDoc | null;
  /** gate is the proxy every browser of this job has to use. Absent from an engine
   *  that predates it. */
  readonly gate?: GateDoc | null;
  /** accessProbes are the declared ownership-scoped objects the access-probe
   *  pass reaches as each persona for the authenticated authorization
   *  differential. Optional and tolerant like the lists above: a nil Go slice
   *  arrives as null or is absent, and either means no access probing, which is
   *  every run that has not declared access fixtures. */
  readonly accessProbes?: readonly AccessObjectDoc[] | null;
  /** pages asks what the pages of this copy say. */
  readonly pages?: PagesDoc | null;
  /** others asks for the first user's addresses to be opened as somebody else. */
  readonly others?: OthersDoc | null;
  /** af is the path to the engine binary, used to read the inbox. Absent
   *  means no inbox, and a workflow needing one is blocked rather than
   *  failed. */
  readonly af?: string;
  readonly work_dir?: string;
  /** branch names the environment this job drives, and is handed back to the
   *  engine on every command the runner sends it. Absent from an engine that
   *  predates it, and then the engine reads the branch checked out in
   *  work_dir, as it always did. See engineArguments in inbox.ts for what
   *  that cost. */
  readonly branch?: string;
  readonly attempts?: number;
  /** concurrency is how many `independent: true` workflows run at once. Absent
   *  means the runner's own default, which is AF_CONCURRENCY or the smaller of
   *  four and the CPU count. The engine omits it unless somebody set one. */
  readonly concurrency?: number;
  readonly headless?: boolean;
  /** surface names what this run drives. Absent means 'web', which is every
   *  run the engine sends today. A run that names a surface whose driver is not
   *  built (desktop) is refused loudly rather than reported as green. */
  readonly surface?: Surface;
  /** terminal are the command line workflows this run drives.
   *
   *  Sent alongside `workflows` rather than instead of them. A manifest may
   *  declare both, and a run that carried only one of the two lists would have
   *  to be two runs against one environment, which is two reports, two
   *  verdicts and two chances for them to disagree about the same change.
   *  Tolerant like the lists above: absent, null and empty all mean none. */
  readonly terminal?: readonly TerminalWorkflow[] | null;
  /** desktop says which application a desktop-surface run drives, and how to
   *  reach it: an Electron binary and its arguments, or a macOS application by
   *  name with a bundle to launch. Present only when surface is 'desktop', and
   *  REQUIRED then, because there is no default application the way there is a
   *  default base_url. A desktop run without it is blocked and says so. */
  readonly desktop?: DesktopApp;
  /** mobile is the device and application an ios or android run drives.
   *  Present only when surface is one of those two. Absent is a legal
   *  document and blocks the run with a reason rather than failing it, which
   *  is the same rule every other missing prerequisite follows here. */
  readonly mobile?: MobileDoc;
  /** live is the path to a local socket the engine is listening on, present
   *  only when somebody is watching this run. Absent means no watcher, which is
   *  the ordinary case: the sink becomes a no-op and the run is unchanged. The
   *  frames this streams never leave the machine the engine relays them from,
   *  and never reach the control plane. */
  readonly live?: string;
  /** secrets are the values the engine keeps out of everything it writes. They
   *  are here so that the runner can keep them out of what it sends to a model,
   *  and are used for nothing else. */
  readonly secrets?: readonly string[] | null;
  /** short_secrets are hidden only where they stand by themselves, because they
   *  are short enough to be a part of an ordinary word. */
  readonly short_secrets?: readonly string[] | null;
}

/** The device and application a mobile run drives.
 *
 *  Every field is optional except the application's identifier, because a
 *  machine with exactly one simulator or one attached device is the ordinary
 *  case and making somebody paste a udid into a manifest to describe it would
 *  be ceremony. What cannot be guessed is which app to drive, so that is
 *  required and its absence is refused rather than defaulted.
 */
export interface MobileDoc {
  /** The simulator udid or the adb serial. Absent picks the booted device,
   *  or the newest available one. */
  readonly device?: string;
  /** The built .app or .apk to install. Absent drives an application that is
   *  already installed. */
  readonly app?: string;
  /** The iOS bundle identifier, or the Android package name. */
  readonly id: string;
  /** The Android launchable activity. Ignored on iOS. */
  readonly activity?: string;
  /** The Android emulator image to boot when no device is attached. Ignored on
   *  iOS. Absent with exactly one image installed boots that one, because a
   *  machine with a single emulator does not need to be told which. */
  readonly avd?: string;
  /** Where the Appium server is listening. */
  readonly server?: string;
}

/** parseJobDocument reads the document the engine sent. Every field is optional on the
 *  way in, and main.ts is where an absent one is given its default. What a workflow
 *  expects is the exception: a dozen places read that list, and the engine sends null for
 *  a workflow that has none, so it is made a list here and nowhere else. */
export function parseJobDocument(raw: string): JobDocument {
  const doc = JSON.parse(raw) as JobDocument;
  const listed = <T extends { readonly expect: readonly string[] }>(all: readonly T[]) => all.map((w) => ({ ...w, expect: w.expect ?? [] }));
  return {
    ...doc,
    ...(doc.workflows ? { workflows: listed(doc.workflows) } : {}),
    ...(doc.terminal ? { terminal: listed(doc.terminal) } : {}),
  };
}
