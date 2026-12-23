// The mobile surfaces: the XML scanner, the two platform normalizers, the
// accessibility tree to snapshot adapter, and the refusals.
//
// The fixtures here are REAL page source, captured from an iOS Simulator and
// an Android emulator driving examples/mobile-probe, not hand written XML that
// happens to match what this code expects. That distinction is the whole value
// of the file: two of the assertions below (the placeholder that reads as a
// typed value, and the keyboard that reads as application controls) exist
// because the real tree did something the invented one never would have.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import { join } from 'node:path';
import { parseXml, fromIOS, fromAndroid, AxSourceError } from '../src/drivers/axsource.ts';
import { snapshotFrom, walk, type AxNode } from '../src/drivers/ax.ts';
import { isPlayable, mobileSnapshot, xpathLiteral, runMobile, recordingName, blockedResults, type MobileJob, type MobilePlatform, type Say } from '../src/drivers/mobile.ts';
import { judgeAll, type Workflow } from '../src/workflow.ts';
import { MAX_LINE_CHARS } from '../src/browser.ts';
import { nullSink } from '../src/live.ts';
import { finalJudgement } from '../src/execute.ts';
import { driverFor, surfaces } from '../src/drivers/driver.ts';
import {
  androidPlatform, crashIn, launchArgs, loopbackPort, scrollAreas, shellQuote, sdkRoot, defaultSdkRoot,
} from '../src/drivers/android.ts';
import { iosPlatform, iosTargetFor } from '../src/drivers/ios.ts';
import { WebDriverSession as RealSession, type WebDriverSession } from '../src/drivers/webdriver.ts';
import { readFileSync } from 'node:fs';

// The XML scanner.

test('parseXml reads nesting, attributes and self closing tags', () => {
  const root = parseXml(
    `<?xml version="1.0" encoding="UTF-8"?>
     <hierarchy rotation="0">
       <node class="a"><leaf class="b" text="x"/></node>
     </hierarchy>`,
  );
  assert.equal(root.tag, 'hierarchy');
  assert.equal(root.attrs['rotation'], '0');
  assert.equal(root.children.length, 1);
  assert.equal(root.children[0]!.children[0]!.attrs['text'], 'x');
});

test('parseXml keeps an attribute value containing the characters that end a tag', () => {
  // THE REASON THIS IS A SCANNER AND NOT A REGULAR EXPRESSION. An accessible
  // name is application text: "20/30" and "a > b" are ordinary labels, and a
  // pattern like /<(\w+)([^>]*)\/?>/ truncates the element at the first one.
  //
  // The literal `>` below is the point, and the first version of this test
  // missed it: it wrote `&gt;`, which is escaped, so the value held no
  // character that could have ended the tag early and a broken scanner passed.
  // An unescaped `>` inside an attribute value is perfectly legal XML, so this
  // is a document a real device can send.
  const root = parseXml(`<n a="20/30 > b" b="plain" c="a &gt; b &amp; c"/>`);
  assert.equal(root.attrs['a'], '20/30 > b');
  assert.equal(root.attrs['b'], 'plain');
  assert.equal(root.attrs['c'], 'a > b & c');
});

test('parseXml expands the entities an accessible name really carries', () => {
  const root = parseXml(`<n text="Terms &amp; Conditions" d="&quot;q&quot; &#65;&#x42;"/>`);
  assert.equal(root.attrs['text'], 'Terms & Conditions');
  assert.equal(root.attrs['d'], '"q" AB');
});

test('parseXml refuses source it cannot read rather than returning a partial tree', () => {
  // A parser that silently skips what it did not understand produces a tree
  // missing controls that looks complete, and the run then reports an
  // application offering less than it does.
  //
  // Each case asserts the MESSAGE, not just that something threw. Mutation
  // testing found why: breaking the unclosed-element check left this test
  // green, because "<a>" also reaches the separate "no elements at all" guard
  // and throws from there. Both refusals are correct and only one of them is
  // the one this line is about, so a bare assert.throws could not tell that
  // the check it targets had been deleted.
  assert.throws(() => parseXml('<a><b></a>'), /does not match/);
  assert.throws(() => parseXml('<a>'), /still open/);
  assert.throws(() => parseXml('nothing here'), /no elements at all/);
  for (const bad of ['<a><b></a>', '<a>', 'nothing here']) {
    assert.throws(() => parseXml(bad), AxSourceError);
  }
});

// iOS, against a captured simulator tree.

/** Captured from the iOS Simulator (iPhone 17 Pro, iOS 26.5) driving
 *  examples/mobile-probe, with the keyboard up. Trimmed in breadth, not
 *  changed in shape. */
const IOS_SOURCE = `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
  <XCUIElementTypeApplication type="XCUIElementTypeApplication" name="Probe" label="Probe" enabled="true" x="0" y="0" width="402" height="874" index="0">
    <XCUIElementTypeWindow type="XCUIElementTypeWindow" enabled="true" x="0" y="0" width="402" height="874" index="0">
      <XCUIElementTypeOther type="XCUIElementTypeOther" enabled="true" x="0" y="0" width="402" height="874" index="0">
        <XCUIElementTypeTextField type="XCUIElementTypeTextField" value="Email" name="Email" label="" enabled="true" x="16" y="420" width="370" height="22" index="0" placeholderValue="Email"/>
        <XCUIElementTypeButton type="XCUIElementTypeButton" name="Sign In" label="Sign In" enabled="true" x="175" y="462" width="52" height="21" index="1"/>
        <XCUIElementTypeStaticText type="XCUIElementTypeStaticText" value="Welcome back" name="Welcome back" label="Welcome back" enabled="true" x="16" y="500" width="120" height="20" index="2"/>
      </XCUIElementTypeOther>
    </XCUIElementTypeWindow>
    <XCUIElementTypeWindow type="XCUIElementTypeWindow" enabled="true" x="0" y="583" width="402" height="291" index="1">
      <XCUIElementTypeOther type="XCUIElementTypeOther" name="inputView" enabled="true" x="0" y="583" width="402" height="233" index="0">
        <XCUIElementTypeKeyboard type="XCUIElementTypeKeyboard" enabled="true" x="0" y="583" width="402" height="233" index="0">
          <XCUIElementTypeKey type="XCUIElementTypeKey" name="q" label="q" enabled="true" x="4" y="590" width="40" height="54" index="1"/>
          <XCUIElementTypeButton type="XCUIElementTypeButton" name="shift" label="shift" enabled="true" x="4" y="698" width="52" height="54" index="24"/>
          <XCUIElementTypeButton type="XCUIElementTypeButton" name="Return" label="return" enabled="true" x="300" y="752" width="100" height="54" index="36"/>
        </XCUIElementTypeKeyboard>
        <XCUIElementTypeButton type="XCUIElementTypeButton" name="Emoji" label="Emoji" enabled="true" x="8" y="805" width="69" height="42" index="1"/>
        <XCUIElementTypeButton type="XCUIElementTypeButton" name="dictation" label="Dictate" enabled="true" x="325" y="805" width="69" height="42" index="2"/>
      </XCUIElementTypeOther>
    </XCUIElementTypeWindow>
  </XCUIElementTypeApplication>
</AppiumAUT>`;

const iosSnapshot = () => snapshotFrom(fromIOS(IOS_SOURCE), { url: 'ios://probe', title: 'Probe' });

test('an empty iOS text field reads as empty even though it reports its placeholder as its value', () => {
  // THE ONE THAT WOULD HAVE SHIPPED. XCUITest answers value="Email" for a
  // field nobody has typed in, because the placeholder IS the value until
  // something replaces it. Read literally, the field is already answered, the
  // planner never fills it, and the run reports the application rejecting a
  // form the agent submitted empty.
  const snapshot = iosSnapshot();
  const email = snapshot.fields.find((f) => f.name === 'Email');
  assert.ok(email, `no Email field in ${JSON.stringify(snapshot.fields)}`);
  assert.equal(email.filled, false);
  // 'textbox' is ax.ts's vocabulary: it folds every text entry role, including
  // a secure field and a search field, into one type the planner understands.
  assert.equal(email.type, 'textbox');
});

test('a typed iOS text field reads as filled', () => {
  // The other direction, so the rule above cannot pass by always saying empty.
  const typed = IOS_SOURCE.replace('value="Email" name="Email"', 'value="ada@example.test" name="Email"');
  const snapshot = snapshotFrom(fromIOS(typed), { url: 'ios://probe', title: 'Probe' });
  assert.equal(snapshot.fields.find((f) => f.name === 'Email')?.filled, true);
});

test('the iOS software keyboard is not reported as application controls', () => {
  const snapshot = iosSnapshot();
  assert.deepEqual(snapshot.controls, ['Sign In']);
  for (const key of ['shift', 'Return', 'q', 'Emoji', 'Dictate']) {
    assert.ok(!snapshot.controls.includes(key), `${key} leaked into the controls`);
  }
});

test('iOS static text reaches the snapshot text so an expectation can be judged against it', () => {
  assert.match(iosSnapshot().text, /Welcome back/);
});

// Android.

/** A small tree written by hand, for the cases the probe has no control for. The
 *  trees under fixtures/android are the ones an API 36 emulator returned. */
