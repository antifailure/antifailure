"use client";

import { useState } from "react";
import { Card, Empty } from "@/components/ui";
import { clock, LEAD_SECONDS, startOf, type Moment } from "@/lib/watch-moment";

/**
 * The recording a link from a pull request opens, at the second it names.
 *
 * It does not start by itself. The first picture shown is already the place,
 * and a video that begins to move while somebody is still reading the page is
 * past it by the time they look.
 */
export function Recording({ moment, href, workflow }: { moment: Moment; href: string | null; workflow: string }) {
  const [broken, setBroken] = useState(false);
  if (href === null || broken) {
    return (
      <Card title="Recording">
        <Empty title={href === null ? "This recording is gone" : "This recording could not be played"}>
          {href === null
            ? "Recordings are deleted after the time set in Settings. The results of the run are below."
            : "Reload the page to try again. The file is also listed under Artifacts."}
        </Empty>
      </Card>
    );
  }
  return (
    <Card
      title="Recording"
      note={moment.at === null ? workflow : `${workflow}. The last step happened at ${clock(moment.at)}. The video starts ${LEAD_SECONDS} seconds before it.`}
    >
      <video
        key={href}
        src={href}
        controls
        muted
        playsInline
        preload="metadata"
        aria-label={`Recording of ${workflow}`}
        className="block aspect-[1280/800] w-full bg-card"
        onLoadedMetadata={(e) => {
          e.currentTarget.currentTime = startOf(moment.at, e.currentTarget.duration);
        }}
        onError={() => setBroken(true)}
      />
    </Card>
  );
}
