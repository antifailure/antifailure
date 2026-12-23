"use client";

import dynamic from "next/dynamic";
import type { ReactNode } from "react";
import { Popup } from "./Popup";

// The film is only fetched by somebody who asks for it.
const Film = dynamic(() => import("./Film"), { ssr: false });

/** "Explain like I'm 5": plays the story of the bridge in a popup. */
export function Explain({ actions }: { actions: ReactNode }) {
  return (
    <Popup
      look="simple"
      label="Antifailure, explained simply"
      button={
        <>
          <img src="/home/robot.webp" width={101} height={96} alt="" />
          Explain like I’m 5
        </>
      }
    >
      <Film actions={actions} />
    </Popup>
  );
}

/** The recorded demo, in the same popup. The video is fetched when it is opened. */
export function Watch() {
  return (
    <Popup button="Watch it work" label="Antifailure demo video">
      <video className="br-video" src="/home/antifailure-demo.mp4" poster="/home/antifailure-demo.jpg" controls autoPlay playsInline />
    </Popup>
  );
}
