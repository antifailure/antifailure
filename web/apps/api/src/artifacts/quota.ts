import type { Db } from '@antifailure/db'
import { resolveEntitlements } from '../entitlements.ts'
import { DEFAULT_PLAN, PLAN_QUOTAS } from '../limits.ts'
import { ArtifactRefusal, type UploadDeclaration } from './policy.ts'

const MiB = 1024 * 1024
const GiB = 1024 * MiB
/**
 * The most one organization may keep, retained, at once in Postgres.
 *
 * 256 MiB, because the bytes live in the control plane's own database, which
 * every organization shares. Production's is 64 GiB (database_storage_mb in
 * production.tfvars), and at the 2 GiB this started at, thirty two
 * organizations turning storage on would have filled it, with the runs,
 * events and audit log of every other organization in the same volume. At
 * 256 MiB that is two hundred and fifty six, and a run that fails keeps a
 * video, a trace and a screenshot per failed workflow, a few megabytes each,
 * so it is still dozens of failed runs per organization inside a thirty day
 * retention. AF_ARTIFACT_ORG_QUOTA_MIB changes it for an installation whose
 * database is sized for more; see artifactQuotaBytesFrom.
 */
export const DEFAULT_ORG_QUOTA_BYTES = 256 * MiB

interface Limit {
  quotaBytes: number
  limitFrom: 'operator' | 'plan' | 'store'
}

/**
 * How much an organization may keep, and who decided it.
 *
 * The number an operator set wins. Without one it is what the plan promises,
 * with every override, and in Postgres never more than the default above.
 * The upload asks twice and the settings page once, so the three cannot differ.
 */
export async function recordingLimit(
  db: Db, now: Date, orgId: string, plan: string, backend: string, operatorBytes?: number,
): Promise<Limit> {
  if (operatorBytes !== undefined) return { quotaBytes: operatorBytes, limitFrom: 'operator' }
  // The same space is shared by every member and repository.
  const grants = await resolveEntitlements(db, now, { orgId, plan })
  const grant = grants.get('artifactGigabytes')
  if (typeof grant?.value !== 'number') throw new Error('Missing recording entitlement.')
  const quotaBytes = Math.floor(grant.value * GiB)
  if (backend !== 'files' && quotaBytes > DEFAULT_ORG_QUOTA_BYTES) {
    return { quotaBytes: DEFAULT_ORG_QUOTA_BYTES, limitFrom: 'store' }
  }
  return { quotaBytes, limitFrom: grant.source === 'plan' ? 'plan' : 'operator' }
}

function size(bytes: number): string {
  const unit = bytes < GiB ? MiB : GiB
  return `${Number((bytes / unit).toFixed(1))} ${unit === MiB ? 'MB' : 'GB'}`
}

export interface Usage extends Record<string, unknown> {
  plan: string
  used: string
  used_by_passed: string
  next_expiry: Date | string | null
  next_passed_expiry: Date | string | null
}

/**
 * Refuses a file there is no room for, in words the engine shows to a person.
 *
 * What passed may take half. Most runs pass, so without a limit of their own
 * they fill the storage, and the run that fails is the one whose video is
 * refused. An upload that does not say how its workflow ended has the whole
 * quota, which is what an af from before this sends.
 */
export function refuseOverQuota(limit: Limit, declared: UploadDeclaration, held: Usage): void {
  const total = Number(held.used)
  const withinTotal = total + declared.sizeBytes <= limit.quotaBytes
  // Only a workflow that passed can fill its half while the total still fits.
  if (withinTotal && !declared.passed) return
  const quota = withinTotal ? Math.floor(limit.quotaBytes / 2) : limit.quotaBytes
  const used = withinTotal ? Number(held.used_by_passed) : total
  if (used + declared.sizeBytes <= quota) return

  const space = withinTotal
    ? 'The half of recording space for workflows that passed'
    : "This organization's space for recordings"
  let message = `${space} is full: ${size(used)} of ${size(quota)}. This recording stays on the machine that made it.`
  const expiry = withinTotal ? held.next_passed_expiry : held.next_expiry
  if (expiry) {
    const date = new Date(expiry).toLocaleDateString('en-GB', { timeZone: 'UTC', dateStyle: 'long' })
    message += ` The next one is deleted on ${date}, which makes room.`
  }
  if (limit.limitFrom === 'plan') {
    const plans = Object.keys(PLAN_QUOTAS)
    const current = PLAN_QUOTAS[held.plan] ? held.plan : DEFAULT_PLAN
    const next = plans.slice(plans.indexOf(current) + 1)
      .find((name) => PLAN_QUOTAS[name]!.artifactGigabytes * GiB > limit.quotaBytes)
    if (next) {
      const title = next.charAt(0).toUpperCase() + next.slice(1)
      message += ` The ${title} plan has ${PLAN_QUOTAS[next]!.artifactGigabytes} GB.`
    }
  }
  throw new ArtifactRefusal(507, 'quota', message)
}
