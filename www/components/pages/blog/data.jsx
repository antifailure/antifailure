import { Children, cloneElement, isValidElement } from 'react';

import { POSTS_BY_DATE } from '@/lib/blog';

import { slugify } from '@/components/pages/blog/utils';

/**
 * What the blog pages derive from lib/blog.ts, which owns the posts (the
 * source posts in content/blog plus any published from the CMS). Nothing here
 * holds a post of its own: the redesign shipped three posts copied in as JSX,
 * and a copy is the one that goes stale the first time a post is edited.
 */

// Every tag that appears on a post, in first-seen order of the newest posts.
export const CATEGORIES = POSTS_BY_DATE.flatMap((post) => post.tags)
  .filter((tag, index, all) => all.indexOf(tag) === index)
  .map((name) => ({ name, slug: slugify(name) }));

const nodeText = (node) => {
  if (node == null || typeof node === 'boolean') return '';
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(nodeText).join('');
  if (isValidElement(node)) return nodeText(node.props.children);
  return '';
};

/**
 * Gives every h2 in a post body an id and returns the table of contents built
 * from them, so the aside can link to each section.
 *
 * A source post's body is a fragment of real elements. A post published from
 * the CMS is a single <RichText> element whose headings only exist once it has
 * rendered, so that one is expanded first: RichText is a plain function of its
 * props with no hooks, and calling it here gives the same tree React would.
 * Without this an authored post had no table of contents and no heading ids.
 */
export const withHeadingIds = (body) => {
  let tree = body;
  if (isValidElement(tree) && typeof tree.type === 'function') tree = tree.type(tree.props);
  const children = isValidElement(tree) ? tree.props.children : tree;

  const toc = [];
  const seen = new Map();
  const withIds = Children.map(children, (child) => {
    if (isValidElement(child) && child.type === 'h2') {
      const title = nodeText(child);
      const base = slugify(title) || 'section';
      const n = (seen.get(base) ?? 0) + 1;
      seen.set(base, n);
      const id = n === 1 ? base : `${base}-${n}`;
      toc.push({ id, title });
      return cloneElement(child, { id });
    }
    return child;
  });
  return { body: <>{withIds}</>, toc };
};
