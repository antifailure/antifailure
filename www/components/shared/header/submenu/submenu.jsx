
import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import { cn } from '@/utils/cn';

import MenuBanner from '@/components/shared/header/menu-banner';
import MenuFeatureCards from '@/components/shared/header/menu-feature-cards';
import ToolMark from '@/components/shared/header/tool-mark';

const Submenu = ({
  menus,
  activeMenuIndex,
  containerHeight,
  submenuContainerRef,
  submenuLinkClassName,
  handleSubmenuNavigation,
  handleSubmenuEnter,
  handleSubmenuLeave,
}) => (
  <div
    className={cn(
      'main-navigation-submenu absolute top-full left-0 z-40 -mt-px w-full overflow-hidden',
      'border-b border-gray-new-90 bg-white dark:border-gray-new-20 dark:bg-black-pure',
      'transition-[height] duration-300 ease-[cubic-bezier(0.4,0,0.2,1)]',
      {
        'pointer-events-none': activeMenuIndex === null,
        'pointer-events-auto!': activeMenuIndex !== null,
      }
    )}
    style={{ height: `${containerHeight}px` }}
    onMouseEnter={handleSubmenuEnter}
    onMouseLeave={handleSubmenuLeave}
  >
    <div className="relative w-full" ref={submenuContainerRef}>
      {menus.map((menu, index) => {
        const isActive = activeMenuIndex === index;
        const sections = menu.sections || [];
        const isProduct = menu.id === 'product';

        return (
          <div
            className={cn(
              'absolute top-0 left-0 w-full',
              'transition-all duration-300 ease-[cubic-bezier(0.4,0,0.2,1)]',
              isActive ? 'active opacity-100' : 'pointer-events-none opacity-0'
            )}
            key={menu.id}
            id={`submenu-${index}`}
            role="navigation"
            aria-label={menu.text}
            aria-hidden={!isActive}
            data-submenu-panel
          >
            {sections.length > 0 && (
              <Container
                className="flex w-full gap-x-40 overflow-hidden pt-7 pb-20 xl:gap-x-8"
                size="1920"
              >
                <ul className="flex gap-x-[128px] pl-[195px] xl:gap-x-14 xl:pl-[143px]" role="menu">
                  {sections.map(({ id: sectionId, title, items, variant }, sectionIndex) => (
                    <li
                      key={sectionId}
                      className={cn(variant === 'cards' && 'flex flex-col')}
                      role="none"
                    >
                      {title && (
                        <span
                          className="mb-6 block text-[12px] leading-none font-medium tracking-snug text-gray-new-50 uppercase"
                          id={`submenu-${index}-section-${sectionIndex}`}
                          data-cms-key={`header.menus.${menu.id}.sections.${sectionId}.title`}
                        >
                          {title}
                        </span>
                      )}
                      {variant === 'cards' ? (
                        <MenuFeatureCards
                          className="w-[330px] xl:w-[290px]"
                          items={items}
                          withMenuSemantics
                          ariaLabelledBy={
                            title ? `submenu-${index}-section-${sectionIndex}` : undefined
                          }
                          linkProps={{
                            className: submenuLinkClassName,
                            tabIndex: isActive ? 0 : -1,
                            onKeyDown: handleSubmenuNavigation(index),
                          }}
                        />
                      ) : (
                        <ul
                          className={cn(
                            'flex flex-col gap-y-6',
                            variant === 'tools' && 'grid grid-cols-[auto_auto] gap-x-9 xl:gap-x-5'
                          )}
                          role="group"
                          aria-labelledby={
                            title ? `submenu-${index}-section-${sectionIndex}` : undefined
                          }
                        >
                          {items?.map(({ id, title, description, href, icon, isExternal }) => (
                            <li key={id} role="none">
                              <Link
                                className={cn(
                                  `group ${submenuLinkClassName} -mx-1 -my-3 grid gap-y-2 rounded px-1 py-3 text-[13px] leading-tight tracking-extra-tight text-gray-new-40 dark:text-gray-new-60`,
                                  variant !== 'tools' && 'min-w-[224px]',
                                  variant !== 'tools' && icon && 'max-w-[330px] xl:max-w-[232px]'
                                )}
                                to={href}
                                isExternal={isExternal}
                                role="menuitem"
                                tabIndex={isActive ? 0 : -1}
                                onKeyDown={handleSubmenuNavigation(index)}
                              >
                                <span
                                  className={cn(
                                    'flex items-center gap-x-2 text-lg leading-none font-medium text-black-pure transition-colors duration-200 group-hover:text-gray-new-20 dark:text-white dark:group-hover:text-gray-new-80',
                                    variant === 'tools' && 'text-base whitespace-nowrap'
                                  )}
                                >
                                  {icon && <ToolMark file={icon} />}
                                  <span data-cms-key={`header.menus.${menu.id}.sections.${sectionId}.items.${id}.title`}>{title}</span>
                                </span>
                                {description && (
                                  <span data-cms-key={`header.menus.${menu.id}.sections.${sectionId}.items.${id}.description`}>{description}</span>
                                )}
                              </Link>
                            </li>
                          ))}
                        </ul>
                      )}
                    </li>
                  ))}
                </ul>
                {isProduct && (
                  <MenuBanner
                    linkProps={{
                      className: submenuLinkClassName,
                      role: 'menuitem',
                      tabIndex: isActive ? 0 : -1,
                      onKeyDown: handleSubmenuNavigation(index),
                    }}
                  />
                )}
              </Container>
            )}
          </div>
        );
      })}
    </div>
  </div>
);

export default Submenu;