const ANDROID_SOURCE = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <android.widget.FrameLayout index="0" package="dev.antifailure.probe" class="android.widget.FrameLayout" text="" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focused="false">
    <android.widget.LinearLayout index="0" class="android.widget.LinearLayout" text="" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focused="false">
      <android.widget.EditText index="0" class="android.widget.EditText" text="" content-desc="Email" checkable="false" checked="false" clickable="true" enabled="true" focused="false" password="false"/>
      <android.widget.Button index="1" class="android.widget.Button" text="Sign In" content-desc="Sign In" checkable="false" checked="false" clickable="true" enabled="true" focused="false"/>
      <android.widget.Button index="2" class="android.widget.Button" text="Delete Account" content-desc="Delete Account" checkable="false" checked="false" clickable="true" enabled="true" focused="false"/>
      <android.widget.TextView index="3" class="android.widget.TextView" text="Welcome back" content-desc="Welcome back" checkable="false" checked="false" clickable="false" enabled="true" focused="false"/>
      <android.widget.CheckBox index="4" class="androidx.appcompat.widget.AppCompatCheckBox" text="Remember me" content-desc="Remember me" checkable="true" checked="false" clickable="true" enabled="true" focused="false"/>
      <android.widget.EditText index="5" class="androidx.appcompat.widget.AppCompatEditText" text="" content-desc="Notes" checkable="false" checked="false" clickable="false" enabled="true" focused="false" password="false"/>
    </android.widget.LinearLayout>
  </android.widget.FrameLayout>
</hierarchy>`;

const androidSnapshot = () =>
  snapshotFrom(fromAndroid(ANDROID_SOURCE), { url: 'android://probe', title: 'probe' });

// An unmet expectation on a phone is not an error unless the phone showed one.
//
// On 2026-09-21 an iOS workflow with a deliberately impossible expectation,
// in front of a journal showing every entry it should, was explained as "The
// page shows an error rather than what was expected." Both platforms reach a
// verdict through finalJudgement, and these drive it from each platform's own
// tree, so the text judged is exactly the text a device run would judge.

const impossible = { name: 'w', description: 'd', expect: ['"An entry that was never written"'] };
const STUCK_HERE = 'Nothing on this page moves the workflow forward.';

for (const [platform, source, snap, replace] of [
  ['iOS', IOS_SOURCE, (xml: string) => snapshotFrom(fromIOS(xml), { url: 'ios://probe', title: 'Probe' }),
    (xml: string) => xml.replaceAll('Welcome back', 'Something went wrong')],
  ['Android', ANDROID_SOURCE,
    (xml: string) => snapshotFrom(fromAndroid(xml), { url: 'android://probe', title: 'probe' }),
    (xml: string) => xml.replaceAll('Welcome back', 'Something went wrong')],
] as const) {
  test(`an ${platform} screen that is healthy and lacks the expectation is not reported as an error`, () => {
    const result = finalJudgement(impossible, snap(source), STUCK_HERE, []);
    assert.equal(result.cause, 'expectation-not-met', 'the verdict must not change');
    assert.ok(result.detail.startsWith('"An entry that was never written" was not found.'), result.detail);
    assert.ok(!/shows an error|showed a failure/i.test(result.detail),
      `the detail claims an error on a healthy screen: ${result.detail}`);
    assert.ok(/No error was showing\. Instead it showed: "[^"]*Welcome back/.test(result.detail),
      `the detail does not say what the screen showed: ${result.detail}`);
  });

  test(`an ${platform} screen genuinely showing an error still says so`, () => {
    const result = finalJudgement(impossible, snap(replace(source)), STUCK_HERE, []);
    assert.equal(result.cause, 'expectation-not-met');
    assert.ok(result.detail.includes(
      'The page shows an error rather than what was expected. It says: "Something went wrong"'), result.detail);
  });
}

test('an Android field takes its name from the content description and its value from the text', () => {
  // Collapsing the two is the trap: a content description is the LABEL and
  // the text is what is typed, so reading the name out of `text` would make an
  // empty field look answered by its own label.
  const snapshot = androidSnapshot();
  const email = snapshot.fields.find((f) => f.name === 'Email');
  assert.ok(email, `no Email field in ${JSON.stringify(snapshot.fields)}`);
  assert.equal(email.filled, false);

  const typed = ANDROID_SOURCE.replace('text="" content-desc="Email"', 'text="ada@example.test" content-desc="Email"');
  const after = snapshotFrom(fromAndroid(typed), { url: 'android://probe', title: 'probe' });
  assert.equal(after.fields.find((f) => f.name === 'Email')?.filled, true);
});

test('an Android checkbox is answered by being checked, never by having a value', () => {
  const snapshot = androidSnapshot();
  const box = snapshot.fields.find((f) => f.name === 'Remember me');
  assert.ok(box, 'the checkbox is not a field');
  assert.equal(box.type, 'checkbox');
  assert.equal(box.filled, false, 'an unticked checkbox read as answered');

  const ticked = ANDROID_SOURCE.replace(
    'content-desc="Remember me" checkable="true" checked="false"',
    'content-desc="Remember me" checkable="true" checked="true"');
  const after = snapshotFrom(fromAndroid(ticked), { url: 'android://probe', title: 'probe' });
  assert.equal(after.fields.find((f) => f.name === 'Remember me')?.filled, true);
});

test('an Android class is matched by its suffix so a library subclass is still recognised', () => {
  // androidx.appcompat.widget.AppCompatEditText is what a real application
  // ships. A whole name match sends every real control to `other`.
  //
  // Asserted on the EditText rather than on the checkbox, which is where this
  // started. Mutation testing found that replacing the suffix match with an
  // exact one left the checkbox assertion green: a checkbox also reaches its
  // role through the `checkable` fallback, so suffix matching was never what
  // decided it. This field is neither checkable nor clickable, so the suffix
  // is the only thing that can classify it and the assertion is about the line
  // it claims to be about.
  const snapshot = androidSnapshot();
  assert.equal(snapshot.fields.find((f) => f.name === 'Notes')?.type, 'textbox');
  assert.equal(snapshot.fields.find((f) => f.name === 'Remember me')?.type, 'checkbox');
});

test('a clickable Android TextView is a button, because that is what it is to a person', () => {
  const asButton = ANDROID_SOURCE.replace(
    'class="android.widget.TextView" text="Welcome back" content-desc="Welcome back" checkable="false" checked="false" clickable="false"',
    'class="android.widget.TextView" text="Tap here" content-desc="Tap here" checkable="false" checked="false" clickable="true"');
  const snapshot = snapshotFrom(fromAndroid(asButton), { url: 'android://probe', title: 'probe' });
  assert.ok(snapshot.controls.includes('Tap here'),
    `a clickable TextView was not offered as a control: ${snapshot.controls.join(', ')}`);
});

// The tree to snapshot adapter.

const node = (over: Partial<AxNode>): AxNode =>
  ({ role: 'other', name: '', enabled: true, children: [], ...over });

test('an interactive element with no accessible name is counted, never dropped', () => {
  // The count is the only evidence a report carries that the application
  // offers something neither an agent nor a screen reader can reach.
  const snapshot = snapshotFrom(node({
    role: 'container',
    children: [
      node({ role: 'button', name: '' }),
      node({ role: 'textfield', name: '' }),
      node({ role: 'container', name: '' }),
    ],
  }), { url: 'x', title: 'y' });
  assert.equal(snapshot.unnamed, 2, 'structure was counted as unreachable, or a control was dropped');
  assert.equal(snapshot.controls.length, 0);
});

test('a disabled control is neither a field to fill nor a control to press', () => {
  const snapshot = snapshotFrom(node({
    role: 'container',
    children: [
      node({ role: 'button', name: 'Send', enabled: false }),
      node({ role: 'button', name: 'Save', enabled: true }),
    ],
  }), { url: 'x', title: 'y' });
  assert.deepEqual(snapshot.controls, ['Save']);
  // It is still readable, so its words still reach the text a person reads.
  assert.match(snapshot.text, /Send/);
});

test('a native snapshot offers no submit controls, because a native screen has no form', () => {
  // Guessing which button submits would put a guess where the browser has a
  // fact. The planner already handles an empty submits list by falling
  // through to the words it knows.
  assert.deepEqual(iosSnapshot().submits, []);
  assert.deepEqual(androidSnapshot().submits, []);
});

test('a duplicated control name is offered once', () => {
  const snapshot = snapshotFrom(node({
    role: 'container',
    children: [node({ role: 'button', name: 'Delete' }), node({ role: 'button', name: 'Delete' })],
  }), { url: 'x', title: 'y' });
  assert.deepEqual(snapshot.controls, ['Delete']);
});

// XPath quoting.

test('xpathLiteral quotes a name carrying either kind of quote', () => {
  // XPath 1.0 has no escape inside a string literal, and "Don't save" is an
  // ordinary button label. The naive version builds a malformed expression
  // and the server answers with a syntax error that reads like the app
  // missing the control.
  assert.equal(xpathLiteral('Sign In'), `'Sign In'`);
  assert.equal(xpathLiteral("Don't save"), `"Don't save"`);
  assert.match(xpathLiteral(`it's "quoted"`), /^concat\(/);
});

// The screen recording.

/** A minimal box sequence, the shape a QuickTime or MP4 file really has. */
function boxes(...specs: readonly (readonly [string, Buffer])[]): Buffer {
  return Buffer.concat(specs.map(([type, body]) => {
    const head = Buffer.alloc(8);
    head.writeUInt32BE(8 + body.length, 0);
    head.write(type, 4, 'latin1');
    return Buffer.concat([head, body]);
  }));
}

