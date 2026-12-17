import Link from '@/components/shared/link';
import SectionLabel from '@/components/shared/section-label';
import LINKS from '@/constants/links';
import GithubIcon from '@/icons/github.inline.svg';

import { RssIcon } from '@/components/pages/blog/icons';

// Neon's BlogHeader (components/pages/blog/blog-header). Its social and RSS
// buttons on the right become the two channels Antifailure has: the feed this
// site publishes at /blog/rss.xml, and GitHub.
const channel =
  'flex min-h-11 shrink-0 items-center gap-x-2 text-sm font-medium tracking-extra-tight text-gray-new-40 transition-colors duration-200 hover:text-[#0c0d0d]';
const BlogHeader = () => (
  <div className="relative mb-12 flex w-full items-end justify-between gap-5 border-b border-gray-new-90 pb-12 lg:mb-8 lg:pb-10 md:mb-6 md:border-b-0 md:pb-0 sm:flex-col sm:items-start sm:gap-5">
    <div>
      <SectionLabel className="mb-5 text-gray-new-20 lg:mb-[18px] md:mb-4">Blog</SectionLabel>
      <h1 className="max-w-[760px] text-[56px] leading-dense tracking-tighter text-balance text-[#0c0d0d] lt:text-[48px] lg:text-[40px] md:text-[32px] sm:text-[28px]">
        Notes on shipping schema changes without taking production down
      </h1>
      <p className="mt-5 max-w-[640px] text-xl leading-snug tracking-extra-tight text-gray-new-40 md:text-lg sm:text-base">
        What staging cannot measure, what masking has to prove, and what a test environment should
        do with an outbound call.
      </p>
    </div>
    <div className="mb-2.5 flex shrink-0 items-center gap-x-6 sm:mb-0">
      {/* A plain anchor: the feed is a file, not a route to prefetch. */}
      <a className={channel} href="/blog/rss.xml">
        <RssIcon className="size-4" />
        RSS
      </a>
      <Link className={channel} to={LINKS.github} isExternal>
        <GithubIcon className="size-4" aria-hidden />
        GitHub
      </Link>
    </div>
  </div>
);

export default BlogHeader;
