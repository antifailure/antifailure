import type { Model, V } from "./iso.ts";
/** The frog of the Antifailure team, made of cubes. It is 15 wide, 11 high and 15 long. */
const GREEN = { top: "#5fd02c", front: "#40b30c", side: "#2f8a0a" };
const DARK = { top: "#2f8a2a", front: "#1f6b20", side: "#174f1b" };
const PALE = { top: "#dff5c8", front: "#c9ee9f", side: "#a4cf78" };
const back = [4, 6, 7, 7, 8, 8, 8, 8, 8, 8, 8, 8, 7, 6];
const half = [2, 4, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 4, 3];
function cell(x: number, y: number, z: number, face: "top" | "front" | "side"): string | undefined {
  const s = Math.abs(x - 7);
  // eyes: white, with a black pupil that looks to the front
  if (y >= 7 && y <= 10 && z >= 8 && z <= 11 && s >= 2 && s <= 5) {
    if (y === 10 && (z === 8 || s === 5 || s === 2)) return undefined;
    if (z === 11 && face === "front" && y <= 9) return (s === 3 || s === 4) && y >= 8 ? "#0c110d" : "#ffffff";
    if (z === 11 && face === "side" && y <= 9) return "#dfe9e2";
    return GREEN[face];
  }
  // hind legs
  if (s >= 5 && s <= 7 && z >= 1 && z <= 7 && y <= 4 && !(y === 4 && (z < 2 || z > 5)) && !(s === 7 && (y === 4 || z === 7 || z === 1))) return DARK[face];
  if (s >= 5 && s <= 7 && z >= 7 && z <= 9 && y === 0) return DARK[face];
  // front legs
  if (s >= 3 && s <= 4 && z >= 10 && z <= 12 && y <= 2) return DARK[face];
  if (s >= 3 && s <= 5 && z >= 12 && z <= 13 && y === 0) return DARK[face];
  // body
  const top = back[z];
  if (top === undefined || y >= top) return undefined;
  const low = z < 9 ? 1 : 2;
  if (y < low) return undefined;
  const wide = half[z]! - (y === top - 1 ? 1 : 0) - (y === low ? 1 : 0);
  if (s > wide) return undefined;
  if (z >= 9 && y === 4 && face !== "top") return "#174f1b";
  if (z >= 9 && y < 4) return PALE[face];
  return GREEN[face];
}
/** Which way it looks: to the front, to the left or to the right. */
export function frog(m: Model, [x, y, z]: V, look: "front" | "left" | "right" = "front", unit = 0.5) {
  const at: V = [x - 7.5 * unit, y, z - 7.5 * unit];
  m.voxels(at, [15, 11, 15], unit, (a, b, c, face) => {
    if (look === "front") return cell(a, b, c, face);
    if (look === "left") return cell(c, b, 14 - a, face === "side" ? "front" : face === "front" ? "side" : face);
    return cell(14 - c, b, a, face);
  });
}
