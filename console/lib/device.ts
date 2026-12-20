// Which terminal request the device page may offer to approve.
//
// The page looks a code up, shows what that request asks for, and approves it
// by the code the lookup returned. The field stays editable after the lookup,
// and a lookup can answer after the field has changed, so the request in hand
// and the code on screen can disagree. A link such as /device?code=XXXX looks
// its code up by itself, and the page asks the reader to check that code
// against their terminal: a reader who then corrects the field to the code
// their own terminal printed, and presses Approve, would grant the link's
// request instead. So a request is offered only while it is for the code the
// reader is looking at.

/** Eight characters, without the dash, the way the field holds them. */
export function normaliseDeviceCode(raw: string): string {
  return raw.toUpperCase().replace(/[^A-Z0-9]/g, "").slice(0, 8);
}

/** The looked up request, or null when it is for a code other than `code`. */
export function requestForCode<T extends { userCode: string }>(pending: T | null, code: string): T | null {
  if (pending === null) return null;
  const asked = normaliseDeviceCode(code);
  return asked.length === 8 && normaliseDeviceCode(pending.userCode) === asked ? pending : null;
}
