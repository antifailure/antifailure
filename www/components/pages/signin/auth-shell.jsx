import { Shot } from '@/components/home/stack/Shot';

// The sign-in screen's frame: a drawing and one line on the mint of the other
// pages, beside the screen's single column. The drawing shows from 1280px up;
// below that the column stands alone, so nothing a phone needs is beside it.
// The page around it, header and footer included, is SiteLayout's.
export const GitHubMark = ({ className }) => (
  <svg className={className} viewBox="0 0 16 16" fill="currentColor" aria-hidden>
    <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27s1.36.09 2 .27c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />
  </svg>
);

export const linkClass =
  'text-[#0c0d0d] underline decoration-[#0c0d0d]/25 underline-offset-4 transition-colors duration-200 hover:decoration-[#0c0d0d]';

const AuthShell = ({ children }) => (
    <section className="grid flex-1 grid-cols-2 bg-white text-[#0c0d0d] safe-paddings xl:grid-cols-1">
      <div className="flex flex-col items-center justify-center gap-10 border-r border-[#0c0d0d] bg-[oklch(0.96_0.026_155)] px-16 py-20 xl:hidden">
        <Shot name="conLock" className="w-full max-w-[440px]" sizes="440px" first />
        <p className="max-w-[12em] text-center font-title text-[40px] leading-none font-normal tracking-[-0.05em] text-balance">
          Find bugs before your customers do.
        </p>
      </div>
      <div className="flex items-center justify-center px-16 py-32 xl:py-28 lg:px-8 lg:py-20 md:px-5 md:py-14">
        <div className="w-full max-w-[400px]">{children}</div>
      </div>
    </section>
);

export default AuthShell;
