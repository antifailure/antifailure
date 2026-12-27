// The surface driver abstraction and the drivers that are built. Web is
// exercised by the whole browser suite and desktop by test/desktop.test.ts;
// here we prove the registry, the loud refusal of the surface that is still
// scaffolded, and the terminal driver against a real process.

import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, readFileSync, realpathSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execPath } from 'node:process';
import {
  driverFor, surfaces, assertAvailable, NotImplementedError, type Surface, type SurfaceDriver,
} from '../src/drivers/driver.ts';
import { collector } from './live_collector.ts';
import * as ios from '../src/drivers/ios.ts';
import * as android from '../src/drivers/android.ts';
import * as desktop from '../src/drivers/desktop.ts';
import { runTerminal, asText, EXIT_GRACE_MS, QUIET_MS } from '../src/drivers/terminal.ts';
import { Screen } from '../src/drivers/screen.ts';
import { socketSink } from '../src/live.ts';
import type { WorkflowResult } from '../src/execute.ts';

test('the registry knows every surface and which are available', () => {
  assert.deepEqual([...surfaces()].sort(), ['android', 'desktop', 'ios', 'terminal', 'web']);
  assert.equal(driverFor('web').available, true);
  assert.equal(driverFor('terminal').available, true);
  assert.equal(driverFor('desktop').available, true);
  assert.equal(driverFor('ios').available, true);
  // android is implemented and UNPROVEN: no run has driven it, so it is
  // refused however complete its code looks.
  assert.equal(driverFor('android').available, false);
  // Every surface the type allows has a row. A surface in the union and not in
  // the registry is one driverFor answers undefined for, and assertAvailable
  // would refuse it with "unknown surface" rather than with the sentence
  // saying what building it takes.
  for (const surface of surfaces()) {
    assert.ok(driverFor(surface), `no registry row for ${surface}`);
    assert.ok(driverFor(surface).summary.length > 0, `no summary for ${surface}`);
  }
});

test('assertAvailable passes a built surface and refuses a scaffolded one loudly', () => {
  // Built surfaces do not throw.
  assertAvailable('web');
  assertAvailable('terminal');
  assertAvailable('desktop');
  assertAvailable('ios');
  // A surface nobody has driven throws, so a run that targets it fails rather
  // than returning a green verdict that tested nothing.
  for (const surface of ['android'] as Surface[]) {
    assert.throws(() => assertAvailable(surface), (err: unknown) => {
      assert.ok(err instanceof NotImplementedError);
      assert.equal((err as NotImplementedError).surface, surface);
      return true;
    });
  }
});

test('a driver module and the registry make the same claim about being driveable', () => {
  // The registry in driver.ts is what driverFor and assertAvailable read, so a
  // module whose own `available` disagrees with it is a claim nothing
  // enforces: harmless while nothing reads the module, and a surface
  // announcing itself as driven the moment anything does. android shipped in
  // exactly that state, saying true in its module and false in the registry,
  // with no run having ever driven it.
  //
  // Comparing the two is what makes the disagreement impossible rather than
  // unlikely. The modules are named here rather than discovered, because a
  // loop that found no modules would pass while checking nothing.
  const modules: Record<string, SurfaceDriver> = {
    ios: ios.ios,
    android: android.android,
    desktop: desktop.desktop,
  };
  assert.equal(Object.keys(modules).length, 3, 'a module was dropped from this comparison');
  for (const [surface, module] of Object.entries(modules)) {
    assert.equal(
      module.available,
      driverFor(surface as Surface).available,
      `${surface}.ts and the registry in driver.ts disagree about whether it can be driven. ` +
        'The registry is what the engine reads, so this module is the one that lies, and it ' +
        'lies the moment anything reads it.',
    );
    assert.equal(module.surface, surface, `${surface}.ts declares a different surface`);
  }
});

test('the runner README names the same surfaces as built that the registry does', () => {
  // The README is what a contributor or an evaluator reads first, and it once
  // said desktop and iOS were not built long after both had driven real
  // applications. The registry is the source of truth, so the README's
  // Surfaces table is checked against it row by row: every surface exactly
  // once, `built` for an available one and `not built` for the rest.
  const readme = readFileSync(new URL('../README.md', import.meta.url), 'utf8');
  const start = readme.indexOf('\n## Surfaces\n');
  assert.ok(start >= 0, 'runner/README.md has no "## Surfaces" section');
  const rest = readme.slice(start + 1);
  const next = rest.indexOf('\n## ');
  const section = next >= 0 ? rest.slice(0, next) : rest;

  const rows = new Map<string, string>();
  for (const match of section.matchAll(/^\|\s*`([a-z]+)`\s*\|\s*([^|]+?)\s*\|/gm)) {
    const [, surface, status] = match;
    assert.ok(!rows.has(surface!), `runner/README.md lists ${surface} twice`);
    rows.set(surface!, status!);
  }
  // Named rather than derived from the table, so an emptied table fails here
  // instead of passing a loop that compared nothing.
  assert.deepEqual([...rows.keys()].sort(), [...surfaces()].sort(),
    'the Surfaces table in runner/README.md and the registry in driver.ts list different surfaces');
  for (const surface of surfaces()) {
    const want = driverFor(surface).available ? 'built' : 'not built';
    assert.equal(rows.get(surface), want,
      `runner/README.md says ${surface} is "${rows.get(surface)}", and the registry says ${want}`);
  }
});

test('the scaffolded driver throws rather than silently passing', () => {
  // ios.drive() is kept so the scaffolded shape stays uniform, and it refuses
  // rather than returning an empty result: the real entry is iosPlatform()
  // with runMobile(), and anything reaching drive() has taken a path that
  // would otherwise report a green run that drove nothing.
  assert.equal(ios.ios.available, true);
  assert.throws(() => ios.drive(), NotImplementedError);
});

test('runTerminal passes when the output shows what was expected', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'greeting',
      command: execPath,
      args: ['-e', 'process.stdout.write("Welcome aboard\\n")'],
      expect: ['Welcome aboard'],
    }],
  });
  assert.equal(results.length, 1);
  assert.equal(results[0]!.outcome.verdict, 'pass');
  // The program's output line is a step, which is the terminal cast.
  assert.ok(results[0]!.steps.some((s) => s.includes('Welcome aboard')),
    `output line not recorded as a step: ${results[0]!.steps.join(' | ')}`);
});

test('runTerminal fails when the expected words are absent', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'missing',
      command: execPath,
      args: ['-e', 'process.stdout.write("something else\\n");process.exit(1)'],
      expect: ['Welcome aboard'],
    }],
  });
  // The program exited nonzero and did not show what was expected: an
  // application error, which classifies as fail, not as blocked.
  assert.equal(results[0]!.outcome.verdict, 'fail');
});

test('runTerminal types input and reads what the program did with it', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'echo',
      command: execPath,
      args: ['-e', 'process.stdin.on("data",(d)=>{process.stdout.write("got:"+d)})'],
      input: ['hello there'],
      expect: ['hello there'],
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass');
  assert.ok(results[0]!.steps.some((s) => s.startsWith('Type ')),
    'the input was not recorded as a step');
});

test('runTerminal blocks, not fails, when the program cannot start', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'nonesuch',
      command: '/nonexistent/definitely/not/a/program',
      expect: ['anything'],
    }],
  });
  // A program that could not be started is the runner's own failure, not the
  // application's: blocked, never fail.
  assert.equal(results[0]!.outcome.verdict, 'blocked');
});

test('runTerminal streams the agent lifecycle and its cast to a watcher', async () => {
  const c = await collector('af-drv');
  const sink = socketSink(c.path);
  await runTerminal({
    live: sink,
    workflows: [{
      name: 'streamed',
      command: execPath,
      args: ['-e', 'process.stdout.write("line one\\nline two\\n")'],
      expect: ['line two'],
    }],
  });
  await sink.close();
  // Poll until the agent has actually ended, not just until some events
  // arrived: the ended event is the last one and a length threshold could stop
  // the poll before it lands.
  const ended = () => c.lines().some((e) => e.t === 'agent' && (e as { state: string }).state === 'ended');
  const deadline = Date.now() + 2000;
  while (!ended() && Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 10));
  }
  const events = c.lines();
  const states = events.filter((e) => e.t === 'agent').map((e) => (e as { state: string }).state);
  // The pane sees the agent go from connecting to live to ended, and its
  // surface is terminal.
  assert.ok(states.includes('connecting'));
  assert.ok(states.includes('live'));
  assert.ok(states.includes('ended'));
  const terminalAgent = events.find((e) => e.t === 'agent' && (e as { surface: string }).surface === 'terminal');
  assert.ok(terminalAgent, 'the terminal agent did not declare its surface');
  // Its output reached the watcher as steps: the terminal cast.
  const steps = events.filter((e) => e.t === 'step').map((e) => (e as { text: string }).text);
  assert.ok(steps.some((s) => s.includes('line two')), 'the cast did not stream to the watcher');
  c.close();
});

// The pseudo terminal path, driven against programs that genuinely draw.
//
// THE DEFECT THIS WHOLE SECTION EXISTS FOR. The terminal driver was
// implemented, unit tested and unreachable: it read lines through a pipe, and
// a program that takes over the screen will not start without a terminal, so
// the one kind of command line application nobody can test by hand was the one
// kind this could not drive. The tests below assert on the RENDERED SCREEN,
// because that is the claim: not that bytes arrived, but that the grid of
// cells a person would read says what the workflow expected.

const fixture = (name: string) => join(import.meta.dirname, 'fixtures', name);