test('two workflows never share a recording file', () => {
  // Both recorders overwrite an existing file, so two workflows written to
  // one name left the first result pointing at the second one's video.
  const names = ['Sign in', 'Sign-in', 'sign in', '登录', 'Регистрация', '注册', 'Sign in!'];
  const files = names.map(recordingName);
  assert.equal(new Set(files).size, names.length, files.join(', '));
  for (const file of files) {
    assert.match(file, /^[a-zA-Z0-9._-]+$/, `${file} is not a plain filename`);
  }
  // The same workflow is written to the same file every run, and the name a
  // person would look for is still the readable part of it.
  assert.equal(recordingName('Sign in'), recordingName('Sign in'));
  assert.match(recordingName('Sign in'), /^Sign-in-[0-9a-f]{8}$/);
  assert.match(recordingName('登录'), /^workflow-[0-9a-f]{8}$/);
});

test('a recording is playable only when it actually carries its index', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'af-mob-'));

  const good = join(dir, 'good.mov');
  writeFileSync(good, boxes(['ftyp', Buffer.alloc(12)], ['moov', Buffer.alloc(64)], ['mdat', Buffer.alloc(128)]));
  assert.equal(await isPlayable(good), true);

  // What an interrupted recording leaves: samples, and nothing saying where
  // anything is. The file has a plausible name and a plausible size and no
  // player will open it.
  const truncated = join(dir, 'truncated.mov');
  writeFileSync(truncated, boxes(['ftyp', Buffer.alloc(12)], ['mdat', Buffer.alloc(4096)]));
  assert.equal(await isPlayable(truncated), false);

  // THE FALSIFICATION ARM. Compressed video contains the four bytes "moov" by
  // chance, so a substring search over the file answers yes about a file that
  // cannot be played. Walking the box lengths is what makes the check real,
  // and this fixture is the one that tells the two implementations apart.
  const decoy = join(dir, 'decoy.mov');
  writeFileSync(decoy, boxes(['ftyp', Buffer.alloc(12)], ['mdat', Buffer.from('....moov....padding')]));
  assert.equal(await isPlayable(decoy), false,
    'a "moov" appearing inside sample data was mistaken for the index');

  assert.equal(await isPlayable(join(dir, 'absent.mov')), false);
});

// The registry and the refusals.

test('both phone surfaces are available, because both have driven a real application', () => {
  assert.deepEqual([...surfaces()].sort(), ['android', 'desktop', 'ios', 'terminal', 'web']);
  assert.equal(driverFor('ios').available, true);
  assert.equal(driverFor('android').available, true);
});

test('a mobile run with no Appium server is blocked, never failed', async () => {
  // The distinction the whole report rests on. Our own tooling being absent
  // is not evidence about the application, and reporting it as a failing
  // workflow is how a green suite starts meaning nothing.
  const results = await runMobile({
    platform: androidPlatform({ serial: 'nonesuch', appPackage: 'dev.antifailure.probe' }),
    // Port 1 is privileged and nothing listens there.
    serverURL: 'http://127.0.0.1:1',
    artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
    workflows: [{ name: 'anything', description: 'anything at all', expect: ['something'] }],
  });
  assert.equal(results.length, 1);
  assert.equal(results[0]!.outcome.verdict, 'blocked');
  assert.match(results[0]!.outcome.detail, /Appium/);
});

test('a mobile run with nothing to drive is refused, never reported as passing', async () => {
  // THE SILENT GREEN. main.ts sends a non web surface through assertAvailable,
  // which throws while a driver is scaffolded. The moment `available` becomes
  // true that throw stops, and without this refusal the run falls through with
  // `results` still empty: zero passed, zero failed, EXIT CODE ZERO, from a
  // run that drove nothing. A loud "not built" is true; a silent green is not.
  await assert.rejects(
    () => runMobile({
      platform: androidPlatform({ serial: 'nonesuch', appPackage: 'dev.antifailure.probe' }),
      serverURL: 'http://127.0.0.1:1',
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      workflows: [],
    }),
    /nothing to judge|no workflows to drive/,
  );
});

test('an iOS switch is a field the planner will CHOOSE, never one it types into', () => {
  // The defect this catches is silent and costs a whole workflow. ax.ts names
  // a field by its normalized role, so a toggle arrives as type "switch", and
  // workflow.ts decides chosen-versus-typed from CHOSEN_TYPES, which is
  // exactly {checkbox, radio}. A switch therefore reads as something to TYPE
  // INTO: the planner emits `fill`, the driver tries to send keys to a toggle,
  // and the workflow blocks in front of a control a person would have tapped.
  // UIKit spells the ordinary on/off control XCUIElementTypeSwitch, so this is
  // the common case on a phone rather than an exotic one.
  const source = `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
  <XCUIElementTypeApplication type="XCUIElementTypeApplication" name="Probe" label="Probe" enabled="true">
    <XCUIElementTypeSwitch type="XCUIElementTypeSwitch" name="Notify me" label="Notify me" value="0" enabled="true"/>
  </XCUIElementTypeApplication>
</AppiumAUT>`;
  const snapshot = snapshotFrom(fromIOS(source), { url: 'ios://probe', title: 'Probe' });
  const toggle = snapshot.fields.find((f) => f.name === 'Notify me');
  assert.ok(toggle, `the switch is not a field at all: ${JSON.stringify(snapshot.fields)}`);
  assert.equal(toggle.type, 'checkbox',
    'a switch reached the planner as something to type into rather than to choose');
  // And its answered state comes from `checked`, never from the "0" in value.
  assert.equal(toggle.filled, false);

  const on = source.replace('value="0"', 'value="1"');
  const after = snapshotFrom(fromIOS(on), { url: 'ios://probe', title: 'Probe' });
  assert.equal(after.fields.find((f) => f.name === 'Notify me')?.filled, true);
});

test('a workflow cannot satisfy its own expectation with what it typed', () => {
  // THE ECHO TRAP, and it judged `met` before the fix. A text field's value is
  // what the agent typed a moment ago, so letting it into the string
  // expectations are judged against lets a workflow prove itself: type
  // "Payment accepted" into a notes field and an expectation of "Payment
  // accepted" is satisfied by a screen on which the application rendered
  // nothing of the sort. It is the accessibility tree's version of a pseudo
  // terminal echoing its input, and a browser already excludes it: innerText
  // carries a button's label and not an input's value.
  const source = `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
  <XCUIElementTypeApplication type="XCUIElementTypeApplication" name="Probe" label="Probe" enabled="true">
    <XCUIElementTypeTextField type="XCUIElementTypeTextField" name="Notes" label="" value="Payment accepted" enabled="true" placeholderValue="Notes"/>
    <XCUIElementTypeButton type="XCUIElementTypeButton" name="Save" label="Save" enabled="true"/>
  </XCUIElementTypeApplication>
</AppiumAUT>`;
  const snapshot = snapshotFrom(fromIOS(source), { url: 'ios://probe', title: 'Probe' });
  assert.doesNotMatch(snapshot.text, /Payment accepted/,
    'what the agent typed reached the text its expectations are judged against');
  assert.equal(judgeAll(['Payment accepted'], snapshot.text), 'unclear');
  // The field's LABEL is still there, the way a browser keeps a label in
  // innerText, and so is the button.
  assert.match(snapshot.text, /Notes/);
  assert.match(snapshot.text, /Save/);
});

test('a long mobile label is reachable, and is counted rather than vanishing when it is not', () => {
  // A VoiceOver label is a sentence on purpose, because it is read aloud. The
  // browser's 60 character cap is right for a page and wrong for a phone:
  // measured on a real tree, a 65 character button produced controls 0 AND
  // unnamed 0, so a reachable control disappeared and the snapshot reported
  // nothing wrong. A silent drop is the one outcome nobody can notice.
  const label = 'Add this item to your basket and continue shopping for more items';
  assert.ok(label.length > 60, 'the fixture stopped being longer than the default cap');
  const source = `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
  <XCUIElementTypeApplication type="XCUIElementTypeApplication" name="Probe" label="Probe" enabled="true">
    <XCUIElementTypeButton type="XCUIElementTypeButton" name="${label}" label="${label}" enabled="true"/>
  </XCUIElementTypeApplication>
</AppiumAUT>`;
  const tree = fromIOS(source);

  // Through the DRIVER's own snapshot call, not through snapshotFrom with a
  // cap this test chose. That distinction is the whole point: reaching past
  // the wiring proves the adapter can do it and says nothing about whether the
  // mobile surface actually asks for it, and mutation testing showed exactly
  // that, by changing the driver's cap back to the browser's 60 without a
  // single test noticing.
  const mobile = mobileSnapshot(tree, { url: 'ios://probe', title: 'Probe' });
  assert.deepEqual(mobile.controls, [label]);
  assert.equal(mobile.unnamed, 0);

  // Past whatever cap is in force it is UNREACHABLE, which is a finding, so it
  // is counted rather than dropped.
  const capped = snapshotFrom(tree, { url: 'ios://probe', title: 'Probe' }, { maxNameLength: 10 });
  assert.deepEqual(capped.controls, []);
  assert.equal(capped.unnamed, 1, 'an over long label vanished without being counted');
});


// The address, for a phone client of a service. Without it an app driven under
// a rehearsal can only reach its own configured backend, which is either
// nothing or production: the hazard the terminal and desktop drivers carry
// AF_BASE_URL for. What is tested is the one place the app is LAUNCHED, which
// is restart, because restart runs before every workflow and an address set
// anywhere else would be discarded by it each time.
function recordingSession(): { session: WebDriverSession; calls: [string, unknown[]][] } {
  const calls: [string, unknown[]][] = [];
  const session = { execute: async (m: string, a: unknown[]) => { calls.push([m, a]); return null; } };
  return { session: session as unknown as WebDriverSession, calls };
}

