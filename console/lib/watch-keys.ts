/**
 * Whether a keydown belongs to the watch wall's keyboard model (the arrows,
 * Escape and 1 to 9) or to something else.
 *
 * The wall listens on the whole window, so it hears every key on the page. A
 * key with a modifier held is a browser or system shortcut (Alt+Left is Back,
 * Cmd+Down is the end of the page, Cmd+1 is the first tab), a key typed into a
 * field is text, a key inside a dialog is the dialog's, and a key something
 * else already handled is theirs. None of those is the wall's to cancel.
 */
export interface WallKey {
  key: string;
  altKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  defaultPrevented: boolean;
  /** The key was pressed in an input, textarea, select or editable element. */
  fromField: boolean;
  /** The key was pressed inside an open dialog. */
  fromDialog: boolean;
}

export function wallTakesKey(e: WallKey): boolean {
  if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey) return false;
  return !e.fromField && !e.fromDialog;
}
