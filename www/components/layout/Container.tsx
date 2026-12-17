import { cn } from "@/utils/cn";
import type { ElementType, ReactNode } from "react";

const sizes = {
  "1920": "max-w-[1856px] px-8",
  "1600": "max-w-[1600px] px-8",
  "1344": "max-w-[1408px] px-8",
  // The redesign's single reading column (its `xs` container): 860px of
  // content, for a page that is one title, a sentence and a way out.
  "860": "max-w-[924px] px-8",
} as const;

export function Container({
  size,
  className,
  as: Tag = "div",
  children,
}: {
  size: keyof typeof sizes;
  className?: string;
  as?: ElementType;
  children: ReactNode;
}) {
  return (
    <Tag className={cn("relative mx-auto lg:max-w-none lg:px-8 md:px-5", sizes[size], className)}>
      {children}
    </Tag>
  );
}
