
import Link from '@/components/shared/link';
import { cn } from '@/utils/cn';

import { formatDate } from '@/components/pages/blog/utils';

/**
 * Neon's BlogPostCard (components/pages/blog/blog-post-card) without the cover
 * image, which no Antifailure post has. `isSmart` is the compact row Neon uses
 * under "More from" on a post page.
 */
const BlogPostCard = ({
  titleTag: TitleTag = 'h2',
  className = null,
  title,
  dek = null,
  slug,
  published,
  tags,
  isSmart = false,
  categoryHref = null,
}) => {
  const link = `/blog/${slug}`;
  const category = tags[0];

  return (
    <article
      className={cn(
        'blog-post-card flex min-w-0 flex-col',
        isSmart &&
          'gap-y-3 border-t border-gray-new-90 py-8 first-of-type:border-0 first-of-type:pt-0 md:py-6',
        className
      )}
    >
      <div
        className={cn(
          'mb-8 flex flex-wrap items-center gap-2 font-mono text-[13px] leading-none tracking-extra-tight',
          isSmart && 'order-last mb-0'
        )}
      >
        {category &&
          (categoryHref ? (
            <a
              className="font-medium text-[#285d49] uppercase transition-colors duration-200 hover:text-[#0c0d0d]"
              href={categoryHref}
            >
              {category}
            </a>
          ) : (
            <span className="font-medium text-[#285d49] uppercase">{category}</span>
          ))}
        <time
          className="relative block shrink-0 pl-4 leading-none tracking-extra-tight text-gray-new-50 uppercase before:absolute before:top-1/3 before:left-[3px] before:inline-block before:size-[3px] before:rounded-full before:bg-gray-new-70"
          dateTime={published}
        >
          {formatDate(published)}
        </time>
      </div>
      <Link className="group flex flex-col" to={link}>
        <TitleTag
          className={cn(
            'tracking-tighter text-pretty text-[#0c0d0d] transition-colors duration-200 group-hover:text-gray-new-40',
            isSmart
              ? 'line-clamp-3 text-2xl leading-tight md:text-[20px] sm:text-lg'
              : 'text-[28px] leading-snug font-normal lt:text-2xl md:text-[20px] sm:text-lg'
          )}
        >
          {title}
        </TitleTag>
        {dek && !isSmart && (
          <p className="mt-2 max-w-[684px] text-lg leading-snug font-light tracking-extra-tight text-gray-new-40 lg:text-base sm:text-[15px]">
            {dek}
          </p>
        )}
      </Link>
    </article>
  );
};

export default BlogPostCard;