/** The rendered screens a result recorded, which are the steps that have rows
 *  in them. The report's evidence for a terminal workflow IS the screen. */
function screens(result: WorkflowResult): string[] {
  return result.steps.filter((s) => s.includes('\n'));
}

test('runTerminal drives a full screen program and judges the rendered screen', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'inbox',
      command: execPath,
      args: [fixture('menu-tui.mjs')],
      screen: { rows: 12, cols: 50 },
      // Arrows rather than j and k, because an arrow is an escape sequence and
      // a character is not: this is the half a pipe could never have sent.
      input: ['<down>', '<down>', '<enter>', 'q'],
      expect: ['"Eleven posts are live."'],
    }],
  });
  assert.equal(results.length, 1);
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);

  const drawn = screens(result);
  // The selection MOVED, one row per arrow, which is the whole proof that a
  // keystroke reached the program and that the driver read the screen AFTER
  // the redraw rather than before it. Asserted on the screens themselves
  // rather than on how many were recorded: identical consecutive screens are
  // recorded once, so a count is a claim about the deduplication and not about
  // the program.
  assert.match(drawn[0]!, /> Drafts/);
  assert.ok(drawn.some((s) => /> Scheduled/.test(s)),
    'the first arrow never moved the selection');
  assert.match(drawn.at(-1)!, /> Published/);
  assert.ok(!/> Drafts/.test(drawn.at(-1)!),
    'the row that used to be selected is still selected on the last screen');
  // And the body the program drew for the row that was opened.
  assert.match(drawn.at(-1)!, /Eleven posts are live\./);
});

test('runTerminal records the screen a slow program opens on before it sends a key', {
  // Only ConPTY writes its own setup before the program, which is what made
  // this defect possible. Elsewhere the fixture's invisible bytes are the
  // program's own, so it has answered, and the next test holds that side.
  skip: process.platform === 'win32' ? false : 'only ConPTY writes before the program; the blank screen test covers the rest',
}, async () => {
  // Found on windows-latest, where ConPTY writes its own setup before the
  // program draws. The driver took those bytes for the program's first screen,
  // captured a blank grid, sent the first arrow while node was still starting,
  // and recorded the menu only after the arrow had moved it: the screen the
  // program opened on was never seen.
  const results = await runTerminal({
    workflows: [{
      name: 'inbox, slowly',
      command: execPath,
      args: [fixture('slow-start-tui.mjs')],
      screen: { rows: 12, cols: 50 },
      input: ['<down>', '<down>', '<enter>', 'q'],
      expect: ['"Eleven posts are live."'],
    }],
  });
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
  const drawn = screens(result);
  assert.match(drawn[0]!, /> Drafts/, 'the opening screen was not recorded before the first key');
  assert.ok(drawn.some((s) => /> Scheduled/.test(s)), 'the first arrow never moved the selection');
});

test('runTerminal sends the first key promptly to a program that opens on a blank screen', {
  skip: process.platform === 'win32' ? 'ConPTY speaks first, so a blank opening waits like a silent one there' : false,
}, async () => {
  // A program that takes the screen, clears it and waits for a key has
  // answered. Waiting for it to draw a character it will only draw after the
  // key spent the opening settle's whole ceiling, and a budget shorter than
  // that ran out before the first key was ever sent.
  const results = await runTerminal({
    workflows: [{
      name: 'blank until a key',
      command: execPath,
      args: [fixture('blank-until-key.mjs')],
      screen: { rows: 6, cols: 40 },
      maxMs: 2_000,
      input: ['x'],
      expect: ['"got x"'],
    }],
  });
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
});

test('runTerminal fails when the screen never shows what was expected', async () => {
  // The same run as above with one word changed, so a pass and a fail differ
  // in the expectation and in nothing else. A driver that could not produce
  // this fail would have proved nothing with the pass.
  const results = await runTerminal({
    workflows: [{
      name: 'inbox',
      command: execPath,
      args: [fixture('menu-tui.mjs')],
      screen: { rows: 12, cols: 50 },
      input: ['<down>', '<down>', '<enter>', 'q'],
      expect: ['"Forty posts are live."'],
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'fail', results[0]!.outcome.detail);
  assert.equal(results[0]!.outcome.cause, 'expectation-not-met');
  // THE DETAIL, which said "The screen showed a failure rather than what was
  // expected" over this healthy menu. It names what was missing and ends on
  // the screen the program finished on.
  const detail = results[0]!.outcome.detail;
  assert.ok(detail.startsWith('"Forty posts are live." was not found.'), detail);
  assert.ok(!/showed a failure|shows an error/i.test(detail), `a failure was invented: ${detail}`);
  assert.ok(/No error was showing\. Instead it showed: "Inbox Drafts Scheduled > Published Archived Eleven posts are live\."/.test(detail), detail);
});

test('runTerminal still says failure when the screen genuinely shows one', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'broken-screen',
      command: execPath,
      args: ['-e', 'process.stdout.write("Loading posts\\nSomething went wrong. Try again.\\n")'],
      screen: { rows: 8, cols: 50 },
      expect: ['"Eleven posts are live."'],
    }],
  });
  assert.equal(results[0]!.outcome.cause, 'expectation-not-met', results[0]!.outcome.detail);
  assert.ok(results[0]!.outcome.detail.startsWith(
    'The screen showed a failure rather than what was expected. It says: "Something went wrong."'),
  results[0]!.outcome.detail);
});

test('runTerminal through a pipe names what was missing and invents no failure', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'healthy-output',
      command: execPath,
      args: ['-e', 'process.stdout.write("3 posts published\\n")'],
      expect: ['"4 posts published"'],
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'fail', results[0]!.outcome.detail);
  assert.equal(results[0]!.outcome.cause, 'expectation-not-met');
  const detail = results[0]!.outcome.detail;
  assert.ok(detail.startsWith('"4 posts published" was not found.'), detail);
  assert.ok(!/showed a failure|shows an error/i.test(detail), `a failure was invented: ${detail}`);
  assert.ok(detail.includes('No error was showing. Instead it showed: "3 posts published"'), detail);
});

test('runTerminal through a pipe still says failure when the output shows one', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'broken-output',
      command: execPath,
      args: ['-e', 'process.stdout.write("Unable to connect to the database\\n")'],
      expect: ['"4 posts published"'],
    }],
  });
  assert.equal(results[0]!.outcome.cause, 'expectation-not-met', results[0]!.outcome.detail);
  assert.ok(results[0]!.outcome.detail.startsWith(
    'The output showed a failure rather than what was expected. It says: "Unable to connect to the database"'),
  results[0]!.outcome.detail);
});

