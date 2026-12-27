import { Shot } from '@/components/home/stack/Shot';
import Link from '@/components/shared/link';
import links from '@/constants/links';
import { cn } from '@/utils/cn';

const MenuBanner = ({ linkProps: { className, ...linkProps } = {} }) => (
  <Link
    className={cn(
      'group relative flex h-[340px] w-[320px] flex-col justify-between border border-[#0c0d0d] bg-[oklch(0.96_0.026_155)] p-6 lg:w-auto md:h-[240px] md:w-[320px]',
      className
    )}
    to={links.product}
    {...linkProps}
  >
    <Shot name="copied" className="w-full md:max-w-[230px]" sizes="272px" />
    <span className="flex flex-col gap-y-2">
      <span className="text-2xl leading-none font-medium tracking-tighter text-black-pure group-hover:underline group-hover:decoration-2 group-hover:underline-offset-4 lg:text-lg">
        What is Antifailure
      </span>
      <span className="text-[15px] leading-tight tracking-extra-tight text-gray-new-20">
        A temporary copy of your app for every pull request
      </span>
    </span>
  </Link>
);

export default MenuBanner;