test('an iOS app is relaunched with the environment address before every workflow', async () => {
  const { session, calls } = recordingSession();
  await iosPlatform(iosTargetFor('UDID', { id: 'com.example.ledger' }, 'http://127.0.0.1:39000')).restart(session);
  assert.deepEqual(calls.map((c) => c[0]), ['mobile: terminateApp', 'mobile: launchApp']);
  assert.deepEqual(calls[1]![1], [{ bundleId: 'com.example.ledger', environment: { AF_BASE_URL: 'http://127.0.0.1:39000' } }]);
});

test('an iOS app with no environment behind the run is activated exactly as before', async () => {
  const { session, calls } = recordingSession();
  await iosPlatform(iosTargetFor('UDID', { id: 'com.example.ledger' })).restart(session);
  assert.deepEqual(calls.map((c) => c[0]), ['mobile: terminateApp', 'mobile: activateApp']);
});

test('the iOS target carries the run address and the installed app', () => {
  const t = iosTargetFor('UDID', { id: 'com.example.ledger', app: '/builds/Ledger.app' }, 'http://127.0.0.1:39000');
  assert.equal(t.bundleId, 'com.example.ledger');
  assert.equal(t.app, '/builds/Ledger.app');
  assert.deepEqual(t.environment, { AF_BASE_URL: 'http://127.0.0.1:39000' });
  assert.equal(iosTargetFor('UDID', { id: 'x' }).environment, undefined);
});

// The call in main.ts is asserted on its source, because the path it sits on
// boots a real simulator and no unit test can reach it. The behavioural proof
// of that hop is `af test` against a real simulator.
test('main.ts hands the phone run its address', () => {
  const src = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  assert.ok(src.includes('mobilePlatformFor(surface, doc.mobile, doc.base_url)'),
    'main.ts no longer passes the run address to the phone platform');
  assert.ok(src.includes('iosTargetFor(udid, doc, baseURL)'),
    'main.ts no longer builds the iOS target with the run address');
});

// Loading, on a phone. The desktop loop judged an Electron client on its
// loading screen; this loop had the same shape, and an iOS run passed only
// because the app happened to finish loading before the first read of the
// tree. These drive the SHIPPED runMobile against an Appium stand in that
// answers the source endpoint from a script, so what is tested is the loop
// and not a copy of it. See runner/src/drivers/settle.ts.

/** An iOS tree with one static text per line, the shape the probe app's
 *  journal screen reads as. */
function iosScreen(...lines: string[]): string {
  const texts = lines.map((line, i) =>
    `<XCUIElementTypeStaticText type="XCUIElementTypeStaticText" value="${line}" name="${line}" label="${line}" enabled="true" x="16" y="${100 + i * 24}" width="300" height="20" index="${i}"/>`);
  return `<?xml version="1.0" encoding="UTF-8"?>
<AppiumAUT>
  <XCUIElementTypeApplication type="XCUIElementTypeApplication" name="Ledger" label="Ledger" enabled="true" x="0" y="0" width="402" height="874" index="0">
    <XCUIElementTypeWindow type="XCUIElementTypeWindow" enabled="true" x="0" y="0" width="402" height="874" index="0">
      ${texts.join('\n      ')}
    </XCUIElementTypeWindow>
  </XCUIElementTypeApplication>
</AppiumAUT>`;
}

/** appium stands in for an Appium server: a session that opens, a source that
 *  answers `loading` for its first `reads` requests and `loaded` after, and a
 *  quit. Everything else a workflow could ask for is refused, so a loop that
 *  tried to press something on a journal would say so. */
async function appium(reads: number, loading: string, loaded: string) {
  const { createServer } = await import('node:http');
  let sources = 0;
  const server = createServer((req, res) => {
    const answer = (value: unknown, status = 200) => {
      res.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
    };
    if (req.method === 'GET' && req.url === '/status') return answer({ ready: true });
    if (req.method === 'POST' && req.url === '/session') return answer({ sessionId: 'fixture' });
    if (req.method === 'GET' && req.url === '/session/fixture/source') {
      sources++;
      return answer(sources <= reads ? loading : loaded);
    }
    if (req.method === 'DELETE' && req.url === '/session/fixture') return answer(null);
    return answer({ error: 'unknown command', message: `${req.method} ${req.url}` }, 404);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  const port = (server.address() as { port: number }).port;
  return { url: `http://127.0.0.1:${port}`, sources: () => sources, close: () => server.close() };
}

const fixturePhone = {
  surface: 'ios' as const,
  capabilities: () => ({}),
  parse: fromIOS,
  locator: (name: string) => ({ using: 'accessibility id', value: name }),
  context: () => ({ url: 'ios://ledger', title: 'Ledger' }),
  record: async () => undefined,
  restart: async () => undefined,
};

const PHONE_LOADING = iosScreen('Journal', 'Reading the ledger');
const phoneJournal = (event: string) => iosScreen('Journal', '2 entries, newest first', event, event);
const READ_ON_PHONE = {
  name: 'read the journal',
  description: 'Open the journal and confirm posted transfers are listed.',
  expect: ['"transfer.posted"'],
};

test('a phone screen that is still loading is judged once it has loaded', async () => {
  const server = await appium(6, PHONE_LOADING, phoneJournal('transfer.posted'));
  try {
    const results = await runMobile({
      platform: fixturePhone, serverURL: server.url,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 500, quietMs: 10 },
      workflows: [READ_ON_PHONE],
    });
    assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
    assert.ok(server.sources() > 6, `the screen was never read after it loaded: ${server.sources()} reads`);
  } finally {
    server.close();
  }
});

test('a phone screen that loads without the expectation still fails, on the loaded screen', async () => {
  const server = await appium(6, PHONE_LOADING, phoneJournal('transfer.reversed'));
  try {
    const results = await runMobile({
      platform: fixturePhone, serverURL: server.url,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 500, quietMs: 10 },
      workflows: [READ_ON_PHONE],
    });
    const { verdict, cause, detail } = results[0]!.outcome;
    assert.equal(verdict, 'fail', detail);
    assert.equal(cause, 'expectation-not-met');
    assert.ok(detail.includes('transfer.reversed'), `the loaded screen is not the one judged: ${detail}`);
    assert.ok(!detail.includes('Reading the ledger'), `the loading screen was judged: ${detail}`);
    assert.match(detail, /had stopped changing, so it was judged finished\.$/);
  } finally {
    server.close();
  }
});

test('a phone screen that never stops changing is judged on its last read, and says so', async () => {
  // Every read a different tick. The stand in counts its reads, and the tick
  // quoted in the verdict has to be the last one it served.
  const { createServer } = await import('node:http');
  let n = 0;
  const server = createServer((req, res) => {
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' })
      .end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') return answer({ sessionId: 'fixture' });
    // Still for two reads, so the first look settles on the loading screen,
    // then moving forever.
    if (req.url === '/session/fixture/source') {
      n++;
      return answer(n <= 2 ? PHONE_LOADING : iosScreen('Journal', `Tick ${n}`));
    }
    return answer(null);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const results = await runMobile({
      platform: fixturePhone,
      serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 300, quietMs: 10 },
      workflows: [READ_ON_PHONE],
    });
    const { verdict, detail } = results[0]!.outcome;
    assert.equal(verdict, 'fail', detail);
    assert.match(detail, /The screen was still changing when it was judged/);
    assert.ok(detail.includes(`Tick ${n}"`), `judged a read other than the last (${n}): ${detail}`);
  } finally {
    server.close();
  }
});

test('a phone screen that is already still is read once more, then decided about', async () => {
  // The first look is watched until it stops moving, which on a still screen
  // is one more read and nothing else: two sources before the first decision.
  const server = await appium(0, PHONE_LOADING, phoneJournal('transfer.posted'));
  try {
    const results = await runMobile({
      platform: fixturePhone, serverURL: server.url,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 10_000, quietMs: 10 },
      workflows: [READ_ON_PHONE],
    });
    assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
    assert.equal(server.sources(), 2);
  } finally {
    server.close();
  }
});

test('the last tap of a spent phone step budget is judged on what it loaded', async () => {
  // One step: tap "Open journal", and the budget is gone. The loop reads the
  // screen once more, and that read gets the same patience as any verdict.
  const { createServer } = await import('node:http');
  let tapped = false;
  let after = 0;
  const server = createServer((req, res) => {
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' })
      .end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') return answer({ sessionId: 'fixture' });
    if (req.url === '/session/fixture/element') return answer({ 'element-6066-11e4-a52e-4f735466cecf': 'open' });
    if (req.url === '/session/fixture/element/open/click') { tapped = true; return answer(null); }
    if (req.url === '/session/fixture/source') {
      if (!tapped) {
        return answer(iosScreen('Ledger').replace('</XCUIElementTypeWindow>',
          '<XCUIElementTypeButton type="XCUIElementTypeButton" name="Open journal" label="Open journal" enabled="true" x="16" y="400" width="120" height="44" index="9"/></XCUIElementTypeWindow>'));
      }
      after++;
      return answer(after <= 4 ? PHONE_LOADING : phoneJournal('transfer.posted'));
    }
    return answer(null);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const results = await runMobile({
      platform: fixturePhone,
      serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 500, quietMs: 10 },
      workflows: [{ ...READ_ON_PHONE, description: 'Press Open journal.', maxSteps: 1 }],
    });
    assert.ok(tapped, 'the control was never tapped');
    assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
  } finally {
    server.close();
  }
});

