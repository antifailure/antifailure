import { withChoiceService } from '../src/choice-service.ts';
// The mobile surfaces: the XML scanner, the two platform normalizers, the
// accessibility tree to snapshot adapter, and the refusals.
//
// The iOS tree is captured. The Android field examples below are synthetic.

import { test } from 'node:test';
import { checkSetup } from './platform-cases.ts';
import { ChildProcess } from 'node:child_process';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { parseXml, fromIOS, fromAndroid, AxSourceError } from '../src/drivers/axsource.ts';
import { snapshotFrom, type AxNode } from '../src/drivers/ax.ts';
import { recorderExited, isPlayable, mobileSnapshot, xpathLiteral, runMobile, recordingName } from '../src/drivers/mobile.ts';
import { judgeAll } from '../src/workflow.ts';
import { finalJudgement } from '../src/execute.ts';
import { driverFor } from '../src/drivers/driver.ts';
import { androidPlatform, disposableAndroidPlatform, emulatorSerial } from '../src/drivers/android.ts';
import { iosPlatform, iosTargetFor } from '../src/drivers/ios.ts';
import type { WebDriverSession } from '../src/drivers/webdriver.ts';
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

// Synthetic Android fields cover states the shop does not have.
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
    assert.doesNotMatch(result.detail, /Welcome back/);
  });

  test(`an ${platform} screen genuinely showing an error still says so`, () => {
    const result = finalJudgement(impossible, snap(replace(source)), STUCK_HERE, []);
    assert.equal(result.cause, 'expectation-not-met');
    assert.ok(result.detail.includes(
      'The page shows an error rather than what was expected.'), result.detail);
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

test('the mobile drivers are available', () => {
  assert.equal(driverFor('ios').available, true);
  assert.equal(driverFor('android').available, true);
  assert.match(driverFor('android').summary, /UiAutomator2/);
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
  checkSetup(results[0]!.outcome, /Appium/);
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
  assert.match(src, /mobilePlatformFor\(surface, doc\.mobile, doc\.base_url[,)]/,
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

test('Android alternatives refuse a phone or an existing installation without a disposable APK', async () => {
  const target = { serial: 'emulator-5554', appPackage: 'dev.antifailure.probe' };
  await assert.rejects(disposableAndroidPlatform(target), /test APK/);
  await assert.rejects(disposableAndroidPlatform({ ...target, serial: 'phone', app: 'test.apk' }), /emulator/);
  await assert.rejects(disposableAndroidPlatform({ ...target, appPackage: 'other.app', app: 'test.apk' }), /test APK/);
  assert.throws(() => androidPlatform(target).capabilities({
    ordinal: 1, count: 2, menuSize: 2, label: 'Pickup', resolve: () => undefined,
  }), /disposable/);
});

test('mobile checks all approved controls and rejects stale receipts before any input', async t => {
  const goal = { name: 'order', description: 'Confirm order', control: 'Pickup',
    alternativeControls: ['Delivery'], expect: ['"Order confirmed"'] };
  for (const labels of [['Pickup'], ['Pickup', 'Delivery', 'Delivery'], ['Pickup', 'Delivery', 'Order confirmed']]) {
    const source = '<hierarchy>' + labels.map(label =>
      `<node class="android.widget.Button" enabled="true" clickable="true" text="${label}" bounds="[0,0][100,50]"/>`
    ).join('') + '</hierarchy>';
    const server = await appium(0, '', source);
    t.after(() => { server.close(); });
    const calls: string[] = [];
    const [result] = await withChoiceService({ base_url: '', choiceService: 'none' }, () => runMobile({
      workflows: [goal], serverURL: server.url, artifacts: tmpdir(), settle: { budgetMs: 100, quietMs: 5 },
      platform: {
        ...fixturePhone, surface: 'android', parse: fromAndroid,
        capabilities(choice) { calls.push('session ' + choice?.ordinal); return {}; },
        async restart(_, choice) { calls.push('restart ' + choice?.ordinal); },
        locator(name) { calls.push(name); return fixturePhone.locator(name); },
      },
    }));
    assert.deepEqual(calls, ['session 1', 'restart 1']);
    assert.equal(result?.outcome.cause, 'environment-incomplete');
    assert.deepEqual(result?.controlVerdicts, ['blocked']);
  }
});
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
    assert.ok(server.sources() > 6);
    assert.doesNotMatch(detail, /transfer.reversed/);
    assert.ok(!detail.includes('Reading the ledger'), `the loading screen was judged: ${detail}`);
    assert.match(detail, /had stopped changing, so it was judged finished\.$/);
  } finally {
    server.close();
  }
});

for (const last of ['transfer.posted', 'pending']) test(`a phone screen that never stops changing is judged on its last read, which shows ${last}`, async (t) => {
  // The fourth read uses up the budget. It alone can satisfy the expectation.
  let n = 0;
  t.mock.method(Date, 'now', () => n < 4 ? 0 : 300);
  const { createServer } = await import('node:http');
  const server = createServer((req, res) => {
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' })
      .end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') return answer({ sessionId: 'fixture' });
    // Still for two reads, so the first look settles on the loading screen,
    // then moving forever.
    if (req.url === '/session/fixture/source') {
      n++;
      return answer(n <= 2 ? PHONE_LOADING : iosScreen('Journal', `Tick ${n}`, n === 4 ? last : 'pending'));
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
    assert.equal(verdict, last === 'pending' ? 'fail' : 'pass', detail);
    if (last === 'pending') assert.match(detail, /The screen was still changing when it was judged/);
    assert.equal(n, 4);
    assert.doesNotMatch(detail, /Tick|pending/);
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

test('on a phone a planner never taps what the task forbids', async () => {
  const { createServer } = await import('node:http');
  let tapped = false;
  const server = createServer((req, res) => {
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') return answer({ sessionId: 'fixture' });
    if (req.url === '/session/fixture/element') return answer({ 'element-6066-11e4-a52e-4f735466cecf': 'pay' });
    if (req.url === '/session/fixture/element/pay/click') { tapped = true; return answer(null); }
    if (req.url === '/session/fixture/source') return answer(iosScreen('Journal', '3000 entries').replace('</XCUIElementTypeWindow>',
      '<XCUIElementTypeButton type="XCUIElementTypeButton" name="Pay now" label="Pay now" enabled="true" x="16" y="400" width="200" height="44" index="9"/></XCUIElementTypeWindow>'));
    return answer(null);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const results = await runMobile({
      platform: fixturePhone, serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')), settle: { budgetMs: 300, quietMs: 10 },
      planner: { async next() { return { kind: 'click', control: /^Pay now$/i, why: 'a model said so' }; } },
      workflows: [{ ...READ_ON_PHONE, description: 'Look at the journal. Do not pay.', maxSteps: 2 }],
    });
    assert.equal(tapped, false);
    assert.equal(results[0]!.outcome.verdict, 'blocked', results[0]!.outcome.detail);
    assert.match(results[0]!.outcome.detail, /"Pay now" was not pressed/);
    const configured = await runMobile({
      platform: fixturePhone, serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')), settle: { budgetMs: 300, quietMs: 10 },
      workflows: [{ ...READ_ON_PHONE, control: 'Pay now', description: 'Look at the journal. Do not press Pay now.', maxSteps: 2 }],
    });
    assert.equal(tapped, false);
    assert.equal(configured[0]!.outcome.verdict, 'blocked', configured[0]!.outcome.detail);
    assert.match(configured[0]!.outcome.detail, /"Pay now" was not pressed/);
  } finally {
    server.close();
  }
});

test('on a phone a planner never taps a second control that deletes', async () => {
  const { createServer } = await import('node:http');
  const taps: string[] = [];
  const labels = ['Continue', 'Delete account'];
  const planned = [...labels];
  const server = createServer((req, res) => {
    const answer = (value: unknown) => res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({ value }));
    if (req.url === '/status') return answer({ ready: true });
    if (req.url === '/session') return answer({ sessionId: 'fixture' });
    if (req.url === '/session/fixture/element') return answer({ 'element-6066-11e4-a52e-4f735466cecf': 'it' });
    if (req.url === '/session/fixture/element/it/click') { taps.push(labels[taps.length]!); return answer(null); }
    if (req.url === '/session/fixture/source') return answer(iosScreen('Journal', `${taps.length} entries`).replace('</XCUIElementTypeWindow>',
      `<XCUIElementTypeButton type="XCUIElementTypeButton" name="${labels[taps.length]}" label="${labels[taps.length]}" enabled="true" x="16" y="400" width="200" height="44" index="9"/></XCUIElementTypeWindow>`));
    return answer(null);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));
  try {
    const results = await runMobile({
      platform: fixturePhone, serverURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')), settle: { budgetMs: 300, quietMs: 10 },
      planner: { async next() { return { kind: 'click', control: new RegExp(`^${planned.shift()}$`, 'i'), why: 'a model said so' }; } },
      workflows: [{ ...READ_ON_PHONE, description: 'Press Continue.', maxSteps: 3 }],
    });
    assert.deepEqual(taps, ['Continue']);
    assert.equal(results[0]!.outcome.verdict, 'blocked', results[0]!.outcome.detail);
    assert.match(results[0]!.outcome.detail, /"Delete account" was not pressed/);
  } finally {
    server.close();
  }
});

test('a recorder gets twenty seconds to exit before its video is discarded', async (ctx) => {
  ctx.mock.timers.enable({ apis: ['setTimeout'] });
  const child = new ChildProcess();
  const kill = ctx.mock.method(child, 'kill', () => true);
  const waiting = recorderExited(child);
  ctx.mock.timers.tick(19_999);
  assert.equal(kill.mock.callCount(), 0);
  ctx.mock.timers.tick(1);
  assert.equal(await waiting, false);
  assert.deepEqual(kill.mock.calls[0]?.arguments, ['SIGKILL']);
  child.emit('exit');
  const normal = recorderExited(child);
  child.emit('exit');
  assert.equal(await normal, true);
  assert.equal(kill.mock.callCount(), 1);
});

test('the recording index can follow a 64-bit sample box', async () => {
  const path = join(mkdtempSync(join(tmpdir(), 'af-mob-')), 'extended.mp4');
  const header = Buffer.alloc(16);
  header.writeUInt32BE(1);
  header.write('mdat', 4);
  header.writeBigUInt64BE(20n, 8);
  writeFileSync(path, Buffer.concat([header, Buffer.alloc(4), boxes(['moov', Buffer.alloc(0)])]));
  assert.equal(await isPlayable(path), true);
  writeFileSync(path, header.subarray(0, 12));
  assert.equal(await isPlayable(path), false);
  header.writeBigUInt64BE(2n ** 63n, 8);
  writeFileSync(path, header);
  assert.equal(await isPlayable(path), false);
});

test('Android picks only a ready emulator and never guesses between two', () => {
  const phone = { serial: 'phone', state: 'device' };
  const offline = { serial: 'emulator-5556', state: 'offline' };
  const ready = { serial: 'emulator-5554', state: 'device' };
  assert.equal(emulatorSerial([phone, offline]), undefined);
  assert.throws(() => emulatorSerial([phone, ready], phone.serial), /mobile.device/);
  assert.equal(emulatorSerial([phone, offline, ready]), ready.serial);
  const both = [ready, { ...offline, state: 'device' }];
  assert.throws(() => emulatorSerial(both), /mobile.device/);
  assert.equal(emulatorSerial(both, offline.serial), offline.serial);
});

test('Appium disappearing on replay retains a blocked result and the first difference', async t => {
  const { DecisionPath } = await import('../src/decisions.ts');
  const { rmSync } = await import('node:fs');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-appium-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  const workflow = { name: 'read', description: 'Read the receipt.', expect: ['"Saved"'] };
  for (const platform of [
    androidPlatform({ serial: 'nonesuch', appPackage: 'dev.antifailure.probe' }),
    iosPlatform(iosTargetFor('UDID', { id: 'com.example.ledger' })),
  ]) {
    const saved = new DecisionPath();
    saved.platform(platform.surface, 'goal', workflow.name, undefined, workflow.expect, true);
    const path = new DecisionPath(saved.events);
    const results = await runMobile({
      platform, path, artifacts, serverURL: 'http://127.0.0.1:1', workflows: [workflow],
    });
    assert.equal(results.length, 1);
    checkSetup(results[0]!.outcome, /Appium/);
    assert.ok(path.different);
    assert.equal(path.events.length, 1);
    assert.deepEqual(path.events, path.observed);
    assert.match(path.events[0]!, /^platform appium-unavailable /);
  }
});

test('a missing named opening button blocks a written phone task', async () => {
  const { DecisionPath } = await import('../src/decisions.ts');
  const path = new DecisionPath();
  const server = await appium(0, PHONE_LOADING, phoneJournal('other'));
  try {
    const [result] = await runMobile({
      platform: fixturePhone, serverURL: server.url, artifacts: mkdtempSync(join(tmpdir(), 'af-mob-')),
      path, workflows: [{ ...READ_ON_PHONE, description: 'Press Save.' }],
    });
    assert.equal(result!.outcome.verdict, 'blocked');
    assert.match(path.events.at(-1)!, /^platform missing-control [a-f0-9]{64}$/);
  } finally {
    server.close();
  }
});
