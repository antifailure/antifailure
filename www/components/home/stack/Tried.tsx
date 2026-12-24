/** A check mark or a cross in a circle, for something that was tried. */
export function Tried({ bad }: { bad?: boolean }) {
  return (
    <svg className={bad ? "tried bad" : "tried"} viewBox="0 0 16 16" role="img" aria-label={bad ? "Failed" : "Worked"}>
      <path d={bad ? "M4 4l8 8M12 4l-8 8" : "M3 8.5l3.3 3.3L13 4.8"} />
    </svg>
  );
}
