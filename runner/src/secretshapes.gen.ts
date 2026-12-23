// Written from DefaultRules in engine/internal/redact. Do not edit. From engine/:
// go test ./internal/redact -run TestTheRunnerKnowsTheSameShapes -update-runner-shapes

/** The shapes of a credential, and which group of a match holds it. */
export const SECRET_SHAPES: readonly { readonly name: string; readonly source: string; readonly flags: string; readonly group: number }[] = [
  { name: "pem-block", source: "-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----", flags: "s", group: 0 },
  { name: "pem-header-only", source: "-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----", flags: "", group: 0 },
  { name: "stripe-key", source: "\\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{10,247}", flags: "", group: 0 },
  { name: "stripe-webhook-secret", source: "\\bwhsec_[A-Za-z0-9]{16,}", flags: "", group: 0 },
  { name: "github-token", source: "\\bgh[pousr]_[A-Za-z0-9]{16,}", flags: "", group: 0 },
  { name: "github-fine-grained", source: "\\bgithub_pat_[A-Za-z0-9_]{20,}", flags: "", group: 0 },
  { name: "aws-access-key-id", source: "\\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z]{16}\\b", flags: "", group: 0 },
  { name: "slack-token", source: "\\bxox[abposr]-[A-Za-z0-9-]{10,}", flags: "", group: 0 },
  { name: "sendgrid-key", source: "\\bSG\\.[A-Za-z0-9_-]{16,}\\.[A-Za-z0-9_-]{16,}", flags: "", group: 0 },
  { name: "anthropic-key", source: "\\bsk-ant-[A-Za-z0-9_-]{20,}", flags: "", group: 0 },
  { name: "openai-key", source: "\\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}", flags: "", group: 0 },
  { name: "google-api-key", source: "\\bAIza[0-9A-Za-z_-]{35}\\b", flags: "", group: 0 },
  { name: "twilio-sid", source: "\\bAC[0-9a-fA-F]{32}\\b", flags: "", group: 0 },
  { name: "supabase-service-key", source: "\\bsbp_[0-9a-f]{40,}", flags: "", group: 0 },
  { name: "neon-key", source: "\\bnapi_[a-z0-9]{20,}", flags: "", group: 0 },
  { name: "npm-token", source: "\\bnpm_[A-Za-z0-9]{36}\\b", flags: "", group: 0 },
  { name: "doppler-token", source: "\\bdp\\.(?:pt|st|sa|ct)\\.[A-Za-z0-9]{20,}", flags: "", group: 0 },
  { name: "jwt", source: "\\beyJ[A-Za-z0-9_-]{8,}\\.[A-Za-z0-9_-]{8,}\\.[A-Za-z0-9_-]{8,}", flags: "", group: 0 },
  { name: "authorization-header", source: "\\bauthorization\\s*[:=]\\s*(?:\"|')?(?:bearer|basic|token|digest)\\s+([^\\s\"',;]{8,})", flags: "i", group: 1 },
  { name: "api-key-header", source: "\\b(?:x-api-key|x-auth-token|api[_-]?key|private[_-]?token)\\s*[:=]\\s*(?:\"|')?([^\\s\"',;]{8,})", flags: "i", group: 1 },
  { name: "url-password", source: "\\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\\s:/@]+:([^\\s@/]+)@", flags: "", group: 1 },
  { name: "libpq-password", source: "\\bpassword\\s*=\\s*([^\\s;'\"]{4,})", flags: "i", group: 1 },
  { name: "secret-assignment", source: "[A-Za-z0-9_.-]*(?:secret|passwd|password|token|apikey|api[_-]key|access[_-]key|private[_-]key|credential|client[_-]id)[A-Za-z0-9_.-]*[\"']?\\s*[:=]\\s*[\"']?([A-Za-z0-9/+_.=~-]{12,})", flags: "i", group: 1 },
];