test('a phone screen that loads into something to tap is driven, not judged', async () => {
  const { createServer } = await import('node:http');
  let tapped = false;
  let reads = 0;
  const server = createServer((req, res) => {
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' })
      .end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') return answer({ sessionId: 'fixture' });
    if (req.url === '/session/fixture/element') return answer({ 'element-6066-11e4-a52e-4f735466cecf': 'show' });
    if (req.url === '/session/fixture/element/show/click') { tapped = true; return answer(null); }
    if (req.url === '/session/fixture/source') {
      if (tapped) return answer(phoneJournal('transfer.posted'));
      reads++;
      return answer(reads <= 4 ? PHONE_LOADING : iosScreen('Journal', '3000 entries').replace('</XCUIElementTypeWindow>',
        '<XCUIElementTypeButton type="XCUIElementTypeButton" name="Show posted transfers" label="Show posted transfers" enabled="true" x="16" y="400" width="200" height="44" index="9"/></XCUIElementTypeWindow>'));
    }
    return answer(null);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const results = await runMobile({
      platform: fixturePhone,
      serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 500, quietMs: 10 },
      workflows: [{ ...READ_ON_PHONE, description: 'Press Show posted transfers.' }],
    });
    assert.equal(results[0]!.outcome.verdict, 'pass', results[0]!.outcome.detail);
    assert.ok(tapped, 'the loaded screen was judged instead of driven');
  } finally {
    server.close();
  }
});

// The Android launch, its port mapping and its cleanup.
//
// `am start` EXITS ZERO WHEN IT FAILS, so none of this can be checked by an
// exit code. The words are asserted on the arguments adb hands the device,
// recorded by a stand-in adb on a temporary SDK, because that string is the
// only description of what the phone is told.

/** The stand-in below is a shell script, which Windows cannot run. */
const FAKE_ADB = { skip: process.platform === 'win32' ? 'the stand-in adb is a shell script' : false };

/** fakeAdb installs a stand-in adb at a temporary ANDROID_HOME, so the driver
 *  resolves it the way it resolves a real SDK. Every invocation is recorded
 *  one argument per line, and each call is closed with a `---` line. */
function fakeAdb(reply?: string, exitCode = 0): {
  calls: () => string[][];
  restore: () => void;
} {
  const home = mkdtempSync(join(tmpdir(), 'af-adb-'));
  const tools = join(home, 'platform-tools');
  mkdirSync(tools, { recursive: true });
  const logPath = join(home, 'calls.log');
  const script = [
    '#!/bin/sh',
    `log='${logPath}'`,
    'for a in "$@"; do printf \'%s\\n\' "$a" >> "$log"; done',
    'printf \'%s\\n\' "---" >> "$log"',
    ...(reply === undefined ? [] : [`printf '%s\\n' '${reply}'`]),
    `exit ${exitCode}`,
    '',
  ].join('\n');
  writeFileSync(join(tools, 'adb'), script, { mode: 0o755 });
  const before = process.env['ANDROID_HOME'];
  process.env['ANDROID_HOME'] = home;
  return {
    // Without the two questions every launch asks the device first, which of its
    // apps is the home screen and what time it is.
    calls: () => {
      let text: string;
      try {
        text = readFileSync(logPath, 'utf8');
      } catch {
        // No file means adb was never run, which is its own answer.
        return [];
      }
      return text
        .split('---')
        .map((block) => block.split('\n').filter((line) => line.length > 0))
        .filter((block) => block.length > 0)
        .filter((block) => !block.includes('android.intent.category.HOME') && !block.includes('date'));
    },
    restore: () => {
      if (before === undefined) delete process.env['ANDROID_HOME'];
      else process.env['ANDROID_HOME'] = before;
    },
  };
}

const TARGET = {
  serial: 'emulator-5554',
  appPackage: 'dev.antifailure.probe',
  appActivity: '.MainActivity',
  baseURL: 'http://127.0.0.1:39000',
};
/** The same device and app with no environment behind the run. */
const TARGET_NO_ADDRESS = {
  serial: 'emulator-5554',
  appPackage: 'dev.antifailure.probe',
  appActivity: '.MainActivity',
};

test('the adb launch names the activity and the address, quoted for the device shell', () => {
  const args = launchArgs('dev.antifailure.probe/.MainActivity', TARGET.baseURL);
  assert.deepEqual(args.slice(0, 4), ['shell', 'am', 'start', '-W']);
  assert.deepEqual(args.slice(4, 8), [
    '-a', "'android.intent.action.MAIN'",
    '-c', "'android.intent.category.LAUNCHER'",
  ]);
  // -n names the component exactly. Values are single quoted because adb
  // hands these words to a shell ON THE DEVICE.
  assert.deepEqual(args.slice(8, 10), ['-n', "'dev.antifailure.probe/.MainActivity'"]);
  assert.deepEqual(args.slice(10), [
    '--es', "'AF_BASE_URL'", "'http://127.0.0.1:39000'",
  ]);
});

test('a launch with no address sends no extra', () => {
  assert.ok(!launchArgs('dev.antifailure.probe/.MainActivity').includes('--es'),
    'an address was sent that the run never gave');
});

test('with no activity named, the device is asked which one the icon starts', FAKE_ADB, async () => {
  // Starting by package alone was refused on a real device, because Android only
  // starts an unnamed activity that declares the DEFAULT category.
  const adb = fakeAdb('priority=0 preferredOrder=0 match=0x108000 specificIndex=-1 isDefault=false\ndev.antifailure.probe/.MainActivity');
  try {
    await androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.antifailure.probe' })
      .restart(recordingSession().session);
    const made = adb.calls();
    assert.equal(made.length, 2, JSON.stringify(made));
    assert.ok(made[0]!.includes('resolve-activity'));
    const start = made[1]!;
    assert.equal(start[start.indexOf('-n') + 1], "'dev.antifailure.probe/.MainActivity'");
    assert.ok(!start.includes('-p'));
  } finally {
    adb.restore();
  }
});

test('an app that is not on the device is named, with what the device said', FAKE_ADB, async () => {
  const adb = fakeAdb('No activity found');
  try {
    await assert.rejects(
      () => androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.antifailure.probe' })
        .restart(recordingSession().session),
      /dev\.antifailure\.probe has no application to open .*No activity found/s,
    );
  } finally {
    adb.restore();
  }
});

test('an adb command that fails says what the device said, not the command line', FAKE_ADB, async () => {
  const adb = fakeAdb('Security exception: not allowed', 1);
  try {
    await assert.rejects(
      () => androidPlatform(TARGET_NO_ADDRESS).restart(recordingSession().session),
      (err: Error) => /Security exception: not allowed/.test(err.message)
        && !err.message.includes('Command failed'),
    );
  } finally {
    adb.restore();
  }
});

test('a quote inside a launched value is escaped for the device shell', () => {
  // A shell inside single quotes cannot hold one, so it is closed, escaped and
  // reopened. Without this the rest of the address runs as a command.
  assert.equal(shellQuote("it's"), `'it'\\''s'`);
  const args = launchArgs('p/A', "http://127.0.0.1:39000/a'b");
  assert.equal(args[args.length - 1], `'http://127.0.0.1:39000/a'\\''b'`);
});

test('loopbackPort answers the port an address means on this machine, and nothing else', () => {
  // On the emulator 127.0.0.1 is the emulator, so only a loopback address has
  // a port worth mapping back to the host.
  assert.equal(loopbackPort('http://127.0.0.1:39000'), 39000);
  assert.equal(loopbackPort('http://localhost:8080/message'), 8080);
  assert.equal(loopbackPort('http://[::1]:4723'), 4723);
  // No port written means the protocol's default is being spoken to.
  assert.equal(loopbackPort('http://127.0.0.1'), 80);
  assert.equal(loopbackPort('https://localhost'), 443);
  // An address that reaches this machine by itself needs no mapping.
  assert.equal(loopbackPort('http://192.168.1.5:3000'), undefined);
  assert.equal(loopbackPort('http://ledger.example.com'), undefined);
  assert.equal(loopbackPort(undefined), undefined);
  assert.equal(loopbackPort('not an address'), undefined);
});

test('an Android app is relaunched through adb, with the port mapped back first', FAKE_ADB, async () => {
  const adb = fakeAdb();
  try {
    const { session, calls } = recordingSession();
    await androidPlatform(TARGET).restart(session);

    const made = adb.calls();
    // The mapping comes before the launch, because the launch is what carries
    // the address and the app dials it at startup.
    assert.equal(made.length, 2, JSON.stringify(made));
    assert.deepEqual(made[0]!.slice(2), ['reverse', 'tcp:39000', 'tcp:39000']);
    assert.equal(made[1]![2], 'shell');
    assert.ok(made[1]!.includes('--es'), 'the launch carried no address');
    assert.ok(made[1]!.includes("'http://127.0.0.1:39000'"));

    // Appium only terminates the app. Activating it would start it with
    // whatever it was launched with and discard the address, and it also does
    // not carry the extra.
    assert.deepEqual(calls.map((c) => c[0]), ['mobile: terminateApp']);
  } finally {
    adb.restore();
  }
});

