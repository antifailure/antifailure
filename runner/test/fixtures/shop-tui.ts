import { cases } from '../platform-cases.ts';

if (!process.stdin.isTTY || !process.stdout.isTTY) throw new Error('Shop needs a terminal');
const menu = cases.filter(item => item.injectBug === (process.argv[2] === 'broken'));
process.stdin.setRawMode(true);
process.stdin.once('data', key => {
  const item = menu[Number(key.toString()) - 1];
  if (!item) throw new Error('Choose an item from the menu');
  process.stdin.pause();
  const answer = item.injectBug ? item.broken : item.expected;
  const column = process.stdout.columns - 24;
  process.stdout.write(`\x1b[2J\x1b[HSubmitted: ${item.action}\x1b[3;${column}H${answer}`);
});
console.log(`Shop at ${process.stdout.columns} columns`);
menu.forEach((item, i) => console.log(`${i + 1}. ${item.action}`));
