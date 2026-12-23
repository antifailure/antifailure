/**
 * Whether a click on a modal <dialog> landed on its backdrop.
 *
 * The backdrop is the dialog's pseudo element, so a click on it reports the
 * dialog itself as its target. So does a click on any part of the dialog's own
 * box that no child covers, such as the space under a short form in a panel
 * that is the full height of the screen. The target says "the dialog or its
 * backdrop"; the position says which.
 */
export interface Box {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

export function isBackdropClick(onDialog: boolean, box: Box, x: number, y: number): boolean {
  if (!onDialog) return false;
  return x < box.left || x > box.right || y < box.top || y > box.bottom;
}
