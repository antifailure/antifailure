import type { Page } from '../src/login.ts';

/** FakePage records what was typed and pressed, and answers with whatever the
 *  test says the application would show. */
export class FakePage implements Page {
  filled: Record<string, string> = {};
  clicked: string[] = [];
  visited: string[] = [];
  outcome: RegExp | null;
  current = 'https://app.test/login';

  constructor(outcome: RegExp | null) { this.outcome = outcome; }

  /** Which paths show the sign-in form. Every path, by default, which is the
   *  application that answers a protected route with its sign-in screen. */
  signInAt: readonly string[] | null = null;

  async goto(url: string) { this.visited.push(url); this.current = url; }
  async fill(field: RegExp, value: string) { this.filled[field.source] = value; }
  checked: string[] = [];
  async check(field: RegExp) { this.checked.push(field.source); }
  async has(_field: RegExp) {
    if (this.signInAt === null) return true;
    return this.signInAt.some((p) => this.current.endsWith(p));
  }
  /** What the application does when a control is pressed.
   *
   * A sign-in message is captured in response to the request, never before it.
   * Modelling that ordering here is what the login tests are about: an inbox
   * seeded up front describes an application that sent the message before
   * anybody asked, which no application does. */
  onClick: (() => void) | undefined;

  async click(control: RegExp) {
    this.clicked.push(control.source);
    this.onClick?.();
  }
  async waitForAny(patterns: readonly RegExp[]): Promise<RegExp | null> {
    if (this.outcome === null) return null;
    return patterns.find((p) => p.source === this.outcome!.source) ?? null;
  }
  async text() { return ''; }
  url() { return this.current; }
}
