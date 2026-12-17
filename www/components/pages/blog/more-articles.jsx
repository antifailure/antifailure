
import { cn } from '@/utils/cn';

import BlogPostCard from '@/components/pages/blog/blog-post-card';

// Neon's MoreArticles (components/pages/blog-post/more-articles).
const MoreArticles = ({ className = null, title = 'More from Antifailure', posts }) => (
  <section className={cn('flex flex-col', className)}>
    <h2 className="flex items-center gap-x-2 font-mono text-xs leading-none tracking-extra-tight text-gray-new-20 uppercase">
      <svg className="h-3.5 w-3 shrink-0 text-[#33bf00]" viewBox="0 0 12 14" fill="none" aria-hidden="true">
        <path d="M12 7L3 12.1962L3 1.80385L12 7Z" fill="currentColor" />
      </svg>
      <span>{title}</span>
      <span className="ml-2.5 h-px grow bg-gray-new-90" />
    </h2>
    <div className="mt-8 flex flex-col md:mt-6">
      {posts.map((post) => (
        <BlogPostCard key={post.slug} {...post} titleTag="h3" isSmart />
      ))}
    </div>
  </section>
);

export default MoreArticles;
