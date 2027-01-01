import { test } from 'node:test';
import assert from 'node:assert/strict';
import { app, asked, inspect, look, type Version } from './ui_refused_app.ts';

for (const script of [false, true]) {
  const kind = script ? 'a form sent by a script' : 'a whole page form';
  test(`${kind}: only what the old version was seen to refuse is new`, { timeout: 600_000 }, async () => {
    const { r } = await look('takes', { script }); const taken = r.taken ?? [];
    assert.deepEqual(taken.map((t) => [t.kind, t.control]), [['no_longer_refused', 'Email']]);
    assert.match(taken[0]!.detail, script ? /^"!" was typed into "Email" and sent with "Save", and the page took it and said "Saved"\.$/ : /^"!" was typed into "Email" and sent with "Save", and the page took it/);
    assert.deepEqual(taken[0]!.reproduction, ['Open /new', 'Type "!" into "Email"', 'Press "Save"']);
    const want: Record<Exclude<Version, never>, string> = {
      refuses: 'not seen', 'says so with 200': 'not seen', takes: 'seen',
      error: 'no answer', hangs: 'no answer', limit: 'no answer', 'signed out': 'no answer', 'only broken': 'no answer', 'refuses all': 'no answer',
      'no field': 'no answer', 'no form': 'no answer', 'page is gone': 'no answer', 'page refuses': 'no answer', 'cleans it': 'no answer',
      // A whole page that comes back with words nobody knows is a page that went on.
      'accepted, and says error': script ? 'no answer' : 'seen', 'leads elsewhere': script ? 'no answer' : 'seen',
      'accepted, and answers a failure': script ? 'no answer' : 'seen', 'refuses once': 'no answer',
    };
    const saw = await Promise.all((Object.keys(want) as Version[]).map(async (old) => [old, (await asked(old, { script }, taken))[0]] as const));
    for (const [old, a] of saw) console.log(`CELL ${kind} | old ${old} | new takes | ${a?.answer} | ${a?.why}`);
    assert.deepEqual(Object.fromEntries(saw.map(([old, a]) => [old, a?.answer])), want);
    assert.equal(saw[0]![1]!.why, 'the version before this change refused it and said "Enter a valid email address"');
    // A server that is not there at all.
    const gone = await app('refuses', { script }); gone.close();
    const none = (await inspect(gone.url, { refusals: [{ key: 'k', ask: taken[0]!.ask }], maxMs: 20_000 })).answers;
    console.log(`CELL ${kind} | old cannot be asked | new takes | ${none?.[0]?.answer}`);
    assert.equal(none?.[0]?.answer, 'no answer');
  });
  test(`${kind}: a change that did not clearly take it asks nothing`, { timeout: 600_000 }, async () => {
    const news: Version[] = ['refuses', 'says so with 200', 'error', 'hangs', 'limit', 'signed out', 'only broken', 'refuses all', 'no form', 'page refuses', 'cleans it', 'accepted, and says error', 'leads elsewhere', ...(script ? ['accepted, and answers a failure'] as const : [])];
    const saw = await Promise.all(news.map(async (v) => [v, (await look(v, { script })).r.taken] as const));
    for (const [v, t] of saw) console.log(`CELL ${kind} | any old | new ${v} | ${t ? `${t.length} asked` : 'nothing asked'}`);
    assert.deepEqual(saw.filter(([, t]) => t !== undefined).map(([v]) => v), []);
  });
}
