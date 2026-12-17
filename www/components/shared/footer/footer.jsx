'use client';

import { CmsSection } from '@/components/cms/Editable';
import { useCmsString } from '@/components/cms/CmsProvider';
import Container from '@/components/shared/container';
import Link from '@/components/shared/link';
import { useFooterMenus } from '@/components/shared/use-site-menus';
import LogoLightIcon from '@/icons/logo-light.inline.svg';
import { builtAuthoredPages } from '@/lib/authored-pages';
import { cn } from '@/utils/cn';

const linkClassName = cn(
  'group/link relative flex items-center whitespace-nowrap rounded-sm',
  'text-[15px] leading-none tracking-extra-tight text-gray-new-40',
  'transition-colors duration-200 hover:text-black-pure'
);

const Footer = () => {
  const { columns, legal } = useFooterMenus();
  const logoLabel = useCmsString('footer.logo.label', 'Antifailure home', {
    label: 'Footer logo accessible label',
    sectionId: 'footer',
  });
  const hasAuthoredPages = builtAuthoredPages().some((page) => page.kind === 'page');

  return (
    <CmsSection
      sectionId="footer"
      label="Footer"
      group="footer"
      as="footer"
      className="relative z-30 mt-auto border-t border-gray-new-90 bg-white safe-paddings font-sans"
    >
      <Container className="pt-12 3xl:pt-8 sm:pt-8" size="1920">
        <div className="flex justify-between gap-x-10 lg:flex-col lg:gap-y-12">
          <div className="flex flex-col items-start">
            <div className="mb-auto">
              <Link className="block w-fit" to="/" aria-label={logoLabel}>
                <LogoLightIcon className="sm:h-6 sm:w-auto" width={137} height={28} aria-hidden />
              </Link>
              <span className="mt-3.5 block text-[13px] leading-none tracking-extra-tight text-gray-new-40 xl:mt-3">
                Antifailure is open source on GitHub
              </span>
            </div>
            <p className="mt-8 max-w-146 text-[0.8125rem]/snug tracking-extra-tight text-gray-new-40">
              © Antifailure {new Date().getFullYear()}. MIT licensed, except the ee directory.
              Builds are reproducible and signed with cosign keyless.
            </p>
          </div>

          <div className="flex w-fit gap-x-[88px] xl:w-180 xl:shrink-0 xl:gap-x-6 lg:grid lg:w-full lg:grid-cols-4 lg:gap-y-10 md:grid-cols-2">
            {columns.map((column) => (
              <nav className="grid content-start gap-y-7 sm:gap-y-4" key={column.id} aria-label={column.heading}>
                <h2
                  className="text-xs leading-none font-semibold text-gray-new-10 uppercase"
                  data-cms-key={`footer.columns.${column.id}.heading`}
                >
                  {column.heading}
                </h2>
                <ul className="flex flex-col gap-y-5 sm:gap-y-0">
                  {column.items.map(({ id, href, text, description, icon }) => (
                    <li key={id} className="flex min-w-[148px] sm:min-w-0">
                      <Link className={cn(linkClassName, 'sm:py-3.5')} to={href}>
                        {icon && (
                          <span
                            className={cn(
                              icon,
                              'mr-2.5 inline-block size-4 bg-gray-new-30 group-hover/link:bg-black-pure'
                            )}
                            aria-hidden
                          />
                        )}
                        <span data-cms-key={`footer.columns.${column.id}.items.${id}.text`}>{text}</span>
                        {description && (
                          <span className="ml-1.5 text-gray-new-50 transition-colors duration-200 group-hover/link:text-gray-new-10">
                            {description}
                          </span>
                        )}
                      </Link>
                    </li>
                  ))}
                  {column.id === 'resources' && hasAuthoredPages && (
                    <li className="flex min-w-[148px] sm:min-w-0">
                      <Link className={cn(linkClassName, 'sm:py-3.5')} to="/pages">
                        Pages
                      </Link>
                    </li>
                  )}
                </ul>
              </nav>
            ))}
          </div>
        </div>
      </Container>
      <div className="mt-10 border-t border-gray-new-94 py-8 lg:mt-10">
        <Container
          className="flex flex-row justify-between gap-5 lg:w-full lg:flex-col-reverse lg:items-start"
          size="1920"
        >
          <Link className={linkClassName} to="https://antifailure.github.io/antifailure/">
            Service status
          </Link>
          <nav
            aria-label="Legal"
            className="flex w-full max-w-214 flex-wrap justify-between gap-x-6 gap-y-1 xl:max-w-180 lg:max-w-md lg:justify-start"
          >
            {legal.map((item) => (
              <Link key={item.id} className={cn(linkClassName, 'py-3.5 -my-3.5 lg:my-0 lg:py-3')} to={item.href}>
                <span data-cms-key={`footer.legal.${item.id}.text`}>{item.text}</span>
              </Link>
            ))}
          </nav>
        </Container>
      </div>
    </CmsSection>
  );
};

export default Footer;
