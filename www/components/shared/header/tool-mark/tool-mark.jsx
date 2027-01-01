import { cn } from '@/utils/cn';

/** A tool's own logo, in the color of the text beside it. The file is black, so the color comes from a mask.
 *  A class of your own sets the size too: two sizes on one mark would leave it to the order of the stylesheets. */
const ToolMark = ({ file, className = 'size-[18px]' }) => (
  <span
    className={cn('shrink-0 bg-current mask-contain mask-center mask-no-repeat', className)}
    style={{ maskImage: `url(/home/tools/${file})`, WebkitMaskImage: `url(/home/tools/${file})` }}
    aria-hidden
  />
);

export default ToolMark;
