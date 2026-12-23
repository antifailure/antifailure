// What an application without a browser under it has to offer to be inspected,
// and what an inspection of one says.
//
// The inspection is written once, against NativeApp, and never asks which
// platform it is on. A platform that cannot do something answers so, and the
// report names what was therefore not looked at.

import type { AxNode } from '../drivers/ax.ts';
import { UI_KINDS, type Severity, type UIFinding, type UIReport } from '../ui/types.ts';

export type NativeSurface = 'ios' | 'android' | 'desktop';

export interface Rect { readonly x: number; readonly y: number; readonly width: number; readonly height: number }

/** Node is the shared accessibility node, with where it is on the screen. */
export interface Node extends AxNode {
  readonly children?: readonly Node[];
  /** bounds are in the same units as Screen.window. Absent when the platform
   *  does not say, and nothing is then claimed about where it is. */
  readonly bounds?: Rect;
  /** visible is false for one the platform says is not on the screen now. */
  readonly visible?: boolean;
  /** selected is a tab or a row that is already the chosen one. */
  readonly selected?: boolean;
  /** secret is a password field, whose value is never read or reported. */
  readonly secret?: boolean;
  /** onlyIdentifier is a name no screen reader says: the developer's own. */
  readonly onlyIdentifier?: boolean;
  /** identifier is the developer's own name for it, when it has another one. */
  readonly identifier?: string;
  /** foreign is a web page inside the application. Nothing says whose it is, so
   *  nothing in it is pressed or typed into. */
  readonly foreign?: boolean;
  /** covered is something the platform says a finger cannot reach where it is. */
  readonly covered?: boolean;
  /** scrolls is a container whose content can be brought into view, or something
   *  inside one when the platform says so of the thing itself. */
  readonly scrolls?: boolean;
}

/** Screen is one look at the application. */
export interface Screen {
  readonly root: Node;
  readonly title: string;
  readonly window: Rect;
}

/** Life is where the application is. `away` is another application in front,
 *  which is what following a web link does. `home` is nothing in front. */
export type Life = 'front' | 'away' | 'home' | 'gone';

export type Look = 'normal' | 'large_text' | 'dark' | 'turned';

export interface Image { readonly width: number; readonly height: number; readonly rgba: Uint8Array }

export interface NativeApp {
  readonly surface: NativeSurface;
  /** place names the application in a report: ios://dev.example.app */
  readonly place: string;
  /** start puts the application at its launch state, new, with the backend's
   *  address given. It is called before every separate check. */
  start(): Promise<void>;
  life(): Promise<Life>;
  screen(): Promise<Screen>;
  /** point goes to a control without pressing it, where there is a pointer, so
   *  that what lights up under one is not taken for what a press did. */
  point?(at: Node): Promise<void>;
  press(at: Node): Promise<void>;
  pressTwice(at: Node): Promise<void>;
  /** type replaces what a field holds. */
  type(into: Node, text: string): Promise<void>;
  /** typed is called once a form is filled, to put away what covers the screen. */
  typed?(): Promise<void>;
  /** back does what the platform offers everywhere: the edge swipe and the pull
   *  down on iOS, the system Back on Android, Escape on a desktop. */
  back(): Promise<void>;
  /** look changes how the person has set their device up. False when this
   *  platform has no such thing. */
  look(as: Look): Promise<boolean>;
  /** leaveAndReturn puts the application behind another and brings it back. */
  leaveAndReturn(): Promise<boolean>;
  picture(): Promise<Image | undefined>;
  /** cut lists the words that are cut short on the screen now. Absent when this
   *  machine has no way to tell. */
  cut(screen: Screen): Promise<readonly { readonly name: string; readonly shows: string }[] | undefined>;
  /** heard is what the application did that no screen shows: a file it opened, a
   *  message box, an error nothing caught. Reading it empties it. */
  heard(): Promise<readonly { readonly what: 'opened' | 'asked' | 'copied' | 'uncaught'; readonly detail: string }[]>;
  close(): Promise<void>;
}

/** Watched is the application without the three things that act on it. Those are
 *  the bench's, which asks first whether they may be done. */
export type Watched = Omit<NativeApp, 'press' | 'pressTwice' | 'type'>;

/** Only the kinds the web does not have. The rest are the web's, so that a
 *  report says the same thing the same way on every surface. */
export const NATIVE_KINDS = {
  crashed: 'defect', left_the_screen: 'defect', error_screen: 'defect', no_way_back: 'defect', stops_answering: 'defect',
} as const satisfies Record<string, Severity>;
export type NativeKind = keyof typeof NATIVE_KINDS | keyof typeof UI_KINDS;

export interface NativeFinding extends Omit<UIFinding, 'kind'> { readonly kind: NativeKind }

/** NativeReport is the web's report with the native kinds in it. unfinished is
 *  what the verdict needs and does not have: anything in it means the
 *  application was not judged, and the verdict is never a pass. */
export interface NativeReport extends Omit<UIReport, 'findings'> {
  readonly surface: NativeSurface;
  readonly findings: readonly NativeFinding[];
  readonly unfinished: readonly string[];
  readonly leftOut: string;
}
