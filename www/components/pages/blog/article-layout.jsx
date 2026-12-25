
import { Shot } from '@/components/home/stack/Shot';
import Link from '@/components/shared/link';
import { cn } from '@/utils/cn';

import { ArrowBackIcon } from '@/components/pages/blog/icons';
import styles from '@/components/pages/blog/prose.module.css';

const column = 'col-start-4 col-end-10 mx-5 xl:col-start-1 xl:col-end-9 lg:mx-0';

/**
 * Neon's blog post page (components/pages/blog-post/blog-post-page + hero +
 * aside) in light: a 12 column article with the body in the middle six and a
 * sticky aside on the right. Shared by blog posts and the case study.
 *
 * `meta` replaces the whole byline row. A blog post passes its BlogMeta there,
 * because the date and topics in that row are CMS fields and the component
 * that registers them has to be the one that renders them.
 *
 * @param {{
 *   backHref: string, backLabel: string, category?: import('react').ReactNode,
 *   title: import('react').ReactNode, description: import('react').ReactNode,
 *   metaLeft?: import('react').ReactNode, metaRight?: import('react').ReactNode,
 *   meta?: import('react').ReactNode, aside?: import('react').ReactNode,
 *   cover?: import('@/components/home/stack/Shot').ShotName | null,
 *   footer?: import('react').ReactNode, children?: import('react').ReactNode,
 * }} props
 */
const ArticleLayout = ({
  backHref,
  backLabel,
  category,
  title,
  description,
  metaLeft,
  metaRight,
  meta,
  aside,
  footer,
  cover = null,
  children,
}) => (
  <div className="bg-white safe-paddings">
    <article className="relative mx-auto grid max-w-[1536px] grid-cols-12 gap-x-10 pt-20 pb-40 2xl:px-10 xl:gap-x-6 xl:pt-12 xl:pb-32 lg:block lg:max-w-none lg:px-8 lg:pt-10 lg:pb-28 md:px-5 md:pt-8 md:pb-20">
      <header className={column}>
        <div className="flex flex-wrap items-center gap-x-1.5">
          <Link
            className="flex min-h-11 items-center gap-x-1.5 font-mono text-[13px] leading-none font-medium tracking-extra-tight text-gray-new-50 uppercase transition-colors duration-200 hover:text-[#0c0d0d]"
            to={backHref}
          >
            <ArrowBackIcon />
            <span className="sr-only">Back to </span>
            {backLabel}
          </Link>
          {category && (
            <>
              <span className="text-sm leading-none text-gray-new-50" aria-hidden>
                /
              </span>
              <span className="font-mono text-[13px] leading-none font-medium tracking-extra-tight text-[#285d49] uppercase">
                {category}
              </span>
            </>
          )}
        </div>
        <h1 className="mt-4 text-5xl leading-dense font-medium tracking-tighter text-balance text-[#0c0d0d] xl:text-[44px] lg:text-[40px] md:text-[36px] sm:text-[32px] xs:text-[28px]">
          {title}
        </h1>
        <p className="mt-5 text-xl leading-snug tracking-tight text-gray-new-40 md:text-lg sm:text-base">
          {description}
        </p>
        {meta ?? (
          <div className="mt-4 flex items-center justify-between gap-x-4 border-t border-gray-new-90 py-4 sm:flex-col sm:items-start sm:gap-y-3">
            <div className="flex min-w-0 items-center gap-x-2.5">{metaLeft}</div>
            {metaRight && (
              <div className="shrink-0 font-mono text-[13px] leading-none font-medium tracking-extra-tight text-gray-new-50 uppercase">
                {metaRight}
              </div>
            )}
          </div>
        )}
        {cover && (
          <div className="mt-2 mb-10 border border-[#0c0d0d] bg-[#e4f6ea] px-[8%] py-8 md:mb-7 md:px-5 md:py-5">
            <Shot first name={cover} className="mx-auto h-auto max-h-[340px] w-full object-contain" sizes="(max-width: 860px) 88vw, 640px" />
          </div>
        )}
      </header>

      <div className={cn(styles.prose, column, 'mt-4')}>{children}</div>

      {aside && (
        <aside className="col-span-2 col-end-13 row-start-1 row-end-3 mt-6 -ml-8 max-w-[298px] xl:col-start-9 xl:col-end-13 xl:ml-0 lg:hidden">
          <div className="sticky top-24 -m-1 no-scrollbars max-h-[calc(100vh-100px)] overflow-y-auto p-1 pb-5">
            {aside}
          </div>
        </aside>
      )}

      {footer && <div className={cn(column, 'mt-16 xl:mt-14 lg:mt-12 md:mt-10')}>{footer}</div>}
    </article>
  </div>
);

export default ArticleLayout;
