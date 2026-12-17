
// The sign-in screen's frame: the mark and one line on the honeycomb ground,
// beside the screen's single column. The cover shows from 1280px up; below
// that the column stands alone, so nothing a phone needs is in the cover.
// The page around it, header and footer included, is SiteLayout's.
const HONEYCOMB = {
  backgroundImage: [
    'radial-gradient(rgba(0, 0, 0, 0.14) 0.7px, transparent 0.85px)',
    `url("data:image/svg+xml;utf8,<svg xmlns='http://www.w3.org/2000/svg' width='34' height='60' viewBox='0 0 34 60'><path d='M17 2 L32 11 L32 29 L17 38 L2 29 L2 11 Z' fill='none' stroke='rgba(0,0,0,0.12)' stroke-width='0.7'/><path d='M17 32 L32 41 L32 59' fill='none' stroke='rgba(0,0,0,0.12)' stroke-width='0.7'/><path d='M17 32 L2 41 L2 59' fill='none' stroke='rgba(0,0,0,0.12)' stroke-width='0.7'/></svg>")`,
  ].join(', '),
  backgroundSize: '16px 16px, 34px 60px',
};

const LogoMark = ({ className }) => (
  <svg viewBox="0 0 18 18" className={className} fill="none" aria-hidden>
    <path
      d="M1.8 6.4V1.8H6.4M11.6 1.8H16.2V6.4M16.2 11.6V16.2H11.6M6.4 16.2H1.8V11.6"
      stroke="#33bf00"
      strokeWidth="2.1"
      strokeLinecap="square"
    />
  </svg>
);

export const GitHubMark = ({ className }) => (
  <svg className={className} viewBox="0 0 16 16" fill="currentColor" aria-hidden>
    <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27s1.36.09 2 .27c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />
  </svg>
);

export const linkClass =
  'text-[#0c0d0d] underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]';

const AuthShell = ({ children }) => (
    <section className="grid flex-1 grid-cols-[2fr_3fr] border-t border-gray-new-94 bg-[#f7f7f5] text-[#0c0d0d] safe-paddings xl:grid-cols-1">
      <div className="relative overflow-hidden border-r border-gray-new-90 xl:hidden">
        <div className="absolute inset-0 opacity-80" style={HONEYCOMB} aria-hidden />
        <div className="relative z-10 flex h-full flex-col items-center justify-center px-16 py-24 text-center">
          <LogoMark className="size-14" />
          <p className="mt-8 max-w-[320px] font-title text-[32px] leading-[1.05] font-medium tracking-extra-tight text-[#0c0d0d]">
            Know what happens before you deploy.
          </p>
        </div>
      </div>
      <div className="flex items-center justify-center px-16 py-32 xl:py-28 lg:px-8 lg:py-20 md:px-5 md:py-14">
        <div className="w-full max-w-[400px]">{children}</div>
      </div>
    </section>
);

export default AuthShell;
