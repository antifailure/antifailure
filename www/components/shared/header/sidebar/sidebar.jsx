'use client';

import Button from '@/components/shared/button';
import Link from '@/components/shared/link';
import GitHubIcon from '@/icons/github.inline.svg';
import { useHeaderActions } from '@/components/shared/use-site-menus';
import { cn } from '@/utils/cn';

const Sidebar = ({ className }) => {
  const { actions, github } = useHeaderActions();

  return (
    <div className={cn('flex items-center gap-x-8 xl:gap-x-5 lg:hidden', className)}>
      <Link
        className="group flex items-center gap-1.5 rounded-sm tracking-extra-tight max-[1100px]:hidden text-black-pure transition-colors duration-200 hover:text-gray-new-30"
        to={github.href}
        target="_blank"
        rel="noopener noreferrer"
      >
        <GitHubIcon
          width={18}
          height={18}
          className="text-gray-new-20 transition-colors group-hover:text-gray-new-30"
          aria-hidden
        />
        <span className="text-sm leading-none tracking-extra-tight" data-cms-key="header.github.text">
          {github.label}
        </span>
      </Link>
      <div className="flex gap-x-3.5 xl:gap-x-2">
        {actions.map(({ id, text, href }, index) => (
          <Button
            key={id}
            className="h-9 px-[18px]"
            to={href}
            theme={index === actions.length - 1 ? 'white-filled-multi' : 'outlined'}
            size="xxs"
          >
            <span data-cms-key={`header.actions.${id}.text`}>{text}</span>
          </Button>
        ))}
      </div>
    </div>
  );
};

export default Sidebar;
