// Which members the Members page shows while a removal settles.
//
// Removing someone hides their row straight away, before the request answers,
// and puts it back if the request fails. Hiding it by login alone kept it
// hidden for good: the removal dialog says the next Sync from GitHub adds the
// person back when they are still in the GitHub organization, and when Sync
// did, the row stayed hidden until the page was reloaded by hand, so the
// table listed one person fewer than the organization had.
//
// So a row is hidden only in the list it was removed from. Every fetch gives
// the page a new list, and the reload that follows a removal, or a Sync, is a
// newer list, which shows whoever it holds.

export type Removed<T> = ReadonlyMap<string, readonly T[]>;

/** `rows` without anybody removed from this very list. */
export function withoutRemoved<T extends { github_login: string }>(rows: readonly T[], removed: Removed<T>): T[] {
  return rows.filter((m) => removed.get(m.github_login) !== rows);
}