test('an Android app on a LAN address is launched with no port mapping', FAKE_ADB, async () => {
  const adb = fakeAdb();
  try {
    const { session } = recordingSession();
    await androidPlatform({ ...TARGET, baseURL: 'http://192.168.1.5:3000' }).restart(session);
    const made = adb.calls();
    assert.equal(made.length, 1, JSON.stringify(made));
    assert.equal(made[0]![2], 'shell');
  } finally {
    adb.restore();
  }
});

test('a launch that fails while exiting zero is an error, not a launched app', FAKE_ADB, async () => {
  // THE TRAP IN `am start`: it prints a line beginning with "Error" and
  // returns success. Reading only the exit status starts the workflow on
  // whatever screen was already there.
  const failure = 'Error: Activity class {dev.antifailure.probe/.MainActivity} does not exist.';
  const adb = fakeAdb(failure);
  try {
    const { session } = recordingSession();
    await assert.rejects(
      () => androidPlatform(TARGET_NO_ADDRESS).restart(session),
      /did not launch: Error: Activity class/,
    );
  } finally {
    adb.restore();
  }
});

test('the port mapping is removed once the run is over, and never throws', FAKE_ADB, async () => {
  const adb = fakeAdb();
  try {
    await androidPlatform(TARGET).release?.();
    const made = adb.calls();
    assert.equal(made.length, 1, JSON.stringify(made));
    assert.deepEqual(made[0]!.slice(2), ['reverse', '--remove', 'tcp:39000']);
  } finally {
    adb.restore();
  }

  // A device already gone has no mapping to remove, and the run that produced
  // verdicts must not fail while tidying up.
  const broken = fakeAdb('error: device offline', 1);
  try {
    await androidPlatform(TARGET).release?.();
  } finally {
    broken.restore();
  }

  // Nothing was mapped, so nothing is removed.
  const none = fakeAdb();
  try {
    await androidPlatform(TARGET_NO_ADDRESS).release?.();
    assert.equal(none.calls().length, 0, 'an address was unmapped that was never mapped');
  } finally {
    none.restore();
  }
});

test('a mobile run releases the device once, after the last workflow', async () => {
  let released = 0;
  const platform = { ...fixturePhone, release: async () => { released += 1; } };
  const server = await appium(0, PHONE_LOADING, phoneJournal('transfer.posted'));
  try {
    const results = await runMobile({
      platform,
      serverURL: server.url,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 10_000, quietMs: 10 },
      workflows: [READ_ON_PHONE, { ...READ_ON_PHONE, name: 'read the journal again' }],
    });
    assert.equal(results.length, 2);
    assert.equal(released, 1, `the device was released ${released} times for one run`);
  } finally {
    server.close();
  }
});

test('a mobile run releases the device even when every workflow failed to start', async () => {
  let released = 0;
  const platform = {
    ...fixturePhone,
    restart: async () => { throw new Error('the app would not start'); },
    release: async () => { released += 1; },
  };
  const server = await appium(0, PHONE_LOADING, phoneJournal('transfer.posted'));
  try {
    const results = await runMobile({
      platform,
      serverURL: server.url,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 100, quietMs: 10 },
      workflows: [READ_ON_PHONE, { ...READ_ON_PHONE, name: 'read the journal again' }],
    });
    assert.equal(results.length, 2);
    assert.equal(results[0]!.outcome.verdict, 'blocked');
    assert.equal(released, 1, 'the port mapping was left on the device after a failed run');
  } finally {
    server.close();
  }
});

test('a run that could not be prepared blocks every workflow, and one with none is still refused', () => {
  const workflows = [
    { name: 'first', description: 'Do the first thing.', expect: ['one'] },
    { name: 'second', description: 'Do the second thing.', expect: ['two'] },
  ];
  const results = blockedResults({
    surface: 'android',
    workflows,
    detail: 'no Android device or emulator is attached',
  });
  assert.equal(results.length, 2);
  for (const result of results) {
    // Blocked, never failed, and never a pass. A missing emulator is the
    // environment's debt and not evidence about the application.
    assert.equal(result.outcome.verdict, 'blocked');
    assert.equal(result.outcome.detail, 'no Android device or emulator is attached');
    assert.deepEqual(result.steps, []);
  }
  // Every workflow is answered for, by name, so the report has a row each.
  assert.deepEqual(results.map((r) => r.workflow), ['first', 'second']);

  // An empty list is still refused by throwing: zero blocked results out of
  // zero workflows is the silent green this module guards against.
  assert.throws(
    () => blockedResults({ surface: 'android', workflows: [], detail: 'nothing' }),
    /nothing to judge|no workflows to drive/,
  );
});

test('the Android SDK default follows the platform, and the environment wins', () => {
  // It used to be the macOS path on every system, so a Linux machine that had
  // installed the SDK the normal way was told the SDK was missing.
  assert.equal(defaultSdkRoot('darwin', '/Users/ada'), join('/Users/ada', 'Library', 'Android', 'sdk'));
  assert.equal(defaultSdkRoot('linux', '/home/ada'), join('/home/ada', 'Android', 'Sdk'));
  assert.equal(defaultSdkRoot('win32', 'C:\\Users\\ada'), join('C:\\Users\\ada', 'AppData', 'Local', 'Android', 'Sdk'));

  const before = { home: process.env['ANDROID_HOME'], root: process.env['ANDROID_SDK_ROOT'] };
  try {
    process.env['ANDROID_HOME'] = '/opt/android';
    assert.equal(sdkRoot(), '/opt/android');
    delete process.env['ANDROID_HOME'];
    process.env['ANDROID_SDK_ROOT'] = '/opt/sdk-root';
    assert.equal(sdkRoot(), '/opt/sdk-root');
    delete process.env['ANDROID_SDK_ROOT'];
    assert.equal(sdkRoot(), defaultSdkRoot(process.platform, homedir()));
  } finally {
    if (before.home === undefined) delete process.env['ANDROID_HOME'];
    else process.env['ANDROID_HOME'] = before.home;
    if (before.root === undefined) delete process.env['ANDROID_SDK_ROOT'];
    else process.env['ANDROID_SDK_ROOT'] = before.root;
  }
});

test('a press sends a JSON object, because a current Appium refuses a POST without one', async () => {
  // Found on a real emulator: with Appium 4 every press was refused with "HTTP
  // request body must be a JSON object", so nothing on a phone could be tapped.
  const { createServer } = await import('node:http');
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const refused = req.method === 'POST' && !body.startsWith('{');
      res.writeHead(refused ? 400 : 200, { 'content-type': 'application/json' }).end(JSON.stringify({
        value: refused
          ? { error: 'invalid argument', message: 'HTTP request body must be a JSON object' }
          : req.url === '/session' ? { sessionId: 'fixture' } : null,
      }));
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const { port } = server.address() as { port: number };
    const session = await RealSession.create({ serverURL: `http://127.0.0.1:${port}` }, {}, 5_000);
    await session.click('button');
    await session.clear('field');
  } finally {
    server.close();
  }
});

// What an API 36 emulator returned, from the runs that drove the probe on it.
const captured = (name: string) =>
  readFileSync(new URL(`./fixtures/android/${name}.xml`, import.meta.url), 'utf8');
const seen = (source: string) => mobileSnapshot(fromAndroid(source), { url: 'android://probe', title: 'probe' });

test('an empty Android field that reports its hint as its text reads as empty', () => {
  assert.match(captured('launch'), /text="Email"[^>]*showing-hint="true"/, 'the capture no longer shows the case');
  assert.deepEqual(seen(captured('launch')).fields.map((f) => [f.name, f.filled]), [['Email', false]]);
  assert.deepEqual(seen(captured('typed')).fields.map((f) => [f.name, f.filled]), [['Email', true]]);
});

test('an Android field with only a hint keeps its name, and what is typed is never on the screen', () => {
  const bare = captured('typed').replace('content-desc="Email" ', '');
  assert.notEqual(bare, captured('typed'));
  const screen = seen(bare);
  assert.deepEqual(screen.fields.map((f) => [f.name, f.filled]), [['Email', true]]);
  assert.ok(!screen.text.includes('Núñez'), `typed words counted as the application's: ${screen.text}`);
});

test('an Android row that can be pressed is a button named by the words inside it', () => {
  // What a Compose or a React Native button is on a device.
  const screen = seen(captured('launch'));
  assert.ok(screen.controls.includes('Check Connection'), JSON.stringify(screen.controls));
});

test('a control inside a pressable row keeps its own name and is left out of the row', () => {
  const row = `<hierarchy><a class="android.view.ViewGroup" clickable="true" enabled="true">
    <b class="android.widget.TextView" text="Order 5" clickable="false" enabled="true"/>
    <c class="android.view.View" clickable="true" enabled="true"><d class="android.widget.TextView" text="Cancel" clickable="false" enabled="true"/></c>
    <e class="android.widget.ImageView" content-desc="More" clickable="true" enabled="true"/></a></hierarchy>`;
  assert.deepEqual(seen(row).controls, ['Order 5', 'Cancel', 'More']);
});

test('visible Android words are kept beside a description that says something else', () => {
  const price = '<hierarchy><a class="android.widget.TextView" text="$12.00" content-desc="twelve dollars" enabled="true"/></hierarchy>';
  assert.equal(seen(price).text, 'twelve dollars\n$12.00');
  assert.ok(!seen(captured('launch')).text.includes('SIGN IN'), 'a button in capitals was read twice');
});

