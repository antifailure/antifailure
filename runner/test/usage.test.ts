// Token usage accounting: what a call cost, what a meter adds up, and how two
// spans of usage are summed into the document the engine reads.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { usageFromResponse } from '../src/model.ts';
import { addUsage, type Usage, UsageMeter } from '../src/usage.ts';

const anthropic = (usage: Record<string, unknown> | undefined) =>
  usageFromResponse('anthropic', usage === undefined ? undefined : { usage });
const openai = (usage: Record<string, unknown> | undefined) =>
  usageFromResponse('openai', usage === undefined ? undefined : { usage });

test('usageFromResponse reads an Anthropic response', () => {
  // inputTokens is the total input processed: fresh tokens plus the tokens
  // the model read from a cache it created or read, each missing as zero.
  const got = anthropic({
    input_tokens: 1_000,
    output_tokens: 250,
    cache_creation_input_tokens: 100,
    cache_read_input_tokens: 50,
  });
  assert.ok(got);
  assert.equal(got.inputTokens, 1_150);
  assert.equal(got.outputTokens, 250);
});

test('usageFromResponse treats missing Anthropic cache fields as zero', () => {
  const got = anthropic({ input_tokens: 100, output_tokens: 50 });
  assert.ok(got);
  assert.equal(got.inputTokens, 100);
  assert.equal(got.outputTokens, 50);
});

test('usageFromResponse reads an OpenAI response', () => {
  const got = openai({ prompt_tokens: 1_200, completion_tokens: 340 });
  assert.ok(got);
  assert.equal(got.inputTokens, 1_200);
  assert.equal(got.outputTokens, 340);
});

test('usageFromResponse is undefined when the provider reported nothing', () => {
  // The usage field missing entirely: there is no usage object at all.
  assert.equal(anthropic(undefined), undefined);
  assert.equal(openai(undefined), undefined);
  // The usage object present but empty: every field is missing, each counts
  // as zero, so the call is reported at zero tokens, not mistaken for free.
  const empty = anthropic({});
  assert.ok(empty);
  assert.equal(empty.inputTokens, 0);
  assert.equal(empty.outputTokens, 0);
});

test('usageFromResponse is undefined for a non numeric usage object', () => {
  // The usage field is there but it is not an object: never NaN, never guess.
  assert.equal(usageFromResponse('anthropic', { usage: 'not an object' }), undefined);
  assert.equal(usageFromResponse('anthropic', { usage: [100, 50] }), undefined);
  assert.equal(usageFromResponse('anthropic', { usage: null }), undefined);
  assert.equal(usageFromResponse('openai', { usage: 42 }), undefined);
});

test('usageFromResponse never guesses at non numeric token fields', () => {
  // A provider that sends something unreadable reports zero for that field,
  // because a thrown decode must not blank the whole call.
  const got = anthropic({ input_tokens: 'lots', cache_read_input_tokens: null, output_tokens: undefined });
  assert.ok(got);
  assert.equal(got.inputTokens, 0);
  assert.equal(got.outputTokens, 0);
});

test('a meter is undefined until something calls the model', () => {
  const meter = new UsageMeter();
  assert.equal(meter.snapshot(), undefined);
});

test('a meter records provider calls with their usage', () => {
  const meter = new UsageMeter();
  meter.record({ inputTokens: 100, outputTokens: 50 }, 'provider');
  meter.record({ inputTokens: 50, outputTokens: 25 }, 'provider');
  const got = meter.snapshot();
  assert.ok(got);
  assert.equal(got.calls, 2);
  assert.equal(got.unreportedCalls, 0);
  assert.equal(got.inputTokens, 150);
  assert.equal(got.outputTokens, 75);
  assert.equal(got.source, 'provider');
});

test('a call with no usage figures is still a call, counted as unreported', () => {
  const meter = new UsageMeter();
  meter.record(undefined, 'provider');
  meter.record({ inputTokens: 10, outputTokens: 10 }, 'provider');
  const got = meter.snapshot();
  assert.ok(got);
  assert.equal(got.calls, 2);
  assert.equal(got.unreportedCalls, 1);
  assert.equal(got.inputTokens, 10);
  assert.equal(got.outputTokens, 10);
  assert.equal(got.source, 'provider');
});

test('a cassette replay run reads as cassette, not as spent money', () => {
  const meter = new UsageMeter();
  // An old recording returned nothing for what it cost: zero tokens, but it
  // was still a call and it came from the cassette.
  meter.record(undefined, 'cassette');
  meter.record(undefined, 'cassette');
  const got = meter.snapshot();
  assert.ok(got);
  assert.equal(got.calls, 2);
  assert.equal(got.unreportedCalls, 2);
  assert.equal(got.inputTokens, 0);
  assert.equal(got.outputTokens, 0);
  assert.equal(got.source, 'cassette');
});

test('sources mix when one span asked the model and replayed a cassette', () => {
  const meter = new UsageMeter();
  meter.record({ inputTokens: 100, outputTokens: 50 }, 'provider');
  meter.record(undefined, 'cassette');
  const got = meter.snapshot();
  assert.ok(got);
  assert.equal(got.calls, 2);
  assert.equal(got.source, 'mixed');

  const other = new UsageMeter();
  other.record(undefined, 'cassette');
  other.record({ inputTokens: 100, outputTokens: 50 }, 'provider');
  assert.equal(other.snapshot()!.source, 'mixed');
});

test('addUsage sums two usages and keeps one side alone', () => {
  const provider: Usage = {
    inputTokens: 100, outputTokens: 50, calls: 2, unreportedCalls: 0, source: 'provider',
  };
  const cassette: Usage = {
    inputTokens: 0, outputTokens: 0, calls: 1, unreportedCalls: 1, source: 'cassette',
  };

  assert.equal(addUsage(undefined, undefined), undefined);
  assert.equal(addUsage(provider, undefined), provider);
  assert.equal(addUsage(undefined, cassette), cassette);

  const same = addUsage(provider, {
    inputTokens: 100, outputTokens: 50, calls: 2, unreportedCalls: 0, source: 'provider',
  });
  assert.ok(same);
  assert.equal(same.inputTokens, 200);
  assert.equal(same.calls, 4);
  assert.equal(same.source, 'provider');

  const mixed = addUsage(provider, cassette);
  assert.ok(mixed);
  assert.equal(mixed.inputTokens, 100);
  assert.equal(mixed.outputTokens, 50);
  assert.equal(mixed.calls, 3);
  assert.equal(mixed.unreportedCalls, 1);
  assert.equal(mixed.source, 'mixed');
});

