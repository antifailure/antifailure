
import { cn } from '@/utils/cn';

/*
 * Shared pieces for the solution plates. Antifailure drew these as sage wells
 * with rounded floating windows; here they are redrawn in the homepage's light
 * language: square hairline panels, mono labels, one green for a pass, one red
 * for a block, an ochre for a warning. Colors come from the --af-* variables so
 * the saved dark design recolors them too.
 */

export const TONE_TEXT = {
  pass: 'text-[var(--af-deep)]',
  warn: 'text-[#8a5a00]',
  block: 'text-[#c23a26]',
  plain: 'text-gray-new-40',
};

export const TONE_FILL = {
  pass: 'bg-[var(--af-mint)]',
  warn: 'bg-[#f6ecd2]',
  block: 'bg-[#fbe5e1]',
  plain: 'bg-[var(--af-off)]',
};

export const TONE_SOLID = {
  pass: 'bg-[var(--af-green)]',
  warn: 'bg-[#c98a0b]',
  block: 'bg-[#d4442f]',
  plain: 'bg-[var(--af-line-strong)]',
};

export const mono = 'font-mono tracking-normal';

export const Frame = ({ title, meta = null, children, className = null, bodyClassName = null }) => (
  <div
    className={cn(
      'min-w-0 border border-[var(--af-line)] bg-[var(--af-paper)] text-[var(--af-ink)]',
      className
    )}
  >
    {title && (
      <div className="flex min-h-10 flex-wrap items-center justify-between gap-x-3 gap-y-1.5 border-b border-[var(--af-line)] px-4 py-2 md:px-3">
        <span className="min-w-0 font-mono text-[11px] md:text-xs leading-tight font-medium text-[var(--af-ink)] uppercase">
          {title}
        </span>
        {meta && (
          <span className="shrink-0 font-mono text-[11px] md:text-xs leading-none text-gray-new-40">
            {meta}
          </span>
        )}
      </div>
    )}
    <div className={bodyClassName}>{children}</div>
  </div>
);

export const Chip = ({ tone = 'plain', children, className = null }) => (
  <span
    className={cn(
      'inline-flex h-5 shrink-0 items-center rounded-[2px] px-1.5 font-mono text-[10px] leading-none font-medium uppercase',
      TONE_FILL[tone],
      TONE_TEXT[tone],
      className
    )}
  >
    {children}
  </span>
);

/* A square marker: filled for pass/warn/block, outlined for plain. */
export const Mark = ({ tone = 'pass', className = null }) => {
  if (tone === 'block') {
    return (
      <svg className={cn('size-3 shrink-0', className)} viewBox="0 0 12 12" aria-hidden>
        <rect width="12" height="12" fill="#d4442f" />
        <path d="M3.5 3.5l5 5M8.5 3.5l-5 5" stroke="#fff" strokeWidth="1.4" />
      </svg>
    );
  }
  if (tone === 'plain') {
    return (
      <svg className={cn('size-3 shrink-0', className)} viewBox="0 0 12 12" aria-hidden>
        <rect x="0.5" y="0.5" width="11" height="11" fill="none" stroke="var(--af-line-strong)" />
      </svg>
    );
  }
  return (
    <svg className={cn('size-3 shrink-0', className)} viewBox="0 0 12 12" aria-hidden>
      <rect width="12" height="12" fill={tone === 'warn' ? '#c98a0b' : 'var(--af-green)'} />
      {tone === 'warn' ? (
        <path d="M6 3v3.6M6 8.2v.9" stroke="#fff" strokeWidth="1.4" />
      ) : (
        <path d="M2.9 6.2l2.1 2 4-4.3" stroke="#fff" strokeWidth="1.4" fill="none" />
      )}
    </svg>
  );
};

/* A short finding pinned under a plate: mono kicker, one sentence. */
export const Note = ({ tone = 'pass', kicker = null, title, children = null, className = null }) => (
  <div
    className={cn(
      'flex gap-3 border border-[var(--af-line)] bg-[var(--af-paper)] px-4 py-3 md:px-3',
      className
    )}
  >
    <Mark tone={tone} className="mt-[3px]" />
    <div className="min-w-0">
      {kicker && (
        <div className={cn('font-mono text-[10px] leading-none uppercase', TONE_TEXT[tone])}>
          {kicker}
        </div>
      )}
      <div
        className={cn(
          'text-[14px] leading-snug font-medium tracking-extra-tight text-[var(--af-ink)]',
          kicker && 'mt-1.5'
        )}
      >
        {title}
      </div>
      {children && (
        <div className="mt-1 text-[13px] leading-snug tracking-extra-tight text-gray-new-40">
          {children}
        </div>
      )}
    </div>
  </div>
);

/* Column headings for the small data tables inside a plate. */
export const HeadRow = ({ className, children }) => (
  <div
    className={cn(
      'grid items-center gap-x-3 border-b border-[var(--af-line)] bg-[var(--af-off)] px-4 py-2 font-mono text-[10px] leading-none text-gray-new-40 uppercase md:px-3 md:text-xs',
      className
    )}
  >
    {children}
  </div>
);