test('an Android radio group is one choice', () => {
  const group = (on: string) => `<hierarchy><g class="android.widget.RadioGroup" enabled="true">
    <r class="android.widget.RadioButton" text="Monthly" checkable="true" checked="${on}" enabled="true"/>
    <r class="android.widget.RadioButton" text="Yearly" checkable="true" checked="false" enabled="true"/></g></hierarchy>`;
  assert.deepEqual(seen(group('true')).fields.map((f) => f.filled), [true, true]);
  assert.deepEqual(seen(group('false')).fields.map((f) => f.filled), [false, false]);
});

test('every Android node is found by its place and by what was read there', () => {
  const refs = [...walk(fromAndroid(captured('launch')))].map(({ node }) => node.ref!);
  assert.equal(new Set(refs).size, refs.length, 'two nodes share one address');
  assert.ok(refs.every((ref) => ref.startsWith('/hierarchy')));
  const email = refs.find((ref) => ref.includes('EditText'))!;
  assert.match(email, /@content-desc='Email'/);
  // A field with no description has only its contents to tell it by, and typing
  // changes those.
  const bare = captured('typed').replace('content-desc="Email" ', '');
  const field = [...walk(fromAndroid(bare))].map(({ node }) => node.ref!).find((ref) => ref.includes('EditText'))!;
  assert.ok(!field.includes('@text'), field);
  assert.match(refs.find((ref) => ref.includes('LinearLayout') && ref.includes("'Check Connection'"))!,
    /\.\/\/\*\[normalize-space\(@text\)='Check Connection'/);
});

test('a scroll stays away from the edge that leaves the application', () => {
  // The list runs to the bottom of a 1080 by 2400 screen. A swipe from there
  // opened the recent applications on a real device.
  const [area] = scrollAreas(captured('list'));
  assert.ok(area, 'the list was not found');
  assert.ok(area.top + area.height < 2400 * 0.9, JSON.stringify(area));
  assert.ok(area.left > 50 && area.left + area.width < 1030, JSON.stringify(area));
  assert.deepEqual(scrollAreas(captured('launch')), []);
  assert.deepEqual(scrollAreas(captured('list').replaceAll('android.widget.ListView', 'androidx.viewpager.widget.ViewPager')), []);
});

const asIs = (text: string) => text;
const CRASH = `--------- beginning of crash
FATAL EXCEPTION: main
Process: dev.antifailure.probe, PID: 6634
java.lang.RuntimeException: Unable to start activity
\tat android.app.ActivityThread.performLaunchActivity(ActivityThread.java:3782)
Caused by: java.lang.RuntimeException: could not draw
\tat dev.antifailure.probe.MainActivity.draw(MainActivity.java:40)
Caused by: java.lang.IllegalStateException: the report has no rows
\tat java.util.Objects.requireNonNull(Objects.java:1)
\tat dev.antifailure.probe.MainActivity.report(MainActivity.java:12)
`;

test('a crash is told from the device log, with the cause and the line in the application', () => {
  assert.equal(crashIn(CRASH, 'dev.antifailure.probe', asIs),
    'The application crashed: java.lang.IllegalStateException: the report has no rows, ' +
    'at dev.antifailure.probe.MainActivity.report(MainActivity.java:12). ' +
    'The recording shows the moment it closed.');
  // Somebody else's crash, a longer name, and a helper process are not ours.
  assert.equal(crashIn(CRASH, 'dev.antifailure', asIs), undefined);
  assert.equal(crashIn(CRASH, 'com.example.ledger', asIs), undefined);
  assert.equal(crashIn(CRASH.replace('probe, PID', 'probe:sync, PID'), 'dev.antifailure.probe', asIs), undefined);
  assert.equal(crashIn('', 'dev.antifailure.probe', asIs), undefined);
  assert.match(crashIn('pid: 1, tid: 1, name: main  >>> dev.antifailure.probe <<<\nuid: 10\nsignal 11 (SIGSEGV), code 1', 'dev.antifailure.probe', asIs)!,
    /crashed in native code: signal 11 \(SIGSEGV\)/);
});

test('the home screen and another application are told apart from the application', FAKE_ADB, async () => {
  const adb = fakeAdb('com.google.android.apps.nexuslauncher/.NexusLauncherActivity');
  try {
    const platform = androidPlatform(TARGET);
    await platform.restart(recordingSession().session).catch(() => undefined);
    assert.equal(platform.away!(captured('launch')), undefined);
    assert.equal(platform.away!(captured('home')), 'home');
    assert.equal(platform.away!(captured('home').replaceAll('com.google.android.apps.nexuslauncher', 'com.android.chrome')), 'other');
  } finally {
    adb.restore();
  }
});

test('an Android screen holding a web page nothing can read says so', () => {
  const platform = androidPlatform(TARGET);
  assert.match(platform.unreadable!(captured('webview'))!, /web page/);
  assert.equal(platform.unreadable!(captured('launch')), undefined);
});

test('an emulator forgets what this run installed, and a phone is left alone', FAKE_ADB, async () => {
  const cleared = async (serial: string, app?: string) => {
    const adb = fakeAdb();
    try {
      await androidPlatform({ ...TARGET, serial, ...(app ? { app } : {}) }).restart(recordingSession().session);
      return adb.calls().some((call) => call.includes('clear'));
    } finally {
      adb.restore();
    }
  };
  assert.equal(await cleared('emulator-5554', '/tmp/probe.apk'), true);
  assert.equal(await cleared('emulator-5554'), false, 'an application this run did not install was erased');
  assert.equal(await cleared('R5CT123', '/tmp/probe.apk'), false, 'an application on a real phone was erased');
});

test('with several icons the application is opened by its own, not by a library\'s', FAKE_ADB, async () => {
  const adb = fakeAdb('dev.antifailure.probe.not/.Chooser');
  try {
    const script = join(process.env['ANDROID_HOME']!, 'platform-tools', 'adb');
    writeFileSync(script, readFileSync(script, 'utf8').replace(/exit 0\n$/, `case "$*" in *query-activities*)
      echo '  dev.antifailure.probe/leakcanary.internal.LeakLauncherActivity'; echo '  dev.antifailure.probe/.MainActivity';; esac\nexit 0\n`));
    await androidPlatform({ serial: 'emulator-5554', appPackage: 'dev.antifailure.probe' }).restart(recordingSession().session);
    const start = adb.calls().at(-1)!;
    assert.equal(start[start.indexOf('-n') + 1], "'dev.antifailure.probe/.MainActivity'");
  } finally {
    adb.restore();
  }
});

/** phone answers with one screen per scroll, and records what was found and
 *  pressed. Enough of a device to drive the loop with no device. */
async function phone(screens: string[], extra: Partial<MobilePlatform>, workflow: Partial<Workflow> = {},
  more: Partial<MobileJob> = {}) {
  const { createServer } = await import('node:http');
  const found: string[] = [];
  const at = { screen: 0 };
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
      if (req.url === '/status') return answer({ ready: true });
      if (req.url === '/session') return answer({ sessionId: 'fixture' });
      if (req.url!.endsWith('/source')) return answer(screens[Math.min(at.screen, screens.length - 1)]);
      if (req.url!.endsWith('/element')) { found.push(JSON.parse(body).value); return answer({ ELEMENT: 'e' }); }
      return answer(null);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const { surface, capabilities, locator, context, record, restart } = fixturePhone;
    const [result] = await runMobile({
      platform: { surface, capabilities, locator, context, record, restart, parse: fromAndroid, ...extra },
      serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      settle: { budgetMs: 100, quietMs: 5 },
      ...more,
      workflows: [{ name: 'w', description: 'Read the list.', expect: ['"Opening balance"'], ...workflow }],
    });
    return { result: result!, found, at };
  } finally {
    server.close();
  }
}
const rows = (...texts: string[]) => `<hierarchy><l class="android.widget.ListView" enabled="true">${
  texts.map((t) => `<r class="android.widget.TextView" text="${t}" enabled="true"/>`).join('')}</l></hierarchy>`;

test('a row below the screen is scrolled to before it is called missing', async () => {
  const scrolling = async (screens: string[], expect: string[]) => {
    let screen = 0;
    const live = { get 0() { return screens[Math.min(screen, screens.length - 1)]!; }, length: 1 } as unknown as string[];
    const { result } = await phone(live, { further: async () => { screen += 1; return true; } }, { expect });
    return { result, screen };
  };
  const list = [rows('Transfer 1', 'Transfer 2'), rows('Transfer 3'), rows('Opening balance')];
  const met = await scrolling(list, ['"Opening balance"', '"Transfer 1"']);
  assert.equal(met.result.outcome.verdict, 'pass', met.result.outcome.detail);
  assert.equal(met.result.steps.filter((s) => s === 'Scroll down').length, 1);

  // The bottom was reached and it is not there: now it is missing.
  const missing = await scrolling(list, ['"Closing balance"']);
  assert.equal(missing.result.outcome.verdict, 'fail');
  assert.ok(missing.screen < 6, `kept scrolling at the bottom, ${missing.screen} times`);

  // A feed that never ends was not read to the end, so nothing is missing yet.
  const endless = Array.from({ length: 100 }, (_, i) => rows(`Post ${i}`));
  const feed = await scrolling(endless, ['"Closing balance"']);
  assert.equal(feed.result.outcome.verdict, 'blocked', feed.result.outcome.detail);
  assert.match(feed.result.outcome.detail, /there may be more below/);
});

