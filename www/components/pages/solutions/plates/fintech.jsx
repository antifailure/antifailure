import { cn } from '@/utils/cn';

import { Chip, Frame, HeadRow, Mark, Note, TONE_FILL, TONE_TEXT } from '@/components/pages/solutions/plates/kit';

/* Hero: one checkout request, hop by hop, refused at the live processor. */
const HOPS = [
  { host: 'twin.app.internal', verb: 'POST /checkout', ms: '0.4ms', mode: 'origin', tone: 'plain' },
  { host: 'af-proxy:8443', verb: 'egress rule', ms: '1.1ms', mode: 'inspect', tone: 'pass' },
  { host: 'stripe.pack.local', verb: 'POST /v1/charges', ms: 'ledger', mode: 'mock', tone: 'pass' },
  { host: 'api.stripe.com', verb: 'live processor', ms: 'refused', mode: 'deny', tone: 'block' },
];

export const PacketPath = () => (
  <div className="flex flex-col gap-3">
    <Frame title="POST /checkout · path" meta="4 hops">
      <ol className="px-4 py-2 md:px-3">
        {HOPS.map((hop, i) => {
          const last = i === HOPS.length - 1;
          const nextBlocked = HOPS[i + 1]?.tone === 'block';
          return (
            <li key={hop.host} className="grid grid-cols-[12px_minmax(0,1fr)] gap-x-3">
              <span className="relative flex flex-col items-center pt-[15px]" aria-hidden>
                <Mark tone={hop.tone} />
                {!last && (
                  <span
                    className={cn(
                      'mt-1 w-0 flex-1 border-l',
                      nextBlocked
                        ? 'border-dashed border-[#d4442f]'
                        : 'border-[var(--af-line-strong)]'
                    )}
                  />
                )}
              </span>
              <span
                className={cn(
                  'grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 py-3',
                  !last && 'border-b border-[var(--af-line)]'
                )}
              >
                <span className="min-w-0">
                  <span
                    className={cn(
                      'block truncate font-mono text-[13px] leading-snug',
                      hop.tone === 'block' && 'text-[#c23a26] line-through decoration-1'
                    )}
                  >
                    {hop.host}
                  </span>
                  <span className="block text-[13px] leading-snug tracking-extra-tight text-gray-new-50">
                    {hop.verb}
                  </span>
                </span>
                <span className="flex flex-col items-end gap-1">
                  <Chip tone={hop.tone}>{hop.mode}</Chip>
                  <span className={cn('font-mono text-[11px] md:text-xs', TONE_TEXT[hop.tone])}>{hop.ms}</span>
                </span>
              </span>
            </li>
          );
        })}
      </ol>
    </Frame>
    <Note tone="block" kicker="Fail closed" title="Live hop refused">
      The charge is written to a clone-local ledger. api.stripe.com never resolves.
    </Note>
  </div>
);

/* Each host carries one mode. Anything unlisted is blocked. */
const MODES = ['block', 'allow', 'capture', 'sandbox'];
const MATRIX = [
  { host: 'api.stripe.com', mode: 'sandbox' },
  { host: 'api.sendgrid.com', mode: 'capture' },
  { host: 'hooks.slack.com', mode: 'capture' },
  { host: 'unknown TCP', mode: 'block' },
  { host: 'api.prod.internal', mode: 'block' },
];
const MODE_TONE = { block: 'block', allow: 'pass', capture: 'warn', sandbox: 'warn' };

export const HostModeMatrix = () => (
  <Frame title="antifailure.yaml · egress" meta="default: block">
    <HeadRow className="grid-cols-[minmax(0,1fr)_repeat(4,56px)] md:grid-cols-[minmax(0,1fr)_auto]">
      <span>Host</span>
      {MODES.map((m) => (
        <span key={m} className={cn('text-center md:hidden', m === 'block' && TONE_TEXT.block)}>
          {m}
        </span>
      ))}
      <span className="hidden text-right md:block">Mode</span>
    </HeadRow>
    <ul>
      {MATRIX.map((row) => (
        <li
          key={row.host}
          className="grid grid-cols-[minmax(0,1fr)_repeat(4,56px)] items-center gap-x-3 border-b border-[var(--af-line)] px-4 py-2 last:border-b-0 md:grid-cols-[minmax(0,1fr)_auto] md:px-3"
        >
          <span className="truncate font-mono text-[13px]">{row.host}</span>
          {MODES.map((m) => {
            const on = row.mode === m;
            return (
              <span
                key={m}
                className={cn(
                  'flex h-7 items-center justify-center md:hidden',
                  on ? TONE_FILL[MODE_TONE[m]] : 'bg-[var(--af-off)]'
                )}
                aria-hidden={!on}
              >
                {on && (
                  <span className={cn('font-mono text-[10px] uppercase', TONE_TEXT[MODE_TONE[m]])}>
                    {m}
                  </span>
                )}
              </span>
            );
          })}
          <Chip tone={MODE_TONE[row.mode]} className="hidden md:inline-flex">
            {row.mode}
          </Chip>
        </li>
      ))}
    </ul>
    <p className="border-t border-[var(--af-line)] bg-[var(--af-off)] px-4 py-2.5 text-[13px] leading-snug tracking-extra-tight text-gray-new-40 md:px-3">
      <span className="font-medium text-[var(--af-ink)]">Default refuses.</span> A host with no
      rule is blocked on first contact.
    </p>
  </Frame>
);

