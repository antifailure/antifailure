// TypeScript takes the same method written twice in one interface for two overloads and
// says nothing, so a merge that keeps both sides leaves a second copy nobody sees.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { globSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import ts from 'typescript';

function repeated(path: string, source: string): string[] {
  const out: string[] = [];
  const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true);
  const visit = (node: ts.Node): void => {
    if (ts.isInterfaceDeclaration(node) || ts.isTypeLiteralNode(node)) {
      const seen = new Set<string>();
      for (const member of node.members) {
        const text = member.getText(file).replace(/\s+/g, ' ').replace(/[;,]$/, '');
        if (seen.has(text)) out.push(`${path}: ${text}`);
        seen.add(text);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(file);
  return out;
}

test('no interface of the runner declares one member twice', () => {
  assert.equal(repeated('control.ts', 'interface A { a?(): void; b: 1; a?(): void }').length, 1, 'the check has to see one');
  const src = join(import.meta.dirname, '..', 'src');
  const files = globSync('**/*.ts', { cwd: src });
  assert.ok(files.length > 30, 'it has to read the sources');
  assert.deepEqual(files.flatMap((f) => repeated(f, readFileSync(join(src, f), 'utf8'))), []);
});
