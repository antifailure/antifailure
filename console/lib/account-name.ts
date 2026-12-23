/**
 * The name an operator page calls an account by when it has to name one, in a
 * heading, a list or a confirmation. Not in a reason written to the audit log:
 * that cannot be erased, so it names the account by its id.
 *
 * An account from SSO or SCIM has no GitHub login (migration 0014 made the
 * column nullable for them), and a page that put the login into a sentence
 * asked "Suspend null?" and wrote "while reviewing null" into the audit log.
 * Its email is never null and names it as surely.
 */
export function accountName(account: { githubLogin: string | null; email: string }): string {
  return account.githubLogin || account.email;
}
