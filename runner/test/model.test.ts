import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  ModelPlanner, parseDecision, prompt, fromEnvironment, type ModelConfig, type Complete,
} from '../src/model.ts';
import { UsageMeter } from '../src/usage.ts';
import { DeterministicPlanner, freshIdentity, type Snapshot, type Workflow } from '../src/workflow.ts';

const config: ModelConfig = { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'test' };

const workflow: Workflow = {
  name: 'subscribe',
  description: 'Choose a paid plan and complete checkout.',
  expect: ['The account shows the paid plan.'],
};

const snapshot: Snapshot = {
  url: 'https://app.test/pricing',
  title: 'Pricing',
  fields: [{ name: 'Card number', type: 'text', filled: false, required: false }],
  controls: ['Choose Pro', 'Back'],
  submits: [],
  unnamed: 0,
  text: 'Pricing. Free or Pro.',
};

function answering(text: string) {
  return async () => text;
}

test('it refuses a control that is not on the page', async () => {
  // A click on the wrong control produces a result that looks like an
  // application failure and is not one, so a name the page does not have is
  // refused rather than approximated.
  const planner = new ModelPlanner(config, answering('{"action":"click","target":"Buy now","why":"go"}'));
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'stuck');
  assert.match(action.why, /"Buy now", which is not on this page/);
  assert.match(action.why, /Choose Pro/, 'it says what is there instead');
});

test('it refuses a field that is not on the page', async () => {
  const planner = new ModelPlanner(config, answering('{"action":"fill","target":"CVC","value":"123","why":"x"}'));
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'stuck');
  assert.match(action.why, /not a field on this page/);
});

test('a model can tick a checkbox without typing into it', async () => {
  const planner = new ModelPlanner(config, answering('{"action":"fill","target":"Accept terms","value":"true","why":"Agree"}'));
  const action = await planner.next(workflow, {
    ...snapshot, fields: [{ name: 'Accept terms', type: 'checkbox', filled: false, required: true }],
  }, []);
  assert.equal(action.kind, 'check');
});

test('it carries out an action the page actually offers', async () => {
  const planner = new ModelPlanner(config, answering('{"action":"click","target":"Choose Pro","why":"the paid plan"}'));
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'click');
  assert.ok(action.kind === 'click' && action.control.test('Choose Pro'));
});

test('an unreachable model falls back rather than failing the workflow', async () => {
  // A model that cannot be reached is not evidence about the application.
  const failing = async () => { throw new Error('connection refused'); };
  const planner = new ModelPlanner(config, failing, new DeterministicPlanner(freshIdentity('t')));
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'fill', 'the deterministic planner took over');
});

test('an unreachable model with no fallback is stuck, which is blocked', async () => {
  const failing = async () => { throw new Error('connection refused'); };
  const planner = new ModelPlanner(config, failing);
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'stuck');
  assert.match(action.why, /The provider did not answer/);
});

test('a page that shows what is quoted never reaches the model, and any other sentence is read', async () => {
  // Every request not made is a second and a fraction of a cent nobody spends.
  const text = 'The account shows the paid plan.';
  let calls = 0;
  const planner = new ModelPlanner(config, async () => { calls += 1; return '{}'; });
  const quoted = await planner.next({ ...workflow, expect: [`"${text}"`] }, { ...snapshot, text }, []);
  assert.equal(quoted.kind, 'done');
  assert.equal(calls, 0);
  // The words alone are no pass: a stranger can write them, so they are read, and
  // an answer without evidence finishes nothing.
  assert.notEqual((await planner.next(workflow, { ...snapshot, text }, [])).kind, 'done');
  assert.ok(calls > 0);
});

test('it reads JSON out of prose and out of a code fence', () => {
  // A model wraps its answer often enough that refusing it would waste a step.
  assert.equal(parseDecision('Sure! {"action":"done","why":"finished"}')?.action, 'done');
  assert.equal(parseDecision('```json\n{"action":"stuck","why":"nothing"}\n```')?.action, 'stuck');
  assert.equal(parseDecision('{"action":"click","target":"Go","why":"x"}')?.target, 'Go');
});

