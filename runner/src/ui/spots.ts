// How many faults of one kind a page has, and which of them are one fault in a list.
//
// Where a thing stands moves with every card and every row that is added above it, so
// no position is held against another build. What is held is how many there are in one
// look at a page. The rows of a list are drawn by one piece of code: when every row has
// the fault, it is one fault, however many rows there are that day.

import { same } from './asked.ts';

/** Spot is one thing on a page. where is its CSS path. */
export interface Spot { readonly name: string; readonly where: string }
/** Many is how often one fault shows in one look at a page. */
export interface Many {
  readonly times: number;
  /** lists is how many faults that is when the rows of a list count as one. */
  readonly lists: number;
  /** whole is whether every row of those lists has it, or more than three rows. */
  readonly whole: boolean;
}

/** STEP takes the place among its neighbours from one step of a path. */
const STEP = /:nth-of-type\(\d+\)|\d+/g;
const ROW = /^(?:tr|li)\b/;
const tally = (all: readonly string[]): Map<string, number> => { const n = new Map<string, number>(); for (const x of all) n.set(x, (n.get(x) ?? 0) + 1); return n; };

/** rowless is the path of a thing without which row it is in, for things whose paths
 *  differ only in places. The rows are what a table or a list calls so, and otherwise the
 *  boxes that most of them stand in alike. Things side by side in one box are no rows. */
function rowless(all: readonly string[]): (where: string) => string {
  const steps = all[0]!.split(' > '); const rows = steps.flatMap((s, i) => (ROW.test(s) ? [i] : []));
  const levels = rows.length > 0 ? rows : steps.flatMap((s, i) => (i < steps.length - 1 || /^#.*\d/.test(s) ? [i] : []));
  const ways = levels.map((at) => (where: string) => where.split(' > ').map((s, i) => (i === at ? s.replace(STEP, '') : s)).join(' > '));
  const left = (way: (where: string) => string) => new Set(all.map(way)).size;
  return ways.length === 0 ? (where) => where : ways.reduce((best, way) => (left(way) < left(best) ? way : best));
}

/** howMany counts one fault. mine are the things that have it, and like are all things of
 *  that sort on the page, with it or without. */
export function howMany(times: number, mine: readonly string[], like: readonly string[]): Many {
  const way = rowless(mine); const there = tally(like.map(way)); const lists = tally(mine.map(way));
  return { times, lists: lists.size, whole: [...lists].every(([path, n]) => n > 3 || (n === there.get(path) && (n > 1 || path.split(' > ').some((s) => ROW.test(s))))) };
}

/** partsOfAll is each thing as a part of one finding: its name, and its place without
 *  numbers. Rows that each have a name of their own are one part, which holds the names. */
export function partsOfAll(all: readonly Spot[]): string[] {
  const places = new Map<string, Spot[]>(); for (const s of all) { const at = same(s.where); places.set(at, [...(places.get(at) ?? []), s]); }
  return [...new Set([...places].flatMap(([at, here]) => {
    const way = rowless(here.map((s) => s.where)); let lists = 0;
    return [...new Set(here.map((s) => way(s.where)))].map((path) => {
      const names = [...new Set(here.filter((s) => way(s.where) === path).map((s) => s.name))];
      return names.length === 1 ? `${names[0]}\n${at}` : [`rows ${at}${' and more'.repeat(lists++)}`, ...names].join('\n');
    });
  }))];
}

/** others names what a finding stands for beside the first, for the person who reads it. */
export function others(all: readonly Spot[]): string {
  const names = [...new Set(all.map((s) => s.name))].slice(1); if (names.length === 0) return '';
  return ` The same is true of ${names.slice(0, 4).map((n) => `"${n}"`).join(', ')}${names.length > 4 ? ` and ${names.length - 4} more` : ''}.`;
}
