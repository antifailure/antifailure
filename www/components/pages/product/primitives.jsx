
import { cn } from '@/utils/cn';

/*
 * The flat diagram vocabulary of the homepage's af-anim scenes, in HTML so it
 * reflows on a phone: hairline boxes on paper, mint for what lives inside a
 * twin, mono captions, and square chips. No shadows, no loops.
 */

export const Highlight = ({ className, children }) => (
  <mark
    className={cn(
      '-mr-[0.15em] -ml-[0.1em] bg-transparent bg-[linear-gradient(to_bottom,transparent_0.15em,rgba(57,165,125,0.6)_0.15em)] box-decoration-clone pr-[0.15em] pl-[0.1em] text-inherit',
      className
    )}
  >
    {children}
  </mark>
);

const CHIP_TONES = {
  mint: 'bg-[#d5ebe0] text-[#285d49]',
  ink: 'bg-[#0c0d0d] text-white',
  red: 'bg-[rgba(212,68,47,0.12)] text-[#b5361f]',
  mute: 'bg-[#efeff0] text-[#4b4e55]',
  line: 'border border-[#b4b7bd] text-[#303236]',
};

export const Chip = ({ tone = 'mint', className, children }) => (
  <span
    className={cn(
      'inline-flex h-6 items-center px-2 font-mono text-[12px] leading-none whitespace-nowrap',
      CHIP_TONES[tone],
      className
    )}
  >
    {children}
  </span>
);

export const Node = ({ title, sub, tone = 'paper', className, children }) => (
  <div
    className={cn(
      'min-w-0 border px-4 py-3.5',
      tone === 'mint' && 'border-[#9fb5ab] bg-[#d5ebe0]/70',
      tone === 'paper' && 'border-[#c4ccc8] bg-white',
      tone === 'red' && 'border-[#d4442f]/45 bg-[#fdf1ef]',
      className
    )}
  >
    <p className="text-[16px] leading-snug tracking-extra-tight text-[#0c0d0d]">{title}</p>
    {sub && <p className="mt-1 font-mono text-[12px] leading-snug text-[#5b5f68]">{sub}</p>}
    {children}
  </div>
);

// A dashed frame with a sans label, like the "Twin" and "Golden" frames.
export const Frame = ({ label, note, className, children }) => (
  <div
    className={cn(
      'relative min-w-0 border border-dashed border-[#9fb5ab] bg-white/55 p-5 md:p-4',
      className
    )}
  >
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
      <p className="text-[17px] leading-none tracking-extra-tight text-[#0c0d0d]">{label}</p>
      {note && <p className="font-mono text-[12px] leading-snug text-[#5b5f68]">{note}</p>}
    </div>
    <div className="mt-4">{children}</div>
  </div>
);

// Horizontal connector with an arrowhead; turns vertical below md.
export const Connector = ({ label, className }) => (
  <div
    className={cn('flex min-w-0 items-center justify-center text-[#0c0d0d]', className)}
    aria-hidden="true"
  >
    <div className="relative flex w-full items-center md:h-10 md:w-auto md:flex-col">
      <span className="h-px flex-1 bg-current md:h-auto md:w-px" />
      <svg className="size-2 shrink-0 md:rotate-90" viewBox="0 0 8 8">
        <path d="M0 0L8 4L0 8Z" fill="currentColor" />
      </svg>
      {label && (
        <span className="absolute -top-5 left-1/2 -translate-x-1/2 font-mono text-[12px] whitespace-nowrap text-[#5b5f68] md:top-1/2 md:left-4 md:translate-x-0 md:-translate-y-1/2">
          {label}
        </span>
      )}
    </div>
  </div>
);

// Rule pattern used behind the homepage diagrams.
export const RULES =
  'bg-[repeating-linear-gradient(to_right,rgba(159,181,171,0.28)_0,rgba(159,181,171,0.28)_1px,transparent_1px,transparent_16px)]';
