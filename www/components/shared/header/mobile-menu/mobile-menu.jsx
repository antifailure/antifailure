'use client';

import { AnimatePresence, LazyMotion, domAnimation, m } from 'motion/react';
import { useContext, useState } from 'react';

import Button from '@/components/shared/button';
import Link from '@/components/shared/link';
import { TopbarContext } from '@/contexts/topbar-context';
import useMobileMenu from '@/hooks/use-mobile-menu';
import ChevronIcon from '@/icons/chevron-down-thin.inline.svg';
import { cn } from '@/utils/cn';

import Burger from '@/components/shared/header/burger';
import MenuBanner from '@/components/shared/header/menu-banner';
import MenuFeatureCards from '@/components/shared/header/menu-feature-cards';
import ToolMark from '@/components/shared/header/tool-mark';
import { useHeaderActions, useHeaderMenus } from '@/components/shared/use-site-menus';

const ANIMATION_DURATION = 0.2;

const MobileMenuItem = ({ id: menuId, text, href, sections }) => {
  const [isMenuItemOpen, setIsMenuItemOpen] = useState();
  const hasSubmenu = sections?.length > 0;
  const Tag = hasSubmenu ? Button : Link;
  const isProduct = menuId === 'product';

  const handleMenuItemClick = () => {
    if (hasSubmenu) {
      setIsMenuItemOpen(!isMenuItemOpen);
    }
  };

  return (
    <li
      className={cn(
        'shrink-0 overflow-hidden border-b border-gray-new-94 last:border-b-0 dark:border-gray-new-20',
        { 'pb-14 sm:pb-10': isMenuItemOpen }
      )}
    >
      <Tag
        className="relative flex w-full items-center py-7 text-2xl leading-none font-medium tracking-extra-tight sm:py-5 sm:text-xl"
        to={hasSubmenu ? undefined : href}
        aria-expanded={hasSubmenu ? Boolean(isMenuItemOpen) : undefined}
        {...(hasSubmenu ? { handleClick: handleMenuItemClick } : {})}
      >
        {text}
        {hasSubmenu && <ChevronIcon className="ml-auto text-gray-new-30 dark:text-gray-new-70" />}
      </Tag>
      <LazyMotion features={domAnimation}>
        {hasSubmenu && (
          <AnimatePresence>
            {isMenuItemOpen && (
              <m.div
                initial={{ height: 0, opacity: 0 }}
                animate={{ height: 'auto', opacity: 1 }}
                exit={{ height: 0, opacity: 0 }}
                transition={{ duration: ANIMATION_DURATION }}
                className="flex gap-x-3.5 md:flex-col md:gap-y-9"
              >
                <ul className="grid w-full grid-cols-2 gap-x-8 gap-y-9 pt-3 md:grid-cols-1 sm:grid-cols-2 xs:grid-cols-1">
                  {sections.map(({ id: sectionId, title, items, variant }) => (
                    <li
                      key={sectionId}
                      className={cn(
                        variant === 'cards' && 'flex flex-col md:col-span-full',
                        variant === 'tools' && 'col-span-full'
                      )}
                    >
                      {title && (
                        <h3 className="mb-5 text-[10px] leading-none tracking-snug text-gray-new-50 uppercase">
                          {title}
                        </h3>
                      )}
                      {variant === 'cards' ? (
                        <MenuFeatureCards
                          items={items}
                          className="w-full flex-col gap-y-4 md:flex-row md:gap-x-4 sm:max-w-[480px] sm:flex-col sm:gap-y-6"

                        />
                      ) : (
                        <ul className={cn('flex flex-col gap-5', variant === 'tools' && 'grid grid-cols-[auto_auto] gap-x-4 gap-y-0')}>
                          {items.map(({ id, title, description, href: to, icon, isExternal }) => (
                            <li key={id}>
                              <Link
                                className={cn(
                                  'grid gap-y-2 text-[13px] leading-tight tracking-snug text-gray-new-40 dark:text-gray-new-60',
                                  variant === 'tools' && 'h-11 content-center'
                                )}
                                to={to}
                                isExternal={isExternal}
                              >
                                <span className="flex items-center gap-x-2 text-lg leading-none font-medium tracking-extra-tight text-black-pure dark:text-white sm:text-base">
                                  {icon && <ToolMark file={icon} />}
                                  {title}
                                </span>

                                {description}
                              </Link>
                            </li>
                          ))}
                        </ul>
                      )}
                    </li>
                  ))}
                </ul>
                {isProduct && <MenuBanner />}
              </m.div>
            )}
          </AnimatePresence>
        )}
      </LazyMotion>
    </li>
  );
};

const MobileMenu = () => {
  const { isMobileMenuOpen, toggleMobileMenu } = useMobileMenu();
  const { hasTopbar } = useContext(TopbarContext);
  const menuItems = useHeaderMenus();
  const { actions } = useHeaderActions();

  return (
    <>
      <div className="absolute top-1.5 right-5.5 z-50 hidden gap-5 lg:flex lg:items-center lg:gap-x-4 sm:right-2.5">
        <Burger
          className="relative flex text-black dark:text-white"
          dataTest="mobile-menu-toggle"
          isToggled={isMobileMenuOpen}
          isNewDesign
          onClick={toggleMobileMenu}
        />
      </div>
      {isMobileMenuOpen && (
        <nav
          className="fixed inset-0 z-40 hidden flex-col justify-between bg-white safe-paddings dark:bg-black-pure lg:flex"
          onClick={(event) => {
            // a link to a part of a page may not change the path, which is what closes the menu otherwise
            if (event.target.closest('a')?.hash) toggleMobileMenu();
          }}
        >
          <div
            className={cn('relative h-full pt-14 pb-[165px] sm:pb-[141px]', {
              'pt-[104px]': hasTopbar,
            })}
          >
            <ul className="no-scrollbars flex h-full flex-col overflow-y-auto px-8 pt-1 sm:px-5 sm:pt-3">
              {menuItems.map((item) => (
                <MobileMenuItem key={item.id} {...item} />
              ))}
            </ul>
            <div className="absolute inset-x-0 bottom-0 grid grid-cols-2 gap-x-6 gap-y-3 border-t border-gray-new-94 bg-white p-8 dark:border-gray-new-20 dark:bg-black-pure sm:gap-x-3 sm:p-5">
              {actions.map(({ id, text, href }, index) => (
                <Button
                  key={id}
                  className={cn(
                    'h-11 px-[18px]',
                    index < actions.length - 1
                      ? 'border border-gray-new-40'
                      : actions.length % 2 === 1 && 'col-span-2'
                  )}
                  to={href}
                  theme={index < actions.length - 1 ? 'transparent' : 'white-filled-multi'}
                  size="xxs"
                >
                  <span data-cms-key={`header.actions.${id}.text`}>{text}</span>
                </Button>
              ))}
            </div>
          </div>
        </nav>
      )}
    </>
  );
};

export default MobileMenu;