test('anything without a usable action is no decision at all', () => {
  assert.equal(parseDecision('I think you should click the button'), undefined);
  assert.equal(parseDecision('{"thinking":"hmm"}'), undefined);
  assert.equal(parseDecision('{"action":"delete_everything","why":"x"}'), undefined);
  assert.equal(parseDecision(''), undefined);
});

test('the prompt carries the accessibility snapshot and no markup', () => {
  // No HTML, no cookies, no storage. What a person navigating with a screen
  // reader gets is enough to decide from, and it keeps whatever is in the DOM
  // out of somebody else's logs.
  const text = prompt(workflow, snapshot, []);
  assert.match(text, /Choose a paid plan/);
  assert.match(text, /- Card number \(text\)/);
  assert.match(text, /- Choose Pro/);
  assert.match(text, /example\.test/, 'it is told which test data to use');
  assert.ok(!/</.test(text.replace(/[<>]/g, (m) => (m === '<' ? '<' : '>')).replace(/<exact[^>]*>|<what to type>|<one sentence>|<why[^>]*>/g, '')),
    'no markup leaks into the prompt');
});

test('a key is read from the environment, and no key is not an error', () => {
  assert.equal(fromEnvironment({}), undefined, 'no key is the normal case');
  const anthropic = fromEnvironment({ ANTHROPIC_API_KEY: 'k' });
  assert.equal(anthropic?.provider, 'anthropic');
  const openai = fromEnvironment({ OPENAI_API_KEY: 'k' });
  assert.equal(openai?.provider, 'openai');
  const pinned = fromEnvironment({ ANTHROPIC_API_KEY: 'k', AF_MODEL: 'claude-opus-5' });
  assert.equal(pinned?.model, 'claude-opus-5');
});

test('a Completion answer reports its usage to the meter', async () => {
  // The meter belongs to the workflow, so every call the planner makes is
  // charged to it: tokens, calls, and where the answer came from.
  const meter = new UsageMeter();
  let calls = 0;
  const complete: Complete = async () => {
    calls += 1;
    return {
      text: '{"action":"click","target":"Choose Pro","why":"the paid plan"}',
      usage: { inputTokens: 100, outputTokens: 50 },
      from: 'provider',
    };
  };
  const planner = new ModelPlanner(config, complete, undefined, undefined, meter);
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'click');
  assert.equal(calls, 1);
  const usage = meter.snapshot();
  assert.ok(usage);
  assert.equal(usage.calls, 1);
  assert.equal(usage.inputTokens, 100);
  assert.equal(usage.outputTokens, 50);
  assert.equal(usage.unreportedCalls, 0);
  assert.equal(usage.source, 'provider');
});

test('a bare string answer reports an unreported call to the meter', async () => {
  // A string answer carries no usage figures. The call still happened, so it
  // is counted as unreported at zero tokens rather than as a free call.
  const meter = new UsageMeter();
  const planner = new ModelPlanner(config, answering('{"action":"stuck","why":"x"}'), undefined, undefined, meter);
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'stuck');
  const usage = meter.snapshot();
  assert.ok(usage);
  assert.equal(usage.calls, 1);
  assert.equal(usage.unreportedCalls, 1);
  assert.equal(usage.inputTokens, 0);
  assert.equal(usage.outputTokens, 0);
  assert.equal(usage.source, 'provider');
});

test('a call that threw reports nothing to the meter', async () => {
  // A miss or an outage is not usage: the model never answered.
  const meter = new UsageMeter();
  const failing = async () => { throw new Error('connection refused'); };
  const planner = new ModelPlanner(config, failing, undefined, undefined, meter);
  const action = await planner.next(workflow, snapshot, []);
  assert.equal(action.kind, 'stuck', 'the deterministic planner took over');
  assert.equal(meter.snapshot(), undefined);
});
