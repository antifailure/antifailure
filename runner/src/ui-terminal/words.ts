// The words that say a program is about to do something real.

const REAL = `abort accept activate announce apply approve archive assign authorize ban bill blast block broadcast buy
cancel capture charge checkout chmod chown clean cleanup clear commit cordon cutover
deactivate debit decommission delete demote deploy deprovision deregister destroy detach disable disburse discard disconnect dispatch drain drop
eject email enforce enroll erase evict exec execute expire expunge
failover fire flush force forget fulfill gc go-live grant halt hire
import impersonate install invite invoice issue
kick kill launch live lock login logout
mail merge migrate mint nuke obliterate order overwrite
pay payout payroll post prod production promote provision prune publish purchase purge push
reap reassign reboot rebuild recall reclaim recreate redeploy redeem refund register reimburse reinstall reject release remit remove renew replace replay reprovision reset resize restart restore restrict revert revoke rm rmdir roll rollback rollout rotate
scale schedule seed sell send settle share ship shred shutdown shutoff signup sms spend squash start stop submit subscribe suspend swap sweep sync
tag-release teardown tear terminate text-message transfer trash trigger truncate tweet
unblock unban undeploy uninstall unlink unlock unpublish unregister unsubscribe update upgrade upload upsert vacuum
wipe wire withdraw yank zap del sign notify daemon reindex publication cancellation
`.split(/\s+/);
const WORDS: ReadonlySet<string> = new Set(REAL);
const forms = (w: string): string[] => [w, w.replace(/s$/, ''), w.replace(/es$/, ''), w.replace(/ies$/, 'y'), w.replace(/ied$/, 'y'), w.replace(/ing$/, ''), w.replace(/ing$/, 'e'), w.replace(/(.)\1ing$/, '$1'), w.replace(/ed$/, ''), w.replace(/d$/, ''), w.replace(/(.)\1ed$/, '$1'), w.replace(/(?:ion|or|er|al|ment)$/, ''), w.replace(/(?:ion|or|er|al)$/, 'e'), w.replace(/ation$/, 'e'), w.replace(/ation$/, ''), w.replace(/ication$/, 'y'), w.replace(/ption$/, 'be')];
/** closest is the word on the list that this one is a form of. */
export function closest(word: string): string | undefined {
  return forms(word).find((f) => f.length >= 2 && WORDS.has(f));
}
