// An icon named *.inline.svg is a React component (next.config.ts turns it into
// one); every other SVG is a static image import, as next/image types it.
declare module "*.inline.svg" {
  import type { FC, SVGProps } from "react";
  const Icon: FC<SVGProps<SVGSVGElement>>;
  export default Icon;
}
