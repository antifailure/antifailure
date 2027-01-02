/**
 * How the Members page names a member, keys their row, and whether it can act
 * on them.
 *
 * A member provisioned by SSO or SCIM has no GitHub account, so their
 * github_login is null (migration 0014 dropped NOT NULL for exactly this), and
 * so is their avatar. The page used to read the login as a string, and the
 * first such member threw on `.slice` and took the whole table down with it.
 */

export interface MemberIdentity {
  github_login: string | null;
  name: string | null;
  user_id: string;
}

/** The name the row shows: the GitHub login when there is one, which is the
 *  handle the rest of the console uses, then the account's own name. */
export function memberLabel(member: MemberIdentity): string {
  return member.github_login?.trim() || member.name || "Directory account";
}

/** Audit identifies directory accounts by ID, not by display name. */
export function memberDetail(member: MemberIdentity): string | null {
  const login = member.github_login?.trim();
  if (!login) return `Member ID: ${member.user_id}`;
  return member.name !== login ? member.name : null;
}

/** A key unique to the row. The login is not one: every directory account
 *  shares null. */
export function memberKey(member: MemberIdentity): string {
  return member.user_id;
}

/** The login members.setRole and members.remove take, or null when the member
 *  has none and those calls would be refused. Such a member's role and
 *  membership follow their identity provider. */
export function manageableLogin(member: MemberIdentity): string | null {
  return member.github_login === null || member.github_login === "" ? null : member.github_login;
}