test('a screen already showing an error is not scrolled away from', async () => {
  let scrolled = 0;
  const { result } = await phone([rows('Something went wrong')], { further: async () => { scrolled += 1; return true; } });
  assert.equal(result.outcome.verdict, 'fail');
  assert.equal(scrolled, 0);
});

test('an application that crashed has failed, even with the right words showing', async () => {
  const said = 'The application crashed: boom.';
  const { result } = await phone([rows('Opening balance')], { crashed: async () => said });
  assert.equal(result.outcome.verdict, 'fail');
  assert.equal(result.outcome.detail, said);
});

test('nothing on the home screen is judged or pressed once the application has gone', async () => {
  const home = rows('Opening balance');
  const gone = await phone([home], { away: () => 'home', crashed: async () => undefined });
  assert.equal(gone.result.outcome.verdict, 'unverified', gone.result.outcome.detail);
  assert.match(gone.result.outcome.detail, /home screen is showing/);
  assert.deepEqual(gone.found, []);
  const crashed = await phone([home], { away: () => 'home', crashed: async () => 'The application crashed: boom.' });
  assert.equal(crashed.result.outcome.verdict, 'fail');
  // The device's own "keeps stopping" dialog has buttons, and none is pressed.
  const dialog = await phone([
    '<hierarchy><b class="android.widget.Button" text="Continue" clickable="true" enabled="true"/></hierarchy>',
  ], { away: () => 'other', crashed: async () => 'The application crashed: boom.' });
  assert.equal(dialog.result.outcome.verdict, 'fail');
  assert.deepEqual(dialog.found, []);
  // A dialog or a browser the application opened is still part of using it.
  const other = await phone([home], { away: () => 'other', crashed: async () => undefined });
  assert.equal(other.result.outcome.verdict, 'pass', other.result.outcome.detail);
});

test('words missing beside a web page that cannot be read are not a failure', async () => {
  const { result } = await phone([rows('Terms')], { unreadable: () => 'Part of this screen is a web page.' });
  assert.equal(result.outcome.verdict, 'unverified');
  assert.match(result.outcome.detail, /^Part of this screen is a web page\./);
});

test('a press goes to the node that was read, not to the first with the same words', async () => {
  const screen = `<hierarchy><t class="android.widget.TextView" text="Continue" enabled="true"/>
    <b class="android.widget.Button" text="Continue" clickable="true" enabled="true"/></hierarchy>`;
  const { found } = await phone([screen], {});
  assert.match(found[0]!, /^\/hierarchy\/\*\[2\]\[@class='android\.widget\.Button'/);
});

test('the keyboard is put away after typing', async () => {
  let hidden = 0;
  const field = '<hierarchy><e class="android.widget.EditText" hint="Email" showing-hint="true" text="Email" enabled="true"/></hierarchy>';
  await phone([field], { typed: async () => { hidden += 1; } });
  assert.ok(hidden > 0);
});

test('the recording is running before the application opens', async () => {
  // Android records a frame when the screen changes and at no other time. One
  // run in several kept no recording of a workflow whose first screen was enough.
  const order: string[] = [];
  const { result } = await phone([rows('Opening balance')], {
    record: async () => { order.push('record'); return { stop: async () => { order.push('stop'); return '/tmp/run.mp4'; } }; },
    restart: async () => { order.push('open'); },
  });
  assert.deepEqual(order, ['record', 'open', 'stop']);
  assert.equal(result.evidence.video, '/tmp/run.mp4');
});

// What an application throws, logs or shows can be what somebody typed. The
// whole result, and what a watcher was sent, is searched for any five characters
// of the password in a row. hideCut lets a short beginning of one through, so
// only a text that is redacted before it is shortened passes this.
const PASSWORD = 'correct-horse-battery-staple';
const ADA = { name: 'ada', email: 'ada@ledger.example', password: PASSWORD, login: 'password' as const };
const leaked = (reported: unknown): string[] => {
  const text = JSON.stringify(reported).toLowerCase();
  const pieces = Array.from({ length: PASSWORD.length - 4 }, (_, i) => PASSWORD.slice(i, i + 5));
  return pieces.filter((piece) => text.includes(piece));
};
const crashing = (log: string) => ({
  crashed: async (say: Say) => crashIn(log, 'dev.antifailure.probe', say),
});
const thrown = (message: string) => CRASH.replace('the report has no rows', message);

test('a password in a crash is taken out before the message is shortened', async () => {
  for (const [name, log] of [
    ['whole', thrown(`refused ${PASSWORD} for ada`)],
    // Every place the cut can fall inside it.
    ...Array.from({ length: PASSWORD.length }, (_, i) =>
      [`cut after ${i + 1}`, thrown('x'.repeat(300 - 'java.lang.IllegalStateException: '.length - i - 1) + PASSWORD)] as const),
    ['with an invisible character in it', thrown(`refused correct-horse\u200b-battery-staple`)],
    ['in the line in the application', CRASH.replace('MainActivity.report(', `MainActivity.${PASSWORD}(`)],
    ['in the native log', `>>> dev.antifailure.probe <<<\nsignal 6 (SIGABRT), Abort message: '${PASSWORD}'`],
  ] as const) {
    const { result } = await phone([rows('Opening balance')], crashing(log), {}, { personas: [ADA] });
    assert.equal(result.outcome.verdict, 'fail', name);
    assert.match(result.outcome.detail, /^The application crashed/, name);
    assert.deepEqual(leaked(result), [], `${name}: ${result.outcome.detail}`);
  }
});

test('a crash message is still shortened, and still says what it can', async () => {
  const { result } = await phone([rows('x')], crashing(thrown('y'.repeat(900))), {}, { personas: [ADA] });
  assert.ok(result.outcome.detail.length < 600, String(result.outcome.detail.length));
  assert.match(result.outcome.detail, /MainActivity\.report/);
});

test('a password on the screen is taken out before the screen is quoted', async () => {
  // Every place the 160 characters quoted from a healthy screen can end in it.
  for (let at = 157 - PASSWORD.length; at <= 157; at += 1) {
    const { result } = await phone([rows('z'.repeat(at) + PASSWORD)], {}, {}, { personas: [ADA] });
    assert.equal(result.outcome.verdict, 'fail');
    assert.deepEqual(leaked(result), [], `at ${at}: ${result.outcome.detail}`);
  }
  const error = await phone([rows(`Something went wrong ${'z'.repeat(260)}${PASSWORD}`)], {}, {}, { personas: [ADA] });
  assert.match(error.result.outcome.detail, /Something went wrong/);
  assert.deepEqual(leaked(error.result), []);
});

test('an expectation is judged on what the screen really says', async () => {
  const { result } = await phone([rows('Signed in as ada@ledger.example')], {},
    { expect: ['"Signed in as ada@ledger.example"'] }, { personas: [ADA] });
  assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
});

test('a password that is typed is in no step, kept or watched', async () => {
  const field = '<hierarchy><e class="android.widget.EditText" hint="Password" showing-hint="true" text="Password" enabled="true"/></hierarchy>';
  const watched: unknown[] = [];
  const live = { ...nullSink(), step: (...sent: unknown[]) => { watched.push(sent); } };
  const answered = await phone([field], {}, { answers: { Password: PASSWORD } }, { live });
  assert.ok(answered.result.steps.some((step) => step.includes('into Password')), JSON.stringify(answered.result.steps));
  assert.deepEqual(leaked([answered.result, watched]), []);
  const made = await phone([field], {}, {}, { live });
  assert.ok(!JSON.stringify([made.result, watched]).includes('Antifailure-w-1!'), JSON.stringify(made.result.steps));
});

test('what a phone tool says is redacted when nothing could be driven', async () => {
  const detail = `could not install: ${PASSWORD}`;
  const blocked = blockedResults({ surface: 'ios', detail, personas: [ADA], workflows: [READ_ON_PHONE] });
  assert.equal(blocked[0]!.outcome.verdict, 'blocked');
  assert.deepEqual(leaked(blocked), []);
  const broken = await phone([rows('x')], { restart: async () => { throw new Error(detail); } }, {}, { personas: [ADA] });
  assert.equal(broken.result.outcome.verdict, 'blocked');
  assert.deepEqual(leaked(broken.result), []);
});

test('an answer that is not from Appium is redacted before it is shortened', async () => {
  const { createServer } = await import('node:http');
  // A proxy's page, with every place the cut can fall inside the password.
  let fill = 0;
  const server = createServer((req, res) => {
    if (req.url === '/status') { res.writeHead(200).end('{"value":{"ready":true}}'); return; }
    res.writeHead(502).end('p'.repeat(fill) + PASSWORD + 'q'.repeat(100));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const { surface, capabilities, locator, context, record, restart } = fixturePhone;
    const lead = 'POST /session answered 502 with: ';
    for (let inside = 1; inside <= PASSWORD.length; inside += 1) {
      fill = MAX_LINE_CHARS - lead.length - inside;
      const results = await runMobile({
        platform: { surface, capabilities, locator, context, record, restart, parse: fromAndroid },
        serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
        artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')), personas: [ADA], workflows: [READ_ON_PHONE],
      });
      const { detail } = results[0]!.outcome;
      assert.ok(detail.startsWith(lead), detail.slice(0, 80));
      assert.match(detail, /more characters\)$/);
      assert.deepEqual(leaked(results), [], `${inside} characters before the cut`);
    }
  } finally {
    server.close();
  }
});
