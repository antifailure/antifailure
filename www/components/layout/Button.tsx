import Link from "next/link";
import { cn } from "@/utils/cn";
import type { ButtonHTMLAttributes, ReactNode } from "react";

const sizes = {
  // 44px tall and 16px of type at every width, including the narrow ones.
  // `max-lg:h-9 max-lg:text-sm` used to shrink this to 36px and 14px below
  // 1024, which is exactly backwards: the phone is where a thumb needs the
  // target and where small type costs the most, and it was the only place the
  // site's primary action was under 44px. The narrower horizontal padding
  // below `lg` stays, because that is what keeps two buttons on one line.
  new: "h-11 px-7 tracking-extra-tight lg:px-[18px]",
  // `h-9 px-[18px]` rather than `h-8 px-4`, because 36px and 18px is what this
  // size has always rendered as. Both of its call sites passed
  // `className="h-9 px-[18px]"`, and `cn` is a plain join with no
  // tailwind-merge, so the element carried h-8 and h-9 together and rendered at
  // 36px only because Tailwind emits height utilities in ascending order and
  // the later one won. It produced the right answer for the wrong reason: the
  // same override written to make a button SHORTER would have been emitted
  // first, lost silently, and read in the diff exactly as though it worked.
  xxs: "h-9 px-[18px] text-sm tracking-extra-tight font-medium",
} as const;

/**
 * A theme owns the whole colour of a button, including the one case that used
 * to be spelled as a className over `outlined`. That override happened to work:
 * text-white is emitted after text-black, so it won. Written the other way
 * round, a dark label over a light theme, it would have lost in silence and the
 * label would have disappeared into the button. A theme cannot lose that race,
 * because only one theme string is ever emitted.
 */
// The same colours as the shared design system's `white-filled` and
// `outlined` buttons (components/shared/button), so a page built from this
// kit and a redesigned page put the same button beside each other.
const themes = {
  filled: "bg-[#0c0d0d] text-white hover:bg-[#303236] font-medium",
  white: "bg-white text-black hover:bg-gray-new-80 font-medium",
  outlined:
    "border border-gray-new-60 bg-black-pure/[0.02] text-black-pure hover:border-black-pure",
  "outlined-inverse":
    "border border-white/40 bg-white/[0.02] text-white hover:border-white",
  green: "bg-[#34d59a] text-black hover:bg-[#47d18c] font-medium",
} as const;

export function Button({
  href,
  theme = "filled",
  size = "new",
  className,
  children,
  type = "button",
  cmsKey,
  ...props
}: {
  href?: string;
  theme?: keyof typeof themes;
  size?: keyof typeof sizes;
  className?: string;
  children: ReactNode;
  cmsKey?: string;
} & ButtonHTMLAttributes<HTMLButtonElement>) {
  const cls = cn(
    "inline-flex cursor-pointer items-center justify-center whitespace-nowrap rounded-full text-center leading-none transition-colors duration-200",
    sizes[size],
    themes[theme],
    className,
  );

  if (href) {
    const docs = href === "/docs" || href.startsWith("/docs/");
    if (docs) {
      return (
        <a href={href} className={cls} data-cms-action={cmsKey}>
          {children}
        </a>
      );
    }
    return (
      <Link prefetch={false} href={href} className={cls} data-cms-action={cmsKey}>
        {children}
      </Link>
    );
  }

  return (
    <button type={type} className={cls} data-cms-action={cmsKey} {...props}>
      {children}
    </button>
  );
}