test('an arrow reaches a program in the cursor key mode it asked for', async () => {
  // The encoder is told the mode; whether the DRIVER reads the mode the
  // program set is a different claim, and this is the one that can say no. The
  // program sets DECCKM and draws which of the two encodings it received.
  //
  // On Windows the claim is narrower, and the test says so below rather than
  // in its name: there it checks that an up arrow arrived, in either encoding,
  // because the console and not the driver chooses which.
  const results = await runTerminal({
    workflows: [{
      name: 'cursor-mode',
      command: execPath,
      args: [fixture('cursor-mode.mjs')],
      screen: { rows: 8, cols: 40 },
      input: ['<up>', 'q'],
      expect: [process.platform === 'win32' ? '"up"' : '"application up"'],
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  if (process.platform === 'win32') {
    // On Windows the driver hands the console a key EVENT and the console
    // chooses the bytes, so which encoding arrives is the console's answer
    // and not the driver's. Measured on a windows-latest runner: idle it was
    // the application encoding the program asked for in 15 runs of 15, and
    // under twice as many busy processes as cores it was the normal one in 15
    // of 15. What the driver owns is that an up arrow arrived at all.
    assert.ok(!screens(results[0]!).some((s) => s.includes('something else')),
      'something other than an up arrow reached the program');
    return;
  }
  assert.ok(!screens(results[0]!).some((s) => s.includes('normal up')),
    'the driver sent the encoding the program had turned off');
});

test('a terminal that was asked for win32-input-mode is sent arrows as key events', {
  // On Windows ConPTY makes this request itself and consumes the events, so
  // the program never sees them; the test above covers Windows end to end.
  skip: process.platform === 'win32' ? 'ConPTY consumes the request and the events; covered by the cursor key test' : false,
}, async () => {
  // The wiring, everywhere else. A program stands in for ConPTY by making the
  // request on its own output, and draws exactly what reached it. If the
  // driver did not read the protocol from the screen it would send ESC [ A.
  const program = 'process.stdin.setRawMode(true); process.stdout.write("\\u001b[?9001hready\\r\\n"); '
    + 'process.stdin.on("data", (b) => { process.stdout.write("got " + b.toString().split(String.fromCharCode(27)).join("ESC") + "\\r\\n"); });';
  const [result] = await runTerminal({
    workflows: [{
      name: 'win32-input',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 8, cols: 80 },
      input: ['<up>'],
      expect: ['"got ESC[38;72;0;1;256;1_ESC[38;72;0;0;256;1_"'],
      maxMs: 5_000,
    }],
  });
  assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
});

test('a program that draws forever is judged and stopped, not reported blocked', async () => {
  // A full screen program is not supposed to exit. The workflow is over when
  // its keys have been sent and the screen has settled, and calling that an
  // exhausted budget would make every honest pass unreachable.
  const results = await runTerminal({
    workflows: [{
      name: 'stays-open',
      command: execPath,
      args: [fixture('menu-tui.mjs')],
      screen: { rows: 12, cols: 50 },
      input: ['<down>'],
      expect: ['"Inbox"'],
      maxMs: 20_000,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  assert.ok(results[0]!.durationMs < 15_000,
    `the driver waited ${results[0]!.durationMs} ms for a program that was never going to exit`);
});

test('the budget stops a program with keys still to send', async () => {
  const results = await runTerminal({
    workflows: [{
      name: 'too-slow',
      command: execPath,
      // Draws nothing and answers nothing, so every key spends its response
      // window and the budget runs out with keys left.
      args: ['-e', 'process.stdin.resume(); setInterval(() => {}, 1000);'],
      screen: { rows: 8, cols: 40 },
      input: ['a', 'b', 'c', 'd', 'e', 'f'],
      expect: ['"anything at all"'],
      maxMs: 1_200,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'blocked', results[0]!.outcome.detail);
  assert.equal(results[0]!.outcome.cause, 'budget-exhausted');
});

test('without a screen a program is driven through a pipe, so what is typed is not evidence', async () => {
  // THE REASON THERE ARE TWO PATHS. A pseudo terminal echoes what is typed
  // into it. If declaring no screen quietly used one anyway, this expectation
  // would be satisfied by the workflow's own input against a program that
  // printed nothing, which is a check that cannot say no.
  const results = await runTerminal({
    workflows: [{
      name: 'silent',
      command: execPath,
      args: ['-e', 'process.stdin.resume(); process.stdin.on("end", () => process.exit(0));'],
      input: ['Welcome aboard'],
      expect: ['"Welcome aboard"'],
    }],
  });
  // A quoted expectation is present or absent with no third answer, so the
  // absence of the typed string from the program's output is a positive fact
  // rather than a shrug: nothing echoed it.
  assert.equal(results[0]!.outcome.verdict, 'fail', results[0]!.outcome.detail);
  assert.equal(results[0]!.outcome.cause, 'expectation-not-met');
});

/** verbatim wraps text as a quoted expectation. Not JSON.stringify, which
 *  escapes a backslash: a quoted expectation is taken character for character,
 *  so a Windows path written as JSON asked for doubled backslashes the program
 *  never printed. */
function verbatim(text: string): string {
  return `"${text}"`;
}

test('a workflow runs where it says, and the job directory is the default', async () => {
  // Two UNRELATED directories, neither a prefix of the other. An earlier
  // version used the job directory and its own parent, and a verbatim
  // expectation is a substring test, so the parent's path was found inside the
  // child's and the assertion could not tell the two apart: deleting the
  // workflow's own cwd left it green.
  const jobDir = realpathSync(mkdtempSync(join(tmpdir(), 'af-terminal-job-')));
  const ownDir = realpathSync(mkdtempSync(join(tmpdir(), 'af-terminal-own-')));
  const printCwd = ['-e', 'process.stdout.write(process.cwd())'];
  const results = await runTerminal({
    cwd: jobDir,
    workflows: [
      { name: 'job-directory', command: execPath, args: printCwd, expect: [verbatim(jobDir)] },
      { name: 'its-own-directory', command: execPath, args: printCwd, cwd: ownDir, expect: [verbatim(ownDir)] },
    ],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  assert.equal(results[1]!.outcome.verdict, 'pass', results[1]!.outcome.detail);
});

test('a program that will not exit and shows the wrong thing fails rather than blocks', async () => {
  // The distinction that decides whether this feature is worth anything. A
  // full screen program does not exit, so "did not exit" cannot mean "the
  // budget ran out": if it did, every TUI showing the WRONG screen would be
  // excused as blocked, and blocked does not count against the application.
  // The pass above cannot catch that, because a met expectation wins over
  // every other answer before this is reached.
  const results = await runTerminal({
    workflows: [{
      name: 'wrong-screen',
      command: execPath,
      args: [fixture('menu-tui.mjs')],
      screen: { rows: 12, cols: 50 },
      input: ['<down>'],
      expect: ['"Outbox"'],
      maxMs: 20_000,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'fail', results[0]!.outcome.detail);
  assert.equal(results[0]!.outcome.cause, 'expectation-not-met');
});

test('a screen shows the last rows, and the scrollback behind it is still read', async () => {
  // Two claims about a printing program given a screen, and the first is the
  // one an alternate buffer cannot make: on the normal buffer the grid is a
  // WINDOW onto a longer history, so reading from row zero reads the oldest
  // lines and reports a screen the terminal stopped showing long ago.
  const print40 = ['-e', String.raw`for (let i = 1; i <= 40; i++) process.stdout.write("line " + i + "\n")`];
  const results = await runTerminal({
    workflows: [
      { name: 'newest', command: execPath, args: print40, screen: { rows: 10, cols: 40 }, expect: ['"line 40"'] },
      // line 1 scrolled off a ten row screen thirty lines ago, so nothing but
      // the scrollback can answer for it.
      { name: 'oldest', command: execPath, args: print40, screen: { rows: 10, cols: 40 }, expect: ['"line 1"'] },
    ],
  });
  const result = results[0]!;
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
  assert.equal(results[1]!.outcome.verdict, 'pass', results[1]!.outcome.detail);
  const drawn = result.steps.filter((s) => s.includes('\n'));
  const last = drawn.at(-1)!;
  assert.match(last, /line 40/, 'the rendered screen is not showing the newest rows');
  assert.ok(!/line 1\b/.test(last),
    `the rendered screen is showing rows that scrolled away:\n${last}`);
});

test('a burst still being parsed is drawn before the screen is judged', async () => {
  // The forty line version above is the same claim at a size that hides the
  // defect. The driver stops waiting the MOMENT the program exits, and the
  // emulator parses what it was sent in chunks across later ticks, so a
  // program that prints a lot and exits at once is judged with its last
  // redraw still queued. The expectation then fails about output the program
  // certainly wrote, and it fails more often the busier the host is, which is
  // how it reads as a flake rather than as the race it is.
  //
  // Ten thousand lines is past the point where the parse outlives the exit:
  // measured on this driver, the unwaited version missed the last line 18
  // times out of 18 at this size and 8 times out of 10 at two thousand, while
  // forty lines passed every time.
  const lines = 10_000;
  const burst = ['-e', String.raw`for (let i = 1; i <= 10000; i++) process.stdout.write("line " + i + "\n")`];
  const results = await runTerminal({
    workflows: [{
      name: 'burst',
      command: execPath,
      args: burst,
      screen: { rows: 10, cols: 40 },
      expect: [`"line ${lines}"`],
      maxMs: 20_000,
    }],
  });
  // One assertion on purpose. A verdict of pass is reached only through the
  // succeeded cause, so a second assertion about the cause would be a line
  // this defect can never reach: assert.equal stops the test at the first
  // failure, so the extra claim would look alive while measuring nothing.
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
});

test('output still unread when the program exits is read, however slowly the driver reads', {
  skip: process.platform === 'win32' ? 'ConPTY is read through its own agent and has no program side to hold' : false,
}, async (t) => {
  // When the program exits it closes its side of the pseudo terminal, and on
  // Linux output it wrote that the driver had not read yet can go with it.
  // Measured on ubuntu-latest with node-pty alone and a reader spending 5 ms on
  // each chunk: the end of this burst was lost in 122 runs of 150. On CI the
  // burst test above read to "line 9920" and failed a program for output it
  // certainly wrote. The driver is slowed the same way here, synchronously, so
  // nothing else can make up the time.
  const write = Screen.prototype.write;
  const mock = t.mock.method(Screen.prototype, 'write', function (this: Screen, data: string) {
    const until = Date.now() + 5;
    while (Date.now() < until) { /* a reader slower than the writer */ }
    return write.call(this, data);
  });
  try {
    for (let run = 1; run <= 5; run++) {
      const [result] = await runTerminal({
        workflows: [{
          name: 'tail',
          command: execPath,
          args: ['-e', String.raw`for (let i = 1; i <= 10000; i++) process.stdout.write("line " + i + "\n")`],
          screen: { rows: 10, cols: 40 },
          expect: ['"line 10000"'],
          maxMs: 60_000,
        }],
      });
      assert.equal(result!.outcome.verdict, 'pass', `run ${run}: ${result!.outcome.detail}`);
    }
  } finally {
    mock.mock.restore();
  }
});

test('a background process left holding the terminal does not hold the verdict past the program', {
  timeout: 30_000,
  skip: process.platform === 'win32' ? 'ConPTY is read through its own agent and has no program side to hold' : false,
}, async () => {
  // The program starts a process that outlives it and inherits its terminal,
  // so the terminal never reads end of file: something still holds it open.
  // The driver holds the program's side itself until the output has been read,
  // and then it must still let go and fall back to node-pty's own close, or the
  // program's exit is never reported. With `never` declared the driver watches
  // until the exit or the budget, so a lost exit shows as a watch that ran the
  // whole budget and says so.
  const budgetMs = 8_000;
  const program = 'const c = require("node:child_process").spawn(process.execPath, '
    + '["-e", "setTimeout(() => {}, 20000)"], { stdio: "inherit", detached: true }); c.unref(); '
    + 'process.stdout.write("grandchild " + c.pid + "\\ndone\\n");';
  let grandchild: number | undefined;
  try {
    const [result] = await runTerminal({
      workflows: [{
        name: 'grandchild',
        command: execPath,
        args: ['-e', program],
        screen: { rows: 10, cols: 40 },
        expect: ['"done"'],
        never: ['panic'],
        maxMs: budgetMs,
      }],
    });
    const pid = /grandchild (\d+)/.exec(result!.steps.join('\n'));
    if (pid) grandchild = Number(pid[1]);
    assert.ok(grandchild, 'the program never reported its background process, so this tested nothing');
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
    assert.doesNotMatch(result!.outcome.detail, /it was watched/,
      'the exit was never reported, so the driver watched to its budget');
    assert.ok(result!.durationMs < budgetMs - 2_000,
      `the verdict took ${result!.durationMs} ms of an ${budgetMs} ms budget`);
  } finally {
    if (grandchild) {
      try {
        process.kill(grandchild);
      } catch {
        // Already gone.
      }
    }
  }
});

test('a program that exits leaves no timer holding the runner open after its verdict', {
  skip: process.platform === 'win32' ? 'ConPTY is read through its own agent and has no program side to hold' : false,
}, async () => {
  // The fallback that destroys the socket if the terminal never reports its
  // close is for a program that leaves something holding the terminal. For one
  // that simply exits, the close arrives and a timer still pending would keep a
  // short command line run alive a second after its result was ready. Counted
  // as timers rather than inferred from how long the process lingered.
  const timers = () => process.getActiveResourcesInfo().filter((r) => r === 'Timeout').length;
  const before = timers();
  const [result] = await runTerminal({
    workflows: [{
      name: 'exits', command: execPath, args: ['-e', 'process.stdout.write("bye\\n")'],
      screen: { rows: 5, cols: 20 }, expect: ['"bye"'], maxMs: 5_000,
    }],
  });
  assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
  assert.ok(timers() <= before, `timers left pending: ${JSON.stringify(process.getActiveResourcesInfo())}`);
});

test('the first screen recorded as evidence is one the program had finished drawing', async () => {
  // The verdict and the EVIDENCE come from two different reads, and the test
  // above covers only the verdict. A screen is recorded when the driver
  // captures one that CHANGED, so a capture taken while the emulator is still
  // parsing records a grid the program had already moved past, and the report
  // shows its reader a screen that was never the program's last word.
  //
  // This is the assertion that tells the two waits apart. Waiting before the
  // capture is what makes the FIRST recorded screen honest. Waiting before
  // the transcript is read cannot help here, because by then the stale screen
  // has already been recorded and the later honest one is only appended
  // behind it.
  //
  // Say plainly how strong this one is. Dropping the wait before the capture
  // failed it 5 times out of 6, not 6 out of 6, and raising the burst to
  // twenty thousand did not change that ratio. The residual is inherent
  // rather than a matter of sizing: the staleness is observable only when the
  // parse is still outstanding at the first capture, and sometimes it is not.
  // So this gate can say no, and it is not a deterministic one.
  const lines = 10_000;
  const burst = ['-e', String.raw`for (let i = 1; i <= 10000; i++) process.stdout.write("line " + i + "\n")`];
  const results = await runTerminal({
    workflows: [{
      name: 'evidence',
      command: execPath,
      args: burst,
      screen: { rows: 10, cols: 40 },
      expect: [`"line ${lines}"`],
      maxMs: 20_000,
    }],
  });
  const screens = results[0]!.steps.filter((s) => s.includes('\n'));
  assert.ok(screens.length > 0, 'the run recorded no screen at all, so there is no evidence to judge');
  assert.match(screens[0]!, new RegExp(`line ${lines}`),
    `the first screen recorded as evidence was captured mid parse:\n${screens[0]}`);
});

test('a burst that arrives while the driver waits for the exit is still drawn', async () => {
  // The third arrival order, and the one neither test above reaches. A
  // program that answers a key, falls quiet, and only THEN prints and exits
  // leaves the driver waiting on the process rather than on the emulator:
  // the settle is long over, so waiting before the capture cannot help, and
  // the only thing standing between the burst and the verdict is the wait
  // before the transcript is read.
  //
  // WHAT THIS TEST USED TO BE, because the shape is the lesson. It printed
  // twenty thousand lines, and the size was justified in its own comment as a
  // measurement: dropping the wait failed it 6 times out of 6 there and 4 of 6
  // at ten thousand. Both numbers were taken on one machine, and neither is a
  // fact about the driver. The size decides how LONG the burst takes to write,
  // which is a property of the host, so the calibration made the test say two
  // different things on two machines and neither of them was "the property
  // holds". On a loaded machine the burst outlived the driver's fixed grace and
  // the test reported the property FALSE; on an idle one the same twenty
  // thousand lines were written in 297 ms, inside the grace, and the test
  // passed without ever reaching the defect. It was a flake and a vacuous pass
  // wearing one number.
  //
  // WHAT REPLACES IT, AND WHY IT IS PACED RATHER THAN SIZED. The program no
  // longer prints as fast as it can. It prints a little, PAUSES, and repeats,
  // and every number below is derived from a constant the driver exports rather
  // than measured on a host:
  //
  //  * `gapMs` is twice QUIET_MS, so every pause is a silence the driver can
  //    SEE and is nowhere near the silence it is entitled to END on. That is
  //    the whole trick. The driver's wait may not end on it, but its emulator
  //    catches up inside it, so the fixed point that used to be mistaken for a
  //    drain becomes reachable ON PURPOSE instead of only when a loaded machine
  //    happened to deschedule the writer. The condition that made this flaky is
  //    now a scripted step.
  //  * `paces * gapMs` exceeds EXIT_GRACE_MS, so a wait that went back to
  //    ending on a fixed grace expires in the MIDDLE of the burst on any
  //    machine at any load, rather than only on a slow one.
  //  * `pacedLines` is small so the emulator drains inside a gap, and so the
  //    pacing costs bytes nobody has to parse.
  //  * `finalLines` is the one count left, and its job changed. It no longer
  //    has to outlast a grace, which was the host dependent claim. It has to
  //    take longer to PARSE than one turn of the event loop, so that a driver
  //    which read the transcript without draining could not accidentally find
  //    the last line already on the grid. Twenty thousand lines are 228930
  //    bytes and parse in about 1.5 s, against a turn of the loop, which is
  //    four orders of magnitude of room and no calibration at all. It is
  //    bounded ABOVE by the budget, which is where the parse is paid.
  //
  // Both pauses are spent in a busy loop rather than a timer: the ordering is
  // the whole test, and a timer is read only when the child's event loop reaches
  // its timer phase. The expectation is the program's own last line rather than
  // a line number, so the claim is about the END of the burst however it is
  // sized.
  const gapMs = QUIET_MS * 2;
  const paces = 5;
  const pacedLines = 200;
  const finalLines = 20_000;
  // The derivation, asserted rather than trusted. An edit that moves any of
  // these numbers, or either driver constant, out of the relationship the
  // comment above depends on takes this test's power with it, and a test that
  // has quietly lost its power is the thing this file keeps being written to
  // prevent. Both halves are claimed separately: a gap that is invisible and a
  // gap the driver ends on are different ways to lose, and one assert that
  // stopped at the first of them would leave the second unmeasured.
  assert.ok(gapMs > QUIET_MS,
    `a pause of ${gapMs} ms is shorter than the ${QUIET_MS} ms silence the driver can see, so the emulator never catches up inside one`);
  assert.ok(gapMs < EXIT_GRACE_MS,
    `a pause of ${gapMs} ms is a silence the driver is entitled to end on, so this program reads as finished mid burst`);
  assert.ok(paces * gapMs > EXIT_GRACE_MS,
    `a burst paced over ${paces * gapMs} ms does not outlast a reinstated ${EXIT_GRACE_MS} ms grace, so this test cannot catch one`);
  const quiet = String.raw`
const stall = (ms) => { const until = Date.now() + ms; while (Date.now() < until); };
const print = (n, from) => { for (let i = 1; i <= n; i++) process.stdout.write("line " + (from + i) + "\n"); };
process.stdout.write("ready\n");
process.stdin.setRawMode && process.stdin.setRawMode(true);
process.stdin.once("data", () => {
  process.stdout.write("ack\n");
  // Quiet first, so the driver's settle for the key is over before a byte of
  // the burst arrives. That is the arrival order this test exists for.
  stall(${gapMs});
  let printed = 0;
  for (let p = 0; p < ${paces}; p++) {
    print(${pacedLines}, printed);
    printed += ${pacedLines};
    stall(${gapMs});
  }
  print(${finalLines}, printed);
  process.stdout.write("the burst ended\n");
  process.exit(0);
});
`;
  const results = await runTerminal({
    workflows: [{
      name: 'late-burst',
      command: execPath,
      args: ['-e', quiet],
      screen: { rows: 10, cols: 40 },
      input: ['<enter>'],
      expect: ['"the burst ended"'],
      // The ceiling, not an expectation. The driver spends what the pacing and
      // the parse need and no more, which measured out at about 4 s on a loaded
      // 16GB eight core Mac. A budget an order of magnitude past that is what
      // lets the driver report blocked, rather than fail, on a machine that
      // genuinely cannot finish.
      maxMs: 60_000,
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
});

/** NEVER_RETURNED is what this file calls a driver that did not come back.
 *
 *  It exists because "no answer" is not an answer, and a check whose only way
 *  of refusing is to stop finishing has the very defect this lane was opened
 *  for. An emulator drain with no ceiling can NEVER catch a producer faster
 *  than itself: every poll finds the queue longer than it left it. Removing
 *  that ceiling hung a run for four hundred seconds. Bounding the test alone
 *  was not enough, and the measurement is worth keeping: node's own
 *  `{ timeout }` did fire and did name the test, but the abandoned driver still
 *  held the pseudo terminal, so the FILE never finished and the summary read
 *  `pass 0  fail 0  cancelled 2`. A reader scanning counters sees no failure
 *  there at all. Racing the call against a timer is what converts that into a
 *  counted assertion naming the cause. */
const NEVER_RETURNED = 'the driver never returned';

/** Windows, where every pseudo terminal is ConPTY and hands over a rendering
 *  of the screen rather than the program's bytes. */
const onWindows = process.platform === 'win32';

/** withinReach runs a driver call against a timer, so a driver that never comes
 *  back is a failed assertion rather than a run with no verdict in it. The
 *  timer is UNREFERENCED, so a call that returns normally pays nothing for it
 *  and does not hold the event loop open afterwards. */
async function withinReach<T>(work: Promise<T>, ms: number): Promise<T | typeof NEVER_RETURNED> {
  return Promise.race([
    work,
    new Promise<typeof NEVER_RETURNED>((resolve) => {
      setTimeout(() => resolve(NEVER_RETURNED), ms).unref();
    }),
  ]);
}

// Two bounds, and they catch different things. The race below turns a driver
// that never returns into a named assertion. node's own timeout is the backstop
// for a hang anywhere else in the test, and it is longer than the race so the
// assertion is the one that speaks. The run measures about 3 s, so both are an
// order of magnitude of room and neither bounds anything that works.
test('a program still writing when the budget runs out is blocked, not judged', { timeout: 30_000 }, async (t) => {
  // THE DIFFERENCE BETWEEN THE TWO REDS, and the one the test above used to
  // print the wrong one of. "The expectation was not met" is a claim about the
  // program. "I stopped reading before the program stopped writing" is a claim
  // about the run. The driver reported the first when it meant the second, at
  // line 3892 of 20000, and a reader of that check would have gone looking for
  // a bug in a program that was working.
  //
  // The program never exits and never goes silent, so no budget can ever be
  // enough and the verdict is the same on every machine at every load. The
  // budget is small so the test is cheap.
  //
  // HOW FAR BEHIND THE SCREEN WAS is made, not hoped for. This used to rely on
  // a program writing flat out putting the emulator behind on its own, and on
  // Windows it does not have to: ConPTY hands over what its console buffer
  // looks like, frame by frame, rather than every byte the program wrote, and
  // the emulator kept up with all 211487 bytes of it, so the required Windows
  // check failed on a pull request that touched no runner code with the screen
  // reported 0 bytes behind. Nothing was wrong with the driver; the test had
  // assumed a host property. So the first parse goes through at once, which is
  // what puts something on the screen, and the second is held until after the
  // budget, which is what leaves the screen behind by however much the program
  // wrote after the first batch was taken. Both numbers are then real on every
  // host, which is what the assertions below exist to check.
  const held = holdSecondParse(t, 1_500 + 1_000);
  const raced = await withinReach(runTerminal({
    workflows: [{
      name: 'never-stops',
      command: execPath,
      args: ['-e', 'for (;;) process.stdout.write("still going\\n");'],
      screen: { rows: 10, cols: 40 },
      expect: ['"the burst ended"'],
      maxMs: 1_500,
    }],
  }), 20_000);
  held.restore();
  if (raced === NEVER_RETURNED) {
    assert.fail(`${NEVER_RETURNED} for a program that never stops writing, so its emulator drain has no ceiling`);
  }
  assert.ok(held.parses() >= 2, `only ${held.parses()} parse ran, so no backlog was arranged and this checked nothing`);
  const outcome = raced[0]!.outcome;
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.equal(outcome.cause, 'budget-exhausted', outcome.detail);
  // The detail has to name the real cause and MEASURE it. A blocked verdict
  // whose text says nothing about why sends its reader to the same wrong place
  // the failing verdict did.
  assert.match(outcome.detail, /ran out with the program still writing/, outcome.detail);
  const measured = /It had written (\d+) bytes and the 10 by 40 screen was (\d+) of them behind/
    .exec(outcome.detail);
  assert.ok(measured, `the report never said how far behind it stopped: ${outcome.detail}`);
  const [written, behind] = [Number(measured[1]), Number(measured[2])];
  // Both numbers have to be REAL, because a zero in either would satisfy the
  // pattern above while measuring nothing. The first parse put something on
  // the grid and the held second one left everything after it undrawn, so
  // neither end of that is in doubt on any host.
  assert.ok(behind > 0, `the screen was reported fully caught up with a program still writing: ${outcome.detail}`);
  assert.ok(written > behind,
    `${behind} bytes behind out of ${written} written leaves nothing on the screen: ${outcome.detail}`);
  assert.ok(!/was not found/.test(outcome.detail),
    `the report blamed the expectation for a screen it never waited for: ${outcome.detail}`);
});

// THE FOUR ORDERINGS OF A SILENCE, and why a silence alone is not evidence. The
// driver's wait ends when the program has said its last word, and it used to
// accept a silence of EXIT_GRACE_MS as proof of that. The silence is measured on
// DELIVERY, so its clock counts the gap since the DRIVER last read rather than the
// gap since the PROGRAM last wrote, and a program merely DESCHEDULED is silent
// without being finished. Accepting that reported `expectation-not-met`, which
// tells the author their program did not print something, about output nobody had
// waited for.
//
// It was not theoretical. `runner` is a required check and it failed once in 333
// observations, on pull requests that had not touched the runner, always as this
// file's late burst subtest with the screen cut mid line. Induced at one position
// with only the length of the silence varying: 300 ms and 500 ms never failed,
// 700 ms failed 2 runs in 3, 1000 ms failed 3 in 3. The transition sat exactly on
// EXIT_GRACE_MS, which is why raising it would only have moved the flake.
//
// What replaces it is the rule the other surface already follows, at
// workflow.ts's `meetsAll` and model.ts's `judgeAll`: stop the moment the
// expectation is met and keep going otherwise. More output can only ever turn an
// unmet expectation into a met one, because the transcript accumulates. So the
// three tests below are the three ways a silence can arrive that any single break
// can tell apart, and each one names the ordering it covers. They are called
// `silence ordering` because verdict.test.ts and browser.test.ts already own the
// bare `ordering` prefix for the retry orderings, and two unrelated series sharing
// it makes a suite log hard to read. The next three cells are older tests, named
// here so the table is complete rather than repeated: an unmet expectation
// against a program that never exits and never writes again is "a program that will not exit and
// shows the wrong thing fails rather than blocks", which now spends its declared
// budget before it says so, output still arriving at the budget is the subtest
// above, and keys still to send at the budget is "the budget stops a program with
// keys still to send".
//
// ONE ORDERING HAS NO TEST OF ITS OWN, deliberately: a gap SHORTER than the grace,
// with output either side of it. It is the same code path as silence ordering 1
// and no single break reaches it first, because with the screen deciding, the only
// way to cut a transcript early is to accept an unmet silence, which is what that
// test catches. A test for it would look alive while measuring nothing.
const silenceProgram = (before: string, silenceMs: number, after: string) => String.raw`
const stall = (ms) => { const until = Date.now() + ms; while (Date.now() < until); };
` + before + `\nstall(${silenceMs});\n` + after;

test('silence ordering 1: a program silent past the grace and NOT finished is waited for, not judged', async () => {
  // THE CELL THIS LANE WAS OPENED FOR: output, then a silence longer than the
  // grace, then the output the expectation is about, then an exit. The silence is
  // twice EXIT_GRACE_MS, so it cannot stop being a silence the driver would once
  // have ended on however that constant moves, and the expectation appears ONLY
  // after it, so a driver that accepts the silence must get this wrong.
  //
  // The burst before the silence is small on purpose. What made the failure
  // reachable is the emulator catching up INSIDE the silence, which is what lets
  // the driver's own drain reach its fixed point and return; fifty lines catch up
  // in a millisecond, so this needs no load and no timing luck. Measured against
  // the code this replaces, at a thousand lines and a 1000 ms silence: 3 failures
  // in 3.
  const silenceMs = EXIT_GRACE_MS * 2;
  const program = silenceProgram(
    'for (let i = 1; i <= 50; i++) process.stdout.write("line " + i + "\\n");',
    silenceMs,
    'process.stdout.write("the late word\\n"); process.exit(0);',
  );
  const results = await runTerminal({
    workflows: [{
      name: 'silent-then-more',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 10, cols: 40 },
      expect: ['"the late word"'],
      maxMs: 30_000,
    }],
  });
  const outcome = results[0]!.outcome;
  assert.equal(outcome.verdict, 'pass',
    `a silence of ${silenceMs} ms was read as the end of a program that had not finished: ${outcome.detail}`);
});

test('silence ordering 2: a program that EXITS during the silence is judged at once, not at its budget', async () => {
  // A silence with no resume, ended by the exit. The expectation is never met, so
  // the wait cannot end on the screen, and the thing that must end it is the
  // process being gone. The race is the assertion: the budget is 30 s and this
  // has to come back in a fraction of it, which is what says the exit was read as
  // the end rather than waited past. Without that, a driver that simply waited
  // out every budget would pass this test while being unusable.
  const program = silenceProgram(
    'process.stdout.write("only this\\n");',
    EXIT_GRACE_MS * 2,
    'process.exit(0);',
  );
  // The work promise is kept and awaited in a `finally`, which is not tidiness.
  // When the race wins, `withinReach` returns and the DRIVER CARRIES ON: it still
  // holds the pseudo terminal, and this file already paid for learning what that
  // costs, an abandoned driver keeping the event loop alive so the FILE never
  // finishes and the summary reads `pass 0 fail 0 cancelled 2`, which a reader
  // scanning counters sees as no failure at all. Awaiting the work releases the
  // child, and it costs the rest of the budget only on a run that was failing
  // anyway.
  const work = runTerminal({
    workflows: [{
      name: 'quiet-then-exit',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 10, cols: 40 },
      expect: ['"never printed"'],
      maxMs: 30_000,
    }],
  });
  let raced;
  try {
    raced = await withinReach(work, EXIT_GRACE_MS * 16);
  } finally {
    await work;
  }
  if (raced === NEVER_RETURNED) {
    assert.fail(`${NEVER_RETURNED} within ${EXIT_GRACE_MS * 16} ms for a program that exited during the silence, so its exit was not what ended the wait`);
  }
  const outcome = raced[0]!.outcome;
  // fail rather than blocked: the program finished and did not show the words, so
  // this IS a claim about the program and the driver is entitled to make it.
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.equal(outcome.cause, 'expectation-not-met', outcome.detail);
});

test('silence ordering 3: a program whose screen already shows the words is not waited on to its budget', async () => {
  // The latency cell, and the one that keeps the change honest. Waiting longer
  // whenever the expectation is unmet is only defensible because a MET
  // expectation still ends the wait at once: a full screen program that never
  // exits is the common case, and if it paid its whole budget every time this
  // would be a regression dressed as a fix. The race is the assertion again,
  // against a 30 s budget, and a bound derived from the grace rather than chosen:
  // the wait is one grace once the last byte has landed, so eight of them is
  // generous and still an order of magnitude short of the budget.
  const program = 'process.stdout.write("ready to go\\n"); setInterval(() => {}, 1000);';
  // Kept and awaited for the reason given in the test above, and it matters more
  // here: this program is a `setInterval` that can never exit on its own, so an
  // abandoned driver would hold it until the 30 s budget with nothing waiting on
  // either of them.
  const work = runTerminal({
    workflows: [{
      name: 'tui-that-shows-it',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 10, cols: 40 },
      expect: ['"ready to go"'],
      maxMs: 30_000,
    }],
  });
  let raced;
  try {
    raced = await withinReach(work, EXIT_GRACE_MS * 8);
  } finally {
    await work;
  }
  if (raced === NEVER_RETURNED) {
    assert.fail(`${NEVER_RETURNED} within ${EXIT_GRACE_MS * 8} ms for a program already showing what was expected, so a met expectation is now paying the budget`);
  }
  assert.equal(raced[0]!.outcome.verdict, 'pass', raced[0]!.outcome.detail);
});

// WHAT A PROGRAM MUST NEVER SHOW. The residual silence ordering 3 leaves is a
// program that shows the expected words, goes quiet, and THEN contradicts them:
// it is accepted on the earlier screen, deliberately, because an expectation is
// all the author said to look for. `never` is the author saying more, and these
// cells are the orderings it changes. Each is named by what it would catch.

/** keepsRunning is a program that never exits on its own, which is the case
 *  `never` costs the most on and the one its wait has to bound. */
const keepsRunning = ' setInterval(() => {}, 1000);';

test('never 1: a program that contradicts itself after a silence is failed, not passed on the earlier screen', async () => {
  // The residual exactly: the expected words, a silence twice the grace, and
  // then the thing the workflow says must never appear, from a program that is
  // still running. Without `never` this passes on the first screen, and the
  // second cell below holds that, so this one is about what declaring it buys.
  const program = silenceProgram(
    'process.stdout.write("deployed\\n");',
    EXIT_GRACE_MS * 2,
    'process.stdout.write("rollback started\\n");' + keepsRunning,
  );
  const workflow = {
    name: 'contradicts-itself',
    command: execPath,
    args: ['-e', program],
    screen: { rows: 10, cols: 40 },
    expect: ['"deployed"'],
    maxMs: 8_000,
  };
  const [declared] = await runTerminal({ workflows: [{ ...workflow, never: ['rollback started'] }] });
  assert.equal(declared!.outcome.verdict, 'fail', declared!.outcome.detail);
  assert.equal(declared!.outcome.cause, 'expectation-not-met', declared!.outcome.detail);
  assert.match(declared!.outcome.detail, /showed "rollback started", which this workflow says the program must never show/);
  assert.ok(declared!.outcome.reproduction.includes('Must never show: "rollback started"'),
    `the reproduction does not say what must never show: ${declared!.outcome.reproduction.join(' | ')}`);

  // The control: the same program with nothing declared is still accepted on
  // the earlier screen. That is the documented default, and if it ever stopped
  // being true the cost stated in the schema would be paid by every author.
  const [undeclared] = await runTerminal({ workflows: [workflow] });
  assert.equal(undeclared!.outcome.verdict, 'pass', undeclared!.outcome.detail);
});

test('never 2: a forbidden string ends the wait at once, because nothing can take it back', async () => {
  // More output can only ADD a forbidden string, so the first one on screen is
  // final. A driver that kept watching anyway would be correct and would spend
  // a 30 s budget on a program it had already failed; the race is the assertion.
  const program = 'process.stdout.write("deployed\\nrollback started\\n");' + keepsRunning;
  const work = runTerminal({
    workflows: [{
      name: 'fails-fast',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 10, cols: 40 },
      expect: ['"deployed"'],
      never: ['"Rollback  STARTED"'],
      maxMs: 30_000,
    }],
  });
  let raced;
  try {
    raced = await withinReach(work, EXIT_GRACE_MS * 8);
  } finally {
    await work;
  }
  if (raced === NEVER_RETURNED) {
    assert.fail(`${NEVER_RETURNED} within ${EXIT_GRACE_MS * 8} ms for a program already showing what it must never show`);
  }
  // Quoted, a different case and a doubled space: the quoted form's matching.
  assert.equal(raced[0]!.outcome.verdict, 'fail', raced[0]!.outcome.detail);
});

test('never 3: a program that never exits is watched for its whole budget, and the pass says so', async () => {
  // The cost, measured rather than described. With `never` declared a met
  // expectation is not the end, so a program that never exits is watched until
  // its budget is spent, and a pass that came back sooner would be a pass about
  // a window nobody watched.
  const budgetMs = 2_500;
  const [result] = await runTerminal({
    workflows: [{
      name: 'watched',
      command: execPath,
      args: ['-e', 'process.stdout.write("ready\\n");' + keepsRunning],
      screen: { rows: 10, cols: 40 },
      expect: ['"ready"'],
      never: ['panic'],
      maxMs: budgetMs,
    }],
  });
  if (onWindows) {
    // Watched just as long, and then not called a pass: see never 9.
    assert.equal(result!.outcome.verdict, 'blocked', result!.outcome.detail);
    assert.match(result!.outcome.detail, /could not be observed/);
  } else {
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
    assert.match(result!.outcome.detail, new RegExp(`nothing it must never show did in the ${budgetMs} ms it was watched`));
  }
  assert.ok(result!.durationMs >= budgetMs,
    `passed after ${result!.durationMs} ms of a ${budgetMs} ms watch, so it was not watched for its budget`);
});

test('never 4: a watch the budget cut short is blocked, even with every expectation met', async () => {
  // Met wins on its own because a transcript only grows. That argument says
  // nothing about what must never appear, which the keys nobody sent could have
  // produced, so a watch that did not finish says so rather than passing. The
  // program ignores every key, each one costs the driver its response window,
  // and five of them do not fit in the budget.
  const program = 'process.stdin.setRawMode(true); process.stdin.resume(); process.stdout.write("ready\\n");';
  const workflow = {
    name: 'cut-short',
    command: execPath,
    args: ['-e', program],
    screen: { rows: 10, cols: 40 },
    input: ['a', 'b', 'c', 'd', 'e'],
    expect: ['"ready"'],
    maxMs: 2_500,
  };
  const [declared] = await runTerminal({ workflows: [{ ...workflow, never: ['panic'] }] });
  assert.equal(declared!.outcome.verdict, 'blocked', declared!.outcome.detail);
  assert.match(declared!.outcome.detail, /ran out with keys still to send, so whether the program went on to show what it must never show was not seen/);
  // Without `never` the same run is the met-wins pass it has always been.
  const [undeclared] = await runTerminal({ workflows: [workflow] });
  assert.equal(undeclared!.outcome.verdict, 'pass', undeclared!.outcome.detail);
});

test('never 5: through a pipe a forbidden line fails the workflow, and so does one printed before the budget', async () => {
  // The pipe path always waits for the program to close, so the residual never
  // reached it; what `never` adds there is the judgement. Both ways a pipe run
  // ends: the program exiting, and the budget killing one that would not.
  const [exited] = await runTerminal({
    workflows: [{
      name: 'pipe-exited',
      command: execPath,
      args: ['-e', 'console.log("migrated 3 tables"); console.log("warning: 1 row dropped");'],
      expect: ['"migrated 3 tables"'],
      never: ['row dropped'],
    }],
  });
  assert.equal(exited!.outcome.verdict, 'fail', exited!.outcome.detail);
  assert.match(exited!.outcome.detail, /^The output showed "row dropped"/);

  const [killed] = await runTerminal({
    workflows: [{
      name: 'pipe-killed',
      command: execPath,
      args: ['-e', 'console.log("warning: 1 row dropped");' + keepsRunning],
      expect: ['"migrated 3 tables"'],
      never: ['row dropped'],
      maxMs: 1_500,
    }],
  });
  // fail rather than blocked: the budget ran out, and what was printed before it
  // did is still a fact about the program.
  assert.equal(killed!.outcome.verdict, 'fail', killed!.outcome.detail);
  assert.match(killed!.outcome.detail, /^The output showed "row dropped"/);
});

/** PARSE_MS_PER_KB is the rate `slowParse` charges, chosen so a backlog of a
 *  few dozen kilobytes outlives a 1500 ms budget while the largest single batch
 *  the driver hands over, MAX_BATCH, still parses in well under a second. */
const PARSE_MS_PER_KB = 25;

/** slowParse makes the emulator slow ON PURPOSE, so a backlog exists without
 *  depending on CI being slower than this machine.
 *
 *  It charges BY THE CHARACTER and not by the call, and that is the point of
 *  it. A charge per call made these tests about how the pseudo terminal
 *  happened to CHUNK the output: a host that delivered three hundred chunks
 *  built a fifteen second backlog, and one that delivered them in a few
 *  batches built none. Real parsing costs what it parses. `first`, when given,
 *  replaces the charge for the first parse, for a test that needs one parse
 *  held across a deadline whatever its size, and `msPerKb` a slower rate for a
 *  test whose program has to finish writing quickly. */
function slowParse(t: TestContext, first?: number, msPerKb = PARSE_MS_PER_KB) {
  const write = Screen.prototype.write;
  let parses = 0;
  const mock = t.mock.method(Screen.prototype, 'write', async function (this: Screen, data: string) {
    parses += 1;
    const delay = parses === 1 && first !== undefined ? first : (data.length / 1024) * msPerKb;
    await new Promise<void>((resolve) => setTimeout(resolve, delay));
    await write.call(this, data);
  });
  return { restore: () => mock.mock.restore(), parses: () => parses };
}

/** holdSecondParse lets the emulator's first parse through at once and holds
 *  the second for `ms`, so a run has drawn something and is then behind by
 *  everything that arrived after, whatever the host's speed. Parses after the
 *  second are not slowed. */
function holdSecondParse(t: TestContext, ms: number) {
  const write = Screen.prototype.write;
  let parses = 0;
  const mock = t.mock.method(Screen.prototype, 'write', async function (this: Screen, data: string) {
    parses += 1;
    if (parses === 2) await new Promise<void>((resolve) => setTimeout(resolve, ms));
    await write.call(this, data);
  });
  return { restore: () => mock.mock.restore(), parses: () => parses };
}

test('never 6: a forbidden line the screen never got to draw is still read, from the bytes', async (t) => {
  // The emulator can fall behind the program, and the bytes it has not drawn
  // are exactly where a late error would be. `never` reads the bytes as they
  // arrive, so a backlog does not hide one. Made with `slowParse`, so it needs
  // no slow host: the forbidden line is the ten thousandth of twenty thousand,
  // written in one tight loop, so it sits about 120 KB into a backlog that
  // parses at 100 ms a kilobyte, which is twelve seconds, far behind anything
  // the screen can have drawn inside a six second budget.
  //
  // Six and not one and a half, because the budget starts before the program
  // does. A hosted Windows machine took longer than that to start node, the
  // line was never written, and the run was judged on output that did not have
  // it in. The parsing is slowed by as much, so it proves the same thing.
  //
  // A tight loop and not a timer. This was a line a millisecond on
  // setInterval, which is a line every 15.6 ms on Windows, where the timer
  // ticks at that rate: the eight hundredth line was due twelve seconds into a
  // 1500 ms budget, so the program never wrote it, the run passed, and the test
  // reported that `never` could not see what was never there.
  const slow = slowParse(t, undefined, 100);
  const program = 'process.stdout.write("ready\\n"); setTimeout(() => { '
    + 'for (let n = 1; n <= 20000; n++) process.stdout.write(n === 10000 ? "panic: lost rows\\n" : "still going\\n"); '
    + 'setInterval(() => {}, 1000); }, 200);';
  const workflow = {
    name: 'parser-behind',
    command: execPath,
    args: ['-e', program],
    screen: { rows: 10, cols: 40 },
    expect: ['"ready"'],
    maxMs: 6_000,
  };
  try {
    const [declared] = await runTerminal({ workflows: [{ ...workflow, never: ['panic'] }] });
    assert.equal(declared!.outcome.verdict, 'fail', declared!.outcome.detail);
    assert.match(declared!.outcome.detail, /showed "panic"/);
    // Step 0 is the invocation, which carries this program's source.
    assert.ok(!declared!.steps.slice(1).some((step) => step.includes('panic')),
      'the screen drew the forbidden line, so this did not test reading it from the bytes');
    // The control: the same run with nothing declared is the met-wins pass.
    const [undeclared] = await runTerminal({ workflows: [workflow] });
    assert.equal(undeclared!.outcome.verdict, 'pass', undeclared!.outcome.detail);
  } finally {
    slow.restore();
  }
});

test('never 7: a warning drawn and erased inside one redraw is still a warning it showed', async () => {
  // A screen is a snapshot, and this warning is on none of them: the program
  // enters the alternate screen, which keeps no scrollback, draws the warning,
  // clears it and draws "ready", all in one write. Found in review; the
  // snapshots alone passed this program.
  const program = 'process.stdout.write("\\u001b[?1049h\\u001b[Hrollback started\\u001b[2J\\u001b[Hready\\r\\n");'
    + keepsRunning;
  const [result] = await runTerminal({
    workflows: [{
      name: 'erased',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 10, cols: 40 },
      expect: ['"ready"'],
      never: ['rollback started'],
      maxMs: 2_000,
    }],
  });
  // Step 0 is the invocation, which carries this program's source.
  assert.ok(!result!.steps.slice(1).some((step) => step.includes('rollback started')),
    'a screen snapshot caught the warning, so this did not test the erased case');
  assert.equal(result!.outcome.verdict, 'fail', result!.outcome.detail);
});

test('never 8: two screens are not read as one phrase', async () => {
  // The opposite mistake, also found in review. The first screen ends with
  // "rollback" and the next, after a key and a clear, starts with "started".
  // No screen ever showed "rollback started", so a workflow forbidding that
  // phrase must pass; joining the screens with a newline, which matching folds
  // into a space, failed it.
  const program = 'process.stdin.setRawMode(true); process.stdout.write("\\u001b[?1049h\\u001b[Happlied\\r\\nrollback"); '
    + 'process.stdin.once("data", () => process.stdout.write("\\u001b[2J\\u001b[Hstarted\\r\\nall clear\\r\\n"));'
    + keepsRunning;
  const [result] = await runTerminal({
    workflows: [{
      name: 'two-screens',
      command: execPath,
      args: ['-e', program],
      screen: { rows: 10, cols: 40 },
      input: ['x'],
      expect: ['"all clear"'],
      never: ['rollback started'],
      maxMs: 3_000,
    }],
  });
  // On Windows a `never` that saw nothing is blocked, never passed (never 9),
  // so what this test can say there is the half that matters here: the two
  // screens were not read as the forbidden phrase.
  assert.equal(result!.outcome.verdict, onWindows ? 'blocked' : 'pass', result!.outcome.detail);
});

test('never 9: on Windows a never that saw nothing is blocked, and elsewhere asking for its key protocol changes nothing', async () => {
  // Measured on a Windows runner, fifteen trials each: ConPTY hands over the
  // screen as drawn, so a warning overwritten on its own line reached the bytes
  // 0 times in 15. A `never` that saw nothing there has not shown that nothing
  // was shown, and a pass would say it had.
  //
  // The program asks for win32-input-mode, the request ConPTY makes, because
  // that request must NOT be what decides this. A Unix pseudo terminal relays
  // a program's bytes whatever it asks for, so there the same program passes;
  // reading the request as the signal blocked correct Unix workflows, which a
  // review caught.
  const [result] = await runTerminal({
    workflows: [{
      name: 'never-on-this-platform',
      command: execPath,
      args: ['-e', 'process.stdout.write("\\u001b[?9001hready\\r\\n");' + keepsRunning],
      screen: { rows: 10, cols: 40 },
      expect: ['"ready"'],
      never: ['panic'],
      maxMs: 1_500,
    }],
  });
  if (onWindows) {
    assert.equal(result!.outcome.verdict, 'blocked', result!.outcome.detail);
    assert.match(result!.outcome.detail, /could not be observed/);
  } else {
    assert.equal(result!.outcome.verdict, 'pass', result!.outcome.detail);
  }
});

test('asText keeps the text a terminal shows and separates what the cursor moved apart', () => {
  // Colour does not move the cursor, so a phrase with a bold word in it is
  // still one phrase.
  assert.match(asText('Error: \u001b[1mdeploy failed\u001b[0m'), /Error: deploy failed/);
  // A clear, a cursor move and a bare carriage return all move it, so the text
  // on either side is not one phrase.
  for (const between of ['\u001b[2J', '\u001b[5;1H', '\r', '\u001b7']) {
    assert.doesNotMatch(asText(`rollback${between}started`), /rollback ?started/,
      `${JSON.stringify(between)} joined two phrases`);
  }
  // A newline is a line break, as it is on a screen, and CRLF is one newline.
  assert.equal(asText('one\r\ntwo\n'), 'one\ntwo\n');
  // A window title ends at a BEL. Stripping control characters before reading
  // it would let the title swallow everything after it.
  assert.match(asText('\u001b]0;deploy\u0007rollback started'), /rollback started/);
});

test('a queued parse respects the budget and preserves finished output', async (t) => {
  // Exercise the real pty and emulator with `slowParse`, so a backlog exists
  // on purpose rather than because CI is slower than this machine. Exercise
  // each entry into the drain and every way a producer can finish: staying
  // alive quietly, exiting with a parse that fits in the budget, and exiting
  // with a backlog that does not.
  //
  // `exited-over-budget` is the residual the runnerdrain lane left in the code.
  // An exited program's queue is finite, so the driver drained it with no
  // ceiling at all, and a program that exited having written more than the
  // budget could pay to parse held the driver for the whole parse. Here that is
  // six thousand lines, about 72 KB written in ONE write and then an exit,
  // parsed at 200 ms a kilobyte: fourteen seconds of parsing behind a 4000 ms
  // budget, where a bounded drain returns after the budget plus the one batch
  // already in the emulator, at most MAX_BATCH or 3.2 s at this rate. The budget
  // was 1500 ms, and a busy Windows machine needed longer than that to start the
  // program and see it exit.
  //
  // It was three hundred lines on a one millisecond timer, and that was two
  // assumptions about the host. Windows ticks its timer every 15.6 ms, so the
  // program took nearly five seconds to WRITE its lines, was still writing when
  // the budget ran out, and the cell read "still writing" where it asserts an
  // exit. And the parse was charged per call, so once the driver handed the
  // emulator a batch rather than a chunk the backlog vanished and the cell
  // passed in half a second. One write rather than a loop because writing is
  // not free either: ConPTY renders as it goes, and twenty thousand separate
  // writes took longer than the budget there.
  const triggers = ['startup', 'keys-pending', 'after-key', 'quiet', 'exited', 'exited-over-budget'] as const;
  for (const trigger of triggers) {
    await t.test(trigger, { timeout: 15_000 }, async (t) => {
      const budgetMs = trigger === 'exited' || trigger === 'exited-over-budget' ? 4_000 : 1_500;
      // These controls need a pending parse even if the pty coalesces all the
      // finite output into one chunk. `quiet` holds that first parse across
      // the deadline. `exited` holds it for longer than a settle's own ceiling
      // and well inside its budget, which an exited program must be given in
      // full: its complete screen is the drain.
      // `keys-pending` holds its first parse across the deadline as well, and
      // for the same reason as `quiet`: its claim is that the budget ran out
      // with a key unsent, so the startup wait has to be the thing that spends
      // the budget. It used to rely on a program writing every millisecond
      // never going quiet for 120 ms, and on Windows that program writes every
      // 15.6 ms and ConPTY writes its own setup before node has started, so the
      // startup wait could end on that setup, the key went out, and the run
      // ended "still writing" instead: the required check failed with exactly
      // that on a pull request that touched no runner code.
      const slow = slowParse(t, trigger === 'quiet' || trigger === 'keys-pending' ? budgetMs + 500
        : trigger === 'exited' ? 3_200 : undefined,
        trigger === 'exited-over-budget' ? 200 : PARSE_MS_PER_KB);
      const writer = 'setInterval(() => process.stdout.write("still going\\n"), 1);';
      const finite = 'process.stdout.write("still going\\n".repeat(100) + "the burst ended\\n");';
      const longExit = 'process.stdout.write("still going\\n".repeat(6000) + "the burst ended\\n");';
      const command = trigger === 'after-key'
        ? `process.stdin.setRawMode(true); process.stdout.write("ready\\n"); process.stdin.once("data", () => { ${writer} });`
        : trigger === 'quiet' ? `${finite} setInterval(() => {}, 1000);`
        : trigger === 'exited' ? finite
        : trigger === 'exited-over-budget' ? longExit : writer;
      const work = runTerminal({
        workflows: [{
          name: trigger,
          command: execPath,
          args: ['-e', command],
          screen: { rows: 10, cols: 40 },
          input: trigger === 'keys-pending' || trigger === 'after-key' ? ['<enter>'] : [],
          expect: ['"the burst ended"'],
          maxMs: budgetMs,
        }],
      });
      let raced;
      try {
        raced = await withinReach(work, budgetMs === 4_000 ? 10_000 : 5_000);
      } finally {
        // Even a broken drain must release its real child after the assertion
        // timer wins. Removing the delay lets that finite captured tail finish.
        slow.restore();
        await work;
      }
      assert.notEqual(raced, NEVER_RETURNED,
        `${trigger}: the driver waited for the queued parse after its budget expired`);
      if (raced === NEVER_RETURNED) return;
      assert.ok(slow.parses() > 0, `${trigger}: no parse backlog was exercised`);
      const outcome = raced[0]!.outcome;
      if (trigger === 'exited') {
        assert.equal(outcome.verdict, 'pass', outcome.detail);
        assert.match(raced[0]!.steps.at(-1)!, /the burst ended/);
        return;
      }
      assert.equal(outcome.verdict, 'blocked', outcome.detail);
      assert.equal(outcome.cause, 'budget-exhausted', outcome.detail);
      assert.match(outcome.detail, trigger === 'keys-pending' ? /keys still to send/
        : trigger === 'quiet' ? /screen finished drawing/
        : trigger === 'exited-over-budget' ? /exited with code 0, but the budget of 4000 ms ran out before the 10 by 40 screen finished drawing/
        : /program still writing/);
    });
  }
});

test('a finished terminal workflow leaves no handle open behind it', async () => {
  // On Windows node-pty kept its pipes to ConPTY open after the program had
  // gone, killed or exited, so a file of these tests passed every test and
  // never exited: CI killed it at its timeout. Counted as handles rather than
  // inferred from a hang, one workflow that exits and one that is stopped.
  const pipes = () => process.getActiveResourcesInfo().filter((r) => r === 'PipeWrap' || r === 'TTYWrap').length;
  // A test before this one may still be closing its own. Counted too early, one
  // that goes meanwhile reads as a difference, or hides one that was left open.
  let before = pipes();
  for (let same = 0; same < 10; ) {
    await new Promise((r) => setTimeout(r, 100));
    const now = pipes();
    same = now === before ? same + 1 : 0;
    before = now;
  }
  await runTerminal({
    workflows: [
      { name: 'exits', command: execPath, args: ['-e', 'process.stdout.write("bye\\n")'],
        screen: { rows: 5, cols: 20 }, expect: ['"bye"'], maxMs: 5_000 },
      { name: 'stopped', command: execPath, args: ['-e', 'process.stdout.write("ready\\n");' + keepsRunning],
        screen: { rows: 5, cols: 20 }, expect: ['"ready"'], maxMs: 5_000 },
    ],
  });
  // Closing is asynchronous everywhere, so give it the moment it takes.
  for (let i = 0; i < 50 && pipes() > before; i++) await new Promise((r) => setTimeout(r, 100));
  assert.equal(pipes(), before, `still open: ${JSON.stringify(process.getActiveResourcesInfo())}`);
});

test('the job environment reaches the program on both paths', async () => {
  // How a command line tool under test learns where the rehearsal environment
  // is. A variable assembled and sent nowhere is the dead wiring this
  // repository keeps finding in itself.
  const read = ['-e', 'process.stdout.write("base=" + process.env.AF_BASE_URL)'];
  const results = await runTerminal({
    env: { AF_BASE_URL: 'http://127.0.0.1:45999' },
    workflows: [
      {
        name: 'through-a-pipe',
        command: execPath,
        args: read,
        expect: ['"base=http://127.0.0.1:45999"'],
      },
      {
        name: 'on-a-screen',
        command: execPath,
        args: read,
        screen: { rows: 8, cols: 60 },
        expect: ['"base=http://127.0.0.1:45999"'],
      },
    ],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  assert.equal(results[1]!.outcome.verdict, 'pass', results[1]!.outcome.detail);
});

test('a failed terminal workflow carries steps a person can follow', async () => {
  // classify() returns an empty reproduction, and the markdown report SKIPS
  // the "how to see this yourself" block entirely when the list is empty. So
  // a terminal workflow that failed reported a verdict with nothing under it,
  // and the reader of a red check was shown no way to reach it.
  const results = await runTerminal({
    workflows: [{
      name: 'inbox',
      command: execPath,
      args: [fixture('menu-tui.mjs')],
      screen: { rows: 12, cols: 50 },
      input: ['<down>', '<enter>'],
      expect: ['"Forty posts are live."', 'Published'],
    }],
  });
  const outcome = results[0]!.outcome;
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  const how = outcome.reproduction.join('\n');
  assert.match(how, /af up/);
  assert.match(how, /menu-tui\.mjs on a 12 by 50 terminal/,
    `the invocation and the terminal size are missing:\n${how}`);
  assert.match(how, /2\. Press down/);
  assert.match(how, /3\. Press enter/);
  // Each expectation on its own, because each is judged on its own: joined with
  // a space these read as the one sentence `"Forty posts are live." Published`.
  // The quoted one keeps its own quotes rather than gaining escaped ones.
  assert.ok(outcome.reproduction.includes('Expected: "Forty posts are live.", "Published"'),
    `the expectations are not listed one by one:\n${how}`);
  assert.match(how, /Got: /);
  // A grid of cells is a picture rather than an instruction, and the report
  // writes one entry per line where its columns would stop lining up. The
  // screens stay in the steps.
  assert.ok(!outcome.reproduction.some((line) => line.includes('\n')),
    'a rendered screen reached the reproduction, where its columns collapse');
  assert.ok(results[0]!.steps.some((s) => s.includes('> Drafts')),
    'the screens left the steps as well');
});

test('a terminal workflow that passed carries no reproduction', async () => {
  // The same rule the web driver follows: nobody reproduces a pass, and a
  // list of instructions under a green result is noise in every report.
  const results = await runTerminal({
    workflows: [{
      name: 'greeting',
      command: execPath,
      args: ['-e', 'process.stdout.write("Welcome aboard\\n")'],
      expect: ['"Welcome aboard"'],
    }],
  });
  assert.equal(results[0]!.outcome.verdict, 'pass');
  assert.deepEqual(results[0]!.outcome.reproduction, []);
});
