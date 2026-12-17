'use client';

import { useEffect, useMemo, useState } from 'react';

import Container from '@/components/shared/container';
import { cn } from '@/utils/cn';

import BlogPostCard from '@/components/pages/blog/blog-post-card';
import { slugify } from '@/components/pages/blog/utils';

const ALL = { name: 'All posts', slug: 'all' };

/**
 * Neon's blog layout (components/pages/blog/blog-layout + sidebar): category
 * nav on the left, posts on the right. Neon gives each category its own route;
 * with three posts the categories filter this page instead, through the URL
 * hash, the way Neon's case study grid does.
 */
const CategoryLink = ({ name, slug, isActive, className = null }) => (
  <a
    className={cn(
      'flex min-h-11 w-full items-center py-[3px] font-mono text-[14px] font-medium tracking-extra-tight uppercase transition-colors duration-200 lg:border-b-2 lg:py-3 lg:text-sm lg:whitespace-nowrap',
      isActive
        ? 'text-[#0c0d0d] lg:border-[#33bf00]'
        : 'text-gray-new-50 hover:text-[#0c0d0d] lg:border-transparent',
      className
    )}
    href={slug === 'all' ? '#' : `#${slug}`}
    aria-current={isActive ? 'true' : undefined}
  >
    {name}
    {isActive && <span className="ml-auto block size-2 bg-[#33bf00] lg:hidden" aria-hidden />}
  </a>
);

const BlogIndex = ({ header, posts, categories }) => {
  const [active, setActive] = useState('all');
  const allCategories = useMemo(() => [ALL, ...categories], [categories]);

  useEffect(() => {
    const slugs = new Set(categories.map((c) => c.slug));
    const apply = () => {
      const slug = window.location.hash.replace(/^#/, '').toLowerCase();
      setActive(slugs.has(slug) ? slug : 'all');
    };
    apply();
    window.addEventListener('hashchange', apply);
    return () => window.removeEventListener('hashchange', apply);
  }, [categories]);

  const shown =
    active === 'all' ? posts : posts.filter((post) => post.tags.some((t) => slugify(t) === active));
  const activeName = allCategories.find((c) => c.slug === active)?.name;

  const nav = (className) => (
    <ul className={className}>
      {allCategories.map(({ name, slug }) => (
        <li className="flex" key={slug}>
          <CategoryLink name={name} slug={slug} isActive={slug === active} />
        </li>
      ))}
    </ul>
  );

  return (
    <div className="bg-white pt-20 safe-paddings pb-24 lg:pt-12 lg:pb-20 sm:pt-10 sm:pb-16">
      <Container className="flex flex-col" size="1600">
        <div className="flex gap-16 xl:gap-3.5 lg:flex-col lg:gap-0">
          <aside className="relative z-10 mt-[283px] flex w-[288px] shrink-0 flex-col xl:w-[202px] lt:mt-[267px] lg:hidden">
            <nav className="sticky top-24" aria-label="Blog categories">
              {nav('flex flex-col')}
            </nav>
          </aside>

          <div className="relative w-full max-w-[1184px] min-w-0 lg:max-w-full">
            {header}

            <nav
              className="-mx-8 mb-10 hidden no-scrollbars overflow-x-auto px-8 lg:block md:-mx-5 md:mb-8 md:px-5"
              aria-label="Blog categories"
            >
              {nav("flex gap-x-5 after:shrink-0 after:grow-0 after:basis-8 after:content-['']")}
            </nav>

            <p className="sr-only" role="status" aria-atomic="true">
              {active === 'all'
                ? `${shown.length} posts`
                : `${shown.length} ${shown.length === 1 ? 'post' : 'posts'} in ${activeName}`}
            </p>

            {/* The category links are fragments (#postgres), and a fragment
                with nothing behind it is a dead link to the link checker and
                a jump to nowhere for a reader with JavaScript off. Each
                category's target is the top of the list it filters, which is
                also where a reader on a phone wants to land after choosing. */}
            {categories.map(({ slug }) => (
              <span key={slug} id={slug} className="block scroll-mt-24" aria-hidden />
            ))}

            <div className="grid grid-cols-1">
              {shown.map((post) => (
                <BlogPostCard
                  key={post.slug}
                  className="border-t border-gray-new-90 py-8 first-of-type:border-0 first-of-type:pt-0 last:pb-0 md:py-6"
                  categoryHref={`#${slugify(post.tags[0])}`}
                  {...post}
                />
              ))}
            </div>
          </div>
        </div>
      </Container>
    </div>
  );
};

export default BlogIndex;
