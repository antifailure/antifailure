// A model call is paid for whether or not its answer can be used, so a call
// must leave room for the answer, and an answer that came back empty must say
// why rather than quote nothing.
//
// callModel is driven over real HTTP against a local server that answers the
// way each provider does, so what is checked is the request body the runner
// sends and the response body it reads, with no key and no network.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type IncomingMessage } from 'node:http';
import type { AddressInfo } from 'node:net';
import {
  callModel, DEFAULT_MAX_TOKENS, ModelPlanner, type Completion, type ModelConfig,
} from '../src/model.ts';
import type { Snapshot, Workflow } from '../src/workflow.ts';

interface Provider {
  readonly url: string;
  readonly requests: Record<string, unknown>[];
  close(): Promise<void>;
}

async function provider(answer: unknown): Promise<Provider> {
  const requests: Record<string, unknown>[] = [];
  const server = createServer(async (req: IncomingMessage, res) => {
    let raw = '';
    for await (const chunk of req) raw += chunk;
    requests.push(JSON.parse(raw) as Record<string, unknown>);
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify(answer));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address() as AddressInfo;
  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

const workflow: Workflow = {
  name: 'subscribe',
  description: 'Choose a paid plan and complete checkout.',
  expect: ['The account shows the paid plan.'],
};

const snapshot: Snapshot = {
  url: 'https://app.test/pricing',
  title: 'Pricing',
  fields: [],
  controls: ['Choose Pro', 'Back'],
  submits: [],
  unnamed: 0,
  text: 'Pricing. Free or Pro.',
};

const USAGE = { input_tokens: 900, output_tokens: 4096 };

test('a call asks for room to think as well as to answer', async () => {
  // At 512 a model that thinks first could spend the whole allowance on
  // thinking. The allowance is only a ceiling: what is billed is what is
  // written, so a larger one costs nothing unless it is used.
  assert.ok(DEFAULT_MAX_TOKENS >= 4096);
  for (const kind of ['anthropic', 'openai'] as const) {
    const p = await provider(kind === 'anthropic'
      ? { content: [{ type: 'text', text: '{}' }], stop_reason: 'end_turn' }
      : { choices: [{ message: { content: '{}' }, finish_reason: 'stop' }] });
    try {
      await callModel('Which control?', { provider: kind, apiKey: 'not-a-real-key', model: 'm', baseURL: p.url });
      assert.equal(p.requests[0]!.max_tokens, DEFAULT_MAX_TOKENS, kind);
    } finally {
      await p.close();
    }
  }
});

test('a configured allowance is the one sent', async () => {
  const p = await provider({ content: [{ type: 'text', text: '{}' }], stop_reason: 'end_turn' });
  try {
    await callModel('Which control?', {
      provider: 'anthropic', apiKey: 'not-a-real-key', model: 'm', baseURL: p.url, maxTokens: 900,
    });
    assert.equal(p.requests[0]!.max_tokens, 900);
  } finally {
    await p.close();
  }
});

test('an answer that thought and then ran out says it ran out, not nothing', async () => {
  // The shape a thinking model returns when the allowance ends inside its
  // thinking: a thinking block, no text block, and stop_reason max_tokens.
  const p = await provider({
    content: [{ type: 'thinking', thinking: '', signature: 'c2ln' }],
    stop_reason: 'max_tokens',
    usage: USAGE,
  });
  try {
    const config: ModelConfig = { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'm', baseURL: p.url };
    const completed = await callModel('Which control?', config) as Completion;
    assert.equal(completed.text, '', 'a thinking block is not the answer');
    assert.equal(completed.stopped, 'max_tokens');
    assert.equal(completed.usage?.outputTokens, 4096, 'what it cost is still reported');

    const action = await new ModelPlanner(config).next(workflow, snapshot, []);
    assert.equal(action.kind, 'stuck');
    assert.match(action.why, new RegExp(`whole allowance of ${DEFAULT_MAX_TOKENS} output tokens`));
    assert.match(action.why, /Thinking is spent from the same allowance/);
    assert.doesNotMatch(action.why, /did not answer with an action: $/);
  } finally {
    await p.close();
  }
});

test('an answer the provider stopped for length says so for OpenAI too', async () => {
  const p = await provider({ choices: [{ message: { content: '' }, finish_reason: 'length' }] });
  try {
    const config: ModelConfig = { provider: 'openai', apiKey: 'not-a-real-key', model: 'm', baseURL: p.url, maxTokens: 300 };
    const action = await new ModelPlanner(config).next(workflow, snapshot, []);
    assert.equal(action.kind, 'stuck');
    assert.match(action.why, /whole allowance of 300 output tokens/);
  } finally {
    await p.close();
  }
});

test('a refusal is named as a refusal', async () => {
  const p = await provider({ content: [], stop_reason: 'refusal' });
  try {
    const config: ModelConfig = { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'm', baseURL: p.url };
    const action = await new ModelPlanner(config).next(workflow, snapshot, []);
    assert.equal(action.kind, 'stuck');
    assert.match(action.why, /declined to answer \(the provider stopped it with "refusal"\)/);
  } finally {
    await p.close();
  }
});

test('an ordinary answer carries no stop reason and still decides', async () => {
  const p = await provider({
    content: [
      { type: 'thinking', thinking: '', signature: 'c2ln' },
      { type: 'text', text: '{"action":"click","target":"Choose Pro","why":"the paid plan"}' },
    ],
    stop_reason: 'end_turn',
  });
  try {
    const config: ModelConfig = { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'm', baseURL: p.url };
    const completed = await callModel('Which control?', config) as Completion;
    assert.equal(completed.stopped, undefined);
    const action = await new ModelPlanner(config).next(workflow, snapshot, []);
    assert.equal(action.kind, 'click');
  } finally {
    await p.close();
  }
});

test('an answer that is not empty is still quoted, whatever stopped it', async () => {
  // A truncated answer that wrote something is shown as it was, because the
  // words are the evidence; the allowance message is for an empty one.
  const p = await provider({ content: [{ type: 'text', text: 'I think the best' }], stop_reason: 'max_tokens' });
  try {
    const config: ModelConfig = { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'm', baseURL: p.url };
    const action = await new ModelPlanner(config).next(workflow, snapshot, []);
    assert.equal(action.kind, 'stuck');
    assert.match(action.why, /did not answer with an action: I think the best/);
  } finally {
    await p.close();
  }
});
