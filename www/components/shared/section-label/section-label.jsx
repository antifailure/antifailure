import Image from 'next/image';

import LabelArrow from '@/icons/arrow-label.inline.svg';
import antifailureMark from '@/icons/home/antifailure-mark.svg';
import { cn } from '@/utils/cn';

const themeClassName = {
  white: 'text-gray-new-80',
  black: 'text-gray-new-20',
};

const iconMap = {
  arrow: () => (
    <LabelArrow
      className="block h-3.5 w-3 flex-none text-[#33bf00] md:size-2.5"
      aria-hidden="true"
      focusable="false"
    />
  ),
  mark: () => (
    <Image
      className="size-4 sm:size-2.5"
      src={antifailureMark}
      width={20}
      height={20}
      alt=""
    />
  ),
};

const SectionLabel = ({ className, theme = 'black', icon = 'arrow', children }) => {
  const IconRenderer = iconMap[icon] ?? iconMap.arrow;

  return (
    <div
      className={cn(
        'flex h-3.5 gap-2 md:h-2.5 md:gap-1.5',
        icon === 'mark' ? 'items-center' : 'items-end',
        themeClassName[theme],
        className
      )}
    >
      <IconRenderer />
      <span className="font-mono text-xs leading-none font-medium uppercase md:text-[10px]">
        {children}
      </span>
    </div>
  );
};

export default SectionLabel;