/* Writes stay inside the twin; the live side sees nothing. */
const LEDGER = [
  ['chg_184', 'POST /v1/charges', '$49.00'],
  ['chg_185', 'retry checkout', '$49.00'],
  ['inv_044', 'refund path', '$0.00'],
];
const PROCESSORS = ['api.stripe.com', 'api.sendgrid.com', 'hooks.slack.com', 'api.prod.internal'];

export const TwinLiveSplit = () => (
  <Frame title="Twin ledger" meta="crossing: 0 packets">
    <div className="grid grid-cols-[minmax(0,1.25fr)_28px_minmax(0,1fr)] md:grid-cols-1">
      <div className="min-w-0 bg-[var(--af-paper)]">
        <HeadRow className="grid-cols-[minmax(0,1fr)_auto] border-b">
          <span>In boundary · id · effect</span>
          <span>Amt</span>
        </HeadRow>
        <ul>
          {LEDGER.map(([id, effect, amt]) => (
            <li
              key={id}
              className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 border-b border-[var(--af-line)] px-4 py-2.5 last:border-b-0 md:px-3"
            >
              <span className="min-w-0">
                <span className="block font-mono text-[12px] text-gray-new-50">{id}</span>
                <span className="block truncate text-[13px] tracking-extra-tight">{effect}</span>
              </span>
              <span className="font-mono text-[13px] tabular-nums">{amt}</span>
            </li>
          ))}
        </ul>
      </div>
      <div
        className="flex flex-col items-center justify-center gap-[3px] border-x border-dashed border-[var(--af-line-strong)] bg-[var(--af-off)] py-3 md:flex-row md:gap-2 md:border-x-0 md:border-y md:py-2"
        aria-label="Boundary"
      >
        {'BOUNDARY'.split('').map((ch, i) => (
          <span key={i} className="font-mono text-[10px] leading-none text-gray-new-40 md:hidden">
            {ch}
          </span>
        ))}
        <span className="hidden font-mono text-[10px] leading-none text-gray-new-40 uppercase md:block">
          Boundary
        </span>
      </div>
      <div className="min-w-0">
        <HeadRow className="grid-cols-[minmax(0,1fr)_auto] border-b">
          <span>Live processors</span>
          <span>Seen</span>
        </HeadRow>
        <ul>
          {PROCESSORS.map((host) => (
            <li
              key={host}
              className="flex items-center justify-between gap-3 border-b border-[var(--af-line)] px-4 py-[9px] last:border-b-0 md:px-3"
            >
              <span className="truncate font-mono text-[12px] text-gray-new-40">{host}</span>
              <span className="font-mono text-[12px] text-gray-new-50 tabular-nums">0</span>
            </li>
          ))}
        </ul>
      </div>
    </div>
    <p className="border-t border-[var(--af-line)] bg-[var(--af-off)] px-4 py-2.5 text-[13px] leading-snug tracking-extra-tight text-gray-new-40 md:px-3">
      <span className="font-medium text-[#c23a26]">Crossing blocked.</span> Nothing leaves the
      customer boundary.
    </p>
  </Frame>
);

/* Every gateway request, with the mode that decided it. */
const TAPE = [
  { sku: 'Stripe', detail: 'POST /v1/charges  $49.00', mode: 'Mock', tone: 'pass' },
  { sku: 'SendGrid', detail: 'render invoice.paid.html', mode: 'Capture', tone: 'warn' },
  { sku: 'Slack', detail: 'webhook preview stored', mode: 'Capture', tone: 'warn' },
  { sku: 'Hostname', detail: 'api.prod.internal', mode: 'Deny', tone: 'block' },
];

export const ReceiptTape = () => (
  <Frame title="Attempted-effect ledger" meta="4 lines">
    <HeadRow className="grid-cols-[28px_minmax(0,1fr)_auto]">
      <span>Ln</span>
      <span>Effect</span>
      <span className="text-right">Mode</span>
    </HeadRow>
    <ul>
      {TAPE.map((row, i) => (
        <li
          key={row.sku}
          className="grid grid-cols-[28px_minmax(0,1fr)_auto] items-center gap-x-3 border-b border-[var(--af-line)] px-4 py-2.5 last:border-b-0 md:px-3"
        >
          <span className="font-mono text-[11px] md:text-xs text-gray-new-50 tabular-nums">
            {String(i + 1).padStart(2, '0')}
          </span>
          <span className="min-w-0">
            <span className="block text-[13px] font-medium tracking-extra-tight">{row.sku}</span>
            <span className="block truncate font-mono text-[12px] text-gray-new-50">{row.detail}</span>
          </span>
          <Chip tone={row.tone}>{row.mode}</Chip>
        </li>
      ))}
    </ul>
  </Frame>
);
