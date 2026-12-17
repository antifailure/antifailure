'use client';

import { useState } from 'react';

import Button from '@/components/shared/button';
import CopiedIcon from '@/icons/home/copied.inline.svg';
import CopyIcon from '@/icons/home/copy.inline.svg';

const CopyCodeButton = ({ className, code = '', copyText = code }) => {
  const [isCopied, setIsCopied] = useState(false);

  const handleCopyToClipboard = () => {
    try {
      navigator.clipboard.writeText(copyText).catch(() => setIsCopied(false));
      setIsCopied(true);
      setTimeout(() => setIsCopied(false), 1500);
    } catch {
      setIsCopied(false);
    }
  };

  return (
    <Button className={className} theme="green-filled" size="new" onClick={handleCopyToClipboard}>
      $ {code}
      {isCopied ? (
        <CopiedIcon className="text-gray-new-20" aria-hidden />
      ) : (
        <CopyIcon className="text-gray-new-20" aria-hidden />
      )}
    </Button>
  );
};

export default CopyCodeButton;
