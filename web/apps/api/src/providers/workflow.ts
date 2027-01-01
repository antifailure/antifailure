import type { Pool } from '@antifailure/db'
import { sql } from 'drizzle-orm'
import { boundedText, MAX_PROVIDER_ANSWER_BYTES } from './proxy.ts'
import { PAID_PLANS } from '../billing/plans.ts'

export interface WorkflowModel {
  endpoint: string
  deployment: string
  dailyLimit: number
  key: string
}

export function workflowModelFrom(env: NodeJS.ProcessEnv): WorkflowModel | undefined {
  const endpoint = env.AF_AZURE_OPENAI_ENDPOINT?.trim()
  const deployment = env.AF_AZURE_OPENAI_DEPLOYMENT?.trim()
  const key = env.AF_AZURE_OPENAI_KEY?.trim()
  if (!endpoint && !deployment && !key) return undefined
  if (!endpoint || !deployment || !key || !/^https:\/\/[a-z0-9.-]+\/?$/i.test(endpoint)) {
    throw new Error('The workflow model requires an HTTPS Azure resource origin, deployment and key.')
  }
  const dailyLimit = Number(env.AF_WORKFLOW_DAILY_LIMIT ?? 100)
  if (!Number.isSafeInteger(dailyLimit) || dailyLimit < 1 || dailyLimit > 2147483647) {
    throw new Error('AF_WORKFLOW_DAILY_LIMIT must be a positive 32-bit integer.')
  }
  return { endpoint: new URL(endpoint).origin, deployment, key, dailyLimit }
}

export function paidWorkflowPlan(plan: string | null | undefined): boolean {
  return PAID_PLANS.some((paid) => paid === plan)
}

// Accept only the runner's single text prompt. The operator controls the
// deployment, output limit and destination of every included completion.
export async function workflowCompletion(
  config: WorkflowModel, body: string, pool: Pool, orgId: string, now: Date,
): Promise<Response> {
  let content: unknown
  try {
    const messages = JSON.parse(body)?.messages
    if (Array.isArray(messages) && messages.length === 1 && messages[0]?.role === 'user') {
      content = messages[0].content
    }
  } catch {
    return new Response(null, { status: 400 })
  }
  if (typeof content !== 'string' || !content.trim() || content.length > 128_000) {
    return new Response(null, { status: 400 })
  }
  // Reserve before contacting Azure, across all replicas and tokens. A timeout
  // can still be billable, so every attempted upstream request counts.
  const reserved = await pool.withTenant({ orgId }, (db) => db.execute(sql`
    INSERT INTO workflow_model_usage (org_id, usage_day, requests)
    VALUES (${orgId}::uuid, ${now.toISOString().slice(0, 10)}::date, 1)
    ON CONFLICT (org_id, usage_day) DO UPDATE
      SET requests = workflow_model_usage.requests + 1
      WHERE workflow_model_usage.requests < ${config.dailyLimit}
    RETURNING requests`))
  if (!reserved.length) return new Response(null, { status: 429 })
  try {
    const res = await fetch(config.endpoint + '/openai/v1/chat/completions', {
      method: 'POST', redirect: 'error', signal: AbortSignal.timeout(60_000),
      headers: { 'content-type': 'application/json', 'api-key': config.key },
      body: JSON.stringify({
        model: config.deployment, max_completion_tokens: 4096, messages: [{ role: 'user', content }],
      }),
    })
    if (!res.ok) {
      await res.body?.cancel()
      return new Response(null, { status: res.status === 429 ? 429 : 502 })
    }
    const answer = JSON.parse(await boundedText(res, MAX_PROVIDER_ANSWER_BYTES))
    if (!answer?.choices?.[0]?.message?.content) return new Response(null, { status: 502 })
    return Response.json({ choices: answer.choices, usage: answer.usage })
  } catch {
    return new Response(null, { status: 502 })
  }
}
