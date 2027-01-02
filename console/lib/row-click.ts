/**
 * Whether a click somewhere in a table row is the row's to follow.
 *
 * The whole row opens what it lists, as a convenience for the mouse, and has a
 * link in its first cell. A click on a link or on a control inside the row is
 * that one's own. And a click with a key held asks the browser for a new tab, or
 * a new window, or a download, so the page it came from has to stay as it is.
 */
export interface RowClick {
  altKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  shiftKey: boolean;
  defaultPrevented: boolean;
  /** The click was on a link, a button or a field inside the row. */
  onControl: boolean;
}

/** What answers a click by itself, for closest(). */
export const ROW_CONTROLS = "a[href], button, input, select, textarea, label, summary";

export function rowTakesClick(e: RowClick): boolean {
  if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return false;
  return !e.onControl;
}
