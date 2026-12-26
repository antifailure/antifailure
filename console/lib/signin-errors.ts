/**
 * What the email sign-in form says when a link could not be sent.
 *
 * In a file with no imports for the reason lib/wire.ts gives: the console's
 * unit tests run under plain `node --test`, which cannot load a module that
 * pulls in React or the `@/` alias.
 *
 * WHY THREE ANSWERS AND NOT ONE. The form used to say "Could not send a link
 * just now. Try again." for every failure, and for a rate limit that is the
 * wrong instruction: pressing Send again at once is the one thing that keeps
 * the limiter closed. The limiter counts per client address, so everybody
 * behind one office network shares it, and the sentence says "this network"
 * rather than blaming the address that was typed.
 *
 * None of the three says anything about the address. The control plane gives
 * the same answer for an address with an account and one without, and so does
 * this: a 429 is about who is asking, never about whom they asked for.
 */

/** The shape of the error the console's API client throws, read structurally
 *  so this file needs no import. */
interface Refusal {
  status?: unknown;
  retryAfterSeconds?: unknown;
}

export interface SendFailure {
  /** The sentence shown under the field. */
  message: string;
  /** How long Send stays disabled, in seconds. Zero when nothing asked for a
   *  wait, so the button is usable again straight away. */
  waitSeconds: number;
}

/** An hour. The limiter's own answer is a few seconds; this only stops a
 *  nonsense header from disabling the button for the rest of the day. */
const LONGEST_WAIT = 3600;

export const SEND_FAILED = "Could not send a link just now. Try again.";
export const UNREACHABLE =
  "Could not reach the control plane to send a link. Check your connection and try again.";

export function sendFailure(error: unknown): SendFailure {
  const refusal = (typeof error === "object" && error !== null ? error : {}) as Refusal;
  const status = typeof refusal.status === "number" ? refusal.status : null;

  if (status === 429) {
    const raw = refusal.retryAfterSeconds;
    if (typeof raw === "number" && Number.isFinite(raw) && raw > 0) {
      const seconds = Math.min(Math.ceil(raw), LONGEST_WAIT);
      return {
        message: `Too many sign-in requests from this network. Wait about ${seconds} ${
          seconds === 1 ? "second" : "seconds"
        } and send again.`,
        waitSeconds: seconds,
      };
    }
    return {
      message: "Too many sign-in requests from this network. Wait a minute and send again.",
      waitSeconds: 0,
    };
  }

  // A fetch that never reached the control plane rejects with a TypeError,
  // and the console's own wrapper for one carries status 0.
  if (status === 0 || (status === null && error instanceof TypeError)) {
    return { message: UNREACHABLE, waitSeconds: 0 };
  }

  // Ours, not theirs. Telling somebody their link is on the way when it is not
  // is the one answer worth distinguishing.
  return { message: SEND_FAILED, waitSeconds: 0 };
}
