import LogoDarkIcon from '@/icons/logo-dark.inline.svg';
import LogoLightIcon from '@/icons/logo-light.inline.svg';
import { cn } from '@/utils/cn';

import Link from '@/components/shared/link';

const Logo = ({ className = null, width, height }) => (
  <Link className="block w-fit shrink-0 focus-visible:outline-offset-4" to="/">
    <span className="sr-only">Antifailure</span>
    <LogoLightIcon className={cn('dark:hidden', className)} width={width} height={height} aria-hidden />
    <LogoDarkIcon className={cn('hidden dark:block', className)} width={width} height={height} aria-hidden />
  </Link>
);

export default Logo;
