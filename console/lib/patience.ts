/**
 * How long the console waits for an answer before it stops acting as if one is
 * about to come.
 *
 * One number for two decisions that have to agree. The frame waits this long
 * for the session before it says that this takes longer than usual, and a
 * placeholder waits this long before it stops holding back what is under it. The
 * second begins when the first is over, so a page can take both.
 *
 * It was three seconds for the placeholders. A busy control plane or a slow
 * line takes longer than that and does answer, and each such answer pushed
 * down cards that had just been shown: a quarter of the window on Saved tests.
 * The time after which an answer is not coming is the right one, and it is the
 * one the frame already had.
 */
export const PATIENCE_MS = 10_000;
