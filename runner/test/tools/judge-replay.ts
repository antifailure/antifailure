// node test/tools/judge-replay.ts ask SET.json OUT.jsonl [ANSWERS.jsonl]
// node test/tools/judge-replay.ts score SET.json ANSWERS.jsonl [SECOND.jsonl]
// Each answer line is { "id": "<request hash>", "answer": <model object or raw string> }.
// Repeat ask with cumulative answers until the output is empty. No provider is used.
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { ExpectationReader, contradiction, openQuestions, proof } from '../../src/expect.ts';
import { judge } from '../../src/workflow.ts';
import type { Complete } from '../../src/model.ts';

function answersFrom(path?: string): Map<string, string> {
  const answers = new Map<string, string>();
  if (!path) return answers;
  for (const line of readFileSync(path, 'utf8').split('\n')) {
    if (!line.trim()) continue;
    const { id, answer, text } = JSON.parse(line);
    const reply = answer ?? text;
    if (typeof id !== 'string' || reply == null || answers.has(id)) throw new Error('Invalid or duplicate answer');
    answers.set(id, typeof reply === 'string' ? reply : JSON.stringify(reply));
  }
  return answers;
}

async function main() {
  const [cmd, set, file, prior, ...extra] = process.argv.slice(2);
  if (!set || !file || extra.length || !(cmd === 'ask' || cmd === 'score')) {
    throw new Error('Use ask SET.json OUT.jsonl [ANSWERS.jsonl] or score SET.json ANSWERS.jsonl [SECOND.jsonl]');
  }
  if (cmd === 'ask' && [set, prior].some((path) => path && resolve(path) === resolve(file))) {
    throw new Error('Use a separate output file');
  }
  const rows = JSON.parse(readFileSync(set, 'utf8'));
  if (!Array.isArray(rows) || !rows.length) throw new Error('Expected a nonempty set');
  const answers = answersFrom(cmd === 'score' ? file : prior);
  if (cmd === 'score' && prior) {
    for (const [id, text] of answersFrom(prior)) {
      if (answers.has(id)) throw new Error('Duplicate answer ' + id);
      answers.set(id, text);
    }
  }
  const pending = new Map<string, string>();
  const counts = () => ({ met: 0, unclear: 0, failed: 0 });
  const result = { true: counts(), false: counts(), details: [] as { id: string; reason: string }[] };
  for (const { id: row, surface, sentence, text, truth } of rows) {
    if (![row, surface, sentence, text].every((s) => typeof s === 'string') || typeof truth !== 'boolean') {
      throw new Error('Invalid fixture row');
    }
    let missing: string | undefined;
    const complete: Complete = async (user) => {
      // Both provider adapters currently send a single user message.
      const request = { system: '', user, surface };
      const id = createHash('sha256').update(JSON.stringify(request)).digest('hex');
      const answer = answers.get(id);
      if (answer !== undefined) return answer;
      pending.set(id, JSON.stringify({ id, ...request }));
      missing = id;
      return '';
    };
    const reader = new ExpectationReader({ provider: 'openai', apiKey: '', model: 'offline' },
      complete);
    const local = surface === 'terminal' || surface === 'phone';
    const reading = local
      ? { judgement: judge(sentence, text), answers: [] } : await reader.read([sentence], text);
    // The reader catches provider failures. A missing recording is a failure
    // of the measurement and must stop it outside that catch.
    if (cmd === 'ask') continue;
    if (missing) throw new Error(`Missing answer ${missing} for ${row}`);
    const verdict = reading.judgement;
    result[truth ? 'true' : 'false'][verdict === 'unmet' ? 'failed' : verdict]++;
    if (verdict !== (truth ? 'met' : 'unmet')) {
      const reason = local ? 'Checked locally.' : verdict === 'unclear' ? openQuestions(reading)
        : verdict === 'met' ? proof(reading) : contradiction(reading) || 'The required quote was absent.';
      result.details.push({ id: row, reason });
    }
  }
  if (cmd === 'ask') writeFileSync(file, Array.from(pending.values(), (s) => s + '\n').join(''));
  else console.log(JSON.stringify(result));
}

main().catch((err) => { console.error(err.message); process.exitCode = 1; });
