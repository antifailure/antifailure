import Container from '@/components/shared/container';
import Logo from '@/components/shared/logo';

import HeaderWrapper from '@/components/shared/header/header-wrapper';
import MobileMenu from '@/components/shared/header/mobile-menu';
import Navigation from '@/components/shared/header/navigation';
import Sidebar from '@/components/shared/header/sidebar';

const Header = ({ className = null, isSticky = false, isStickyOverlay = false }) => (
  <>
    <HeaderWrapper className={className} isSticky={isSticky} isStickyOverlay={isStickyOverlay}>
      <Container
        className="static! z-10 flex w-full items-center justify-between md:px-8 sm:px-5"
        size="1920"
      >
        <div className="flex items-center gap-x-[92px] xl:gap-x-10">
          <Logo width={137} height={28} />
          <Navigation />
        </div>
        <Sidebar />
      </Container>
    </HeaderWrapper>
    <MobileMenu />
  </>
);

export default Header;
