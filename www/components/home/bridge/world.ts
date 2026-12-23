/* The bridge: thousands of boxes, drawn in one call, without a 3D library.
   frame(p, t) decides everything: p is how far the visitor has scrolled (0 to 1), t is the time in seconds.
   The same p and t always give the same picture, so scrolling back plays it backwards. */

type V3 = [number, number, number];
const clamp = (v: number, a = 0, b = 1) => Math.min(b, Math.max(a, v));
const span = (a: number, b: number, v: number) => clamp((v - a) / (b - a));
const ease = (u: number) => u * u * (3 - 2 * u);
const S = (a: number, b: number, v: number) => ease(span(a, b, v));
const mix = (a: number, b: number, u: number) => a + (b - a) * u;
const rnd = (n: number) => {
  const x = Math.sin(n * 127.1 + 311.7) * 43758.5453;
  return x - Math.floor(x);
};

const INK: V3 = [0.035, 0.055, 0.045];
const DAY: V3 = [0.9, 0.965, 0.925];
const GREEN: V3 = [0.235, 0.745, 0.02];
const PALE: V3 = [0.66, 0.9, 0.69];
const STEEL: V3 = [0.83, 0.9, 0.86];
const DEEP: V3 = [0.13, 0.31, 0.21];
const PAPER: V3 = [1, 1, 1];
const WRONG: V3 = [1, 0.42, 0.13];

/* ---------- what is built ---------- */
type Piece = { x: number; y: number; z: number; sx: number; sy: number; sz: number; at: number; deck: boolean; from: number; tilt: number };
const HALF = 30; // the gap is 60 wide
const BAD_X = 3.5;
const pieces: Piece[] = [];
let badPiece = 0;
{
  const add = (x: number, y: number, z: number, sx: number, sy: number, sz: number, at: number, deck = false, tilt = 0) =>
    pieces.push({ x, y, z, sx, sy, sz, at, deck, from: 0, tilt });
  for (const tx of [-14, 14])
    for (const z of [-4.6, 4.6])
      for (let k = 0; k < 32; k++) add(tx, -28 + k * 1.7, z, 2.3, 1.6, 2.1, k / 32 * 0.42);
  for (const tx of [-14, 14]) for (const y of [8, 15, 22]) for (let z = -3; z <= 3; z += 1.5) add(tx, y, z, 1.5, 1.3, 1.4, 0.4 + y / 300);
  for (let x = -HALF + 0.5; x < HALF; x++) {
    const near = 1 - Math.abs(x) / HALF;
    for (let z = -3; z <= 3; z++) {
      if (x === BAD_X && z === 0) badPiece = pieces.length;
      add(x, -0.5, z, 0.96, 0.9, 0.96, 0.3 + near * 0.5, true);
    }
    for (const z of [-3.6, 3.6]) add(x, 0.55, z, 0.96, 0.35, 0.22, 0.42 + near * 0.5, true);
    const ax = Math.abs(x);
    const height = (v: number) => (v <= 14 ? 4 + (v / 14) ** 2 * 21 : mix(25, 1, (v - 14) / 16));
    const cable = height(ax);
    const rise = (height(ax + 0.5) - height(Math.abs(ax - 0.5))) * Math.sign(x);
    for (const z of [-4.6, 4.6]) {
      add(x, cable, z, Math.hypot(1, rise) + 0.06, 0.6, 0.6, 0.46 + near * 0.34, false, Math.atan(rise));
      if (Math.round(x - 0.5) % 3 === 0 && ax !== 14) add(x, cable / 2, z, 0.2, Math.max(0.4, cable - 0.6), 0.2, 0.56 + near * 0.38, ax < 12);
    }
  }
}

/* ---------- who builds it ---------- */
const army: { x: number; z: number; r: number }[] = [];
for (const side of [-1, 1])
  for (let i = 0; i < 19; i++)
    for (let j = -9; j <= 9; j++) {
      if (Math.abs(j) < 2) continue;
      army.push({ x: side * (HALF + 4 + i * 2.5), z: j * 2.5, r: rnd(i * 31 + j * 7 + side) });
    }
pieces.forEach((q, i) => {
  // each piece comes from somebody on its own side
  let n = Math.floor(rnd(i + 5) * army.length);
  for (let k = 0; k < 24 && Math.sign(army[n]!.x) !== Math.sign(q.x || 1); k++) n = (n + 97) % army.length;
  q.from = n;
});

/* ---------- where the visitor looks from ---------- */
type Cam = [p: number, az: number, el: number, dist: number, x: number, y: number, z: number];
const CAMS: Cam[] = [
  [0, 32, 20, 138, 0, 1, 0],
  [0.14, 22, 16, 126, 0, 1, 0],
  [0.24, -12, 9, 104, 0, 1, 0],
  [0.36, -24, 14, 96, 0, -1, 0],
  [0.46, -10, 17, 92, 1, -4, 0],
  [0.55, 24, 24, 146, 0, -1, 13],
  [0.68, 32, 25, 136, 0, -3, 20],
  [0.75, 14, 30, 48, 3.5, 0, 0],
  [0.82, 8, 28, 52, 3.5, 1, 0],
  [0.89, -14, 17, 104, 0, 1, 0],
  [1, -34, 18, 140, 0, 2, 0],
];
const camera = (p: number) => {
  let i = 0;
  while (i < CAMS.length - 2 && p > CAMS[i + 1]![0]) i++;
  const a = CAMS[i]!;
  const b = CAMS[i + 1]!;
  const u = S(a[0], b[0], p);
  return a.map((v, k) => mix(v, b[k]!, u)) as Cam;
};

const MAX = 9000;
const FLOATS = 13; // place 3, size 3, turn 2, color 3, wire 1, alpha 1

const VERT = `#version 300 es
layout(location=0) in vec3 c; layout(location=1) in vec3 n; layout(location=2) in vec2 e;
layout(location=3) in vec3 at; layout(location=4) in vec3 size; layout(location=5) in vec2 turn; layout(location=6) in vec3 tint; layout(location=7) in vec2 kind;
uniform mat4 view; uniform vec3 eye;
out vec2 E; out vec2 L; out vec3 T; out float D; out float W; out float Y; flat out vec3 N; out float A;
mat3 rot(vec2 a){float s=sin(a.x),k=cos(a.x),u=sin(a.y),v=cos(a.y);return mat3(k,s,0.,-s,k,0.,0.,0.,1.)*mat3(1.,0.,0.,0.,v,u,0.,-u,v);}
void main(){mat3 r=rot(turn);vec3 w=at+r*(c*size);N=r*n;E=e;vec3 s=abs(n.x)>.5?size.zyx:abs(n.y)>.5?size.xzy:size;L=s.xy;T=tint;W=kind.x;A=kind.y;Y=w.y;D=distance(w,eye);gl_Position=view*vec4(w,1.);}`;
const FRAG = `#version 300 es
precision highp float;
in vec2 E; in vec2 L; in vec3 T; in float D; in float W; in float Y; flat in vec3 N; in float A;
uniform vec3 back; uniform vec3 line; uniform float reach; uniform float day;
out vec4 o;
void main(){
  vec2 d=(.5-abs(E))*L; vec2 f=fwidth(E*L); float edge=min(d.x/max(f.x,1e-4),d.y/max(f.y,1e-4));
  float ink=1.-smoothstep(.6,1.7,edge);
  float lit=.56+.44*max(0.,dot(N,normalize(vec3(-.35,.86,.45))))+.12*max(0.,N.z);
  vec3 k=T*mix(lit,min(1.,lit+.16),day);
  float far=smoothstep(reach*.7,reach*1.9,D);
  vec3 solid=mix(k,line,ink*.62*(1.-far));
  vec3 wire=mix(mix(back,T,.12),T,ink);
  vec3 q=mix(solid,wire,W);
  q=mix(q,back,max(far,smoothstep(-14.,-31.,Y)));
  o=vec4(mix(back,q,A),1.);
}`;

export function bridge(canvas: HTMLCanvasElement) {
  const gl = canvas.getContext("webgl2", { antialias: true, alpha: false, powerPreference: "high-performance" });
  if (!gl) return null;
  const shader = (kind: number, text: string) => {
    const s = gl.createShader(kind)!;
    gl.shaderSource(s, text);
    gl.compileShader(s);
    if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw new Error(gl.getShaderInfoLog(s) ?? "shader");
    return s;
  };
  const program = gl.createProgram()!;
  gl.attachShader(program, shader(gl.VERTEX_SHADER, VERT));
  gl.attachShader(program, shader(gl.FRAGMENT_SHADER, FRAG));
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(program) ?? "program");
  gl.useProgram(program);
  const U = (name: string) => gl.getUniformLocation(program, name);
  const u = { view: U("view"), eye: U("eye"), back: U("back"), line: U("line"), reach: U("reach"), day: U("day") };

  const box: number[] = [];
  for (let axis = 0; axis < 3; axis++)
    for (const s of [-1, 1]) {
      const corner = (a: number, b: number) => {
        const c = [0, 0, 0];
        const n = [0, 0, 0];
        c[axis] = s / 2;
        n[axis] = s;
        // the two directions along the face, in the order the shader reads the size in
        const [i, j] = axis === 0 ? [2, 1] : axis === 1 ? [0, 2] : [0, 1];
        c[i!] = a;
        c[j!] = b;
        box.push(...c, ...n, a, b);
      };
      const h = 0.5;
      corner(-h, -h); corner(h, -h); corner(h, h); corner(-h, -h); corner(h, h); corner(-h, h);
    }
  gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array(box), gl.STATIC_DRAW);
  [3, 3, 2].reduce((at, n, i) => {
    gl.enableVertexAttribArray(i);
    gl.vertexAttribPointer(i, n, gl.FLOAT, false, 32, at);
    return at + n * 4;
  }, 0);
  const data = new Float32Array(MAX * FLOATS);
  gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
  gl.bufferData(gl.ARRAY_BUFFER, data.byteLength, gl.DYNAMIC_DRAW);
  [3, 3, 2, 3, 2].reduce((at, n, i) => {
    gl.enableVertexAttribArray(i + 3);
    gl.vertexAttribPointer(i + 3, n, gl.FLOAT, false, FLOATS * 4, at);
    gl.vertexAttribDivisor(i + 3, 1);
    return at + n * 4;
  }, 0);
  gl.enable(gl.DEPTH_TEST);

  let count = 0;
  const put = (x: number, y: number, z: number, sx: number, sy: number, sz: number, c: V3, wire = 0, a = 1, r = 0, q = 0) => {
    if (count >= MAX) return;
    data.set([x, y, z, sx, sy, sz, r, q, c[0], c[1], c[2], wire, a], count++ * FLOATS);
  };
  const person = (x: number, y: number, z: number, step: number, c: V3, head: V3, wire = 0) => {
    const hop = Math.abs(Math.sin(step)) * 0.28;
    put(x, y + 0.68 + hop, z, 0.78, 1.25, 0.62, c, wire);
    put(x, y + 1.62 + hop, z, 0.56, 0.52, 0.56, head, wire);
  };
  /** How far a piece near the weak spot has fallen, b seconds after it gave way. */
  const fall = (q: Piece, b: number, i: number) => {
    if (!q.deck || Math.abs(q.x - BAD_X) > 9) return null;
    const s = b - Math.abs(q.x - BAD_X) * 0.085 - rnd(i) * 0.1;
    return s > 0 ? s : null;
  };

  const frame = (p: number, t: number, lean: [number, number]) => {
    count = 0;
    const w = canvas.width;
    const h = canvas.height;
    const day = S(0.865, 0.915, p);
    const back = INK.map((v, i) => mix(v, DAY[i]!, day)) as V3;
    // it builds itself while the visitor reads, and faster when they scroll
    const build = Math.max(0.3 + 0.7 * (1 - (1 - clamp(t / 11)) ** 1.6), S(0, 0.17, p));
    const broke = span(0.4, 0.485, p) * 2.6 * (1 - S(0.497, 0.545, p));
    const apart = S(0.5, 0.58, p) * (1 - S(0.7, 0.76, p));
    const copyBroke = span(0.635, 0.705, p) * 2.6;
    const known = S(0.7, 0.745, p);
    const swap = span(0.79, 0.855, p);

    // the two banks
    for (const s of [-1, 1]) {
      put(s * (HALF + 45), -15.5, 0, 90, 30, 58, day > 0.5 ? PALE : DEEP);
      put(s * (HALF + 45), -0.25, 0, 90, 0.5, 7.4, day > 0.5 ? STEEL : [0.2, 0.42, 0.29]);
    }

    // the bridge
    for (let i = 0; i < pieces.length; i++) {
      const q = pieces[i]!;
      const f = clamp((build * 1.12 - q.at) / 0.12);
      if (f <= 0) continue;
      let { x, y, z } = q;
      let r = q.tilt;
      let c: V3 = q.deck ? STEEL : q.sx < 0.3 ? PALE : GREEN;
      if (f < 1) {
        const a = army[q.from]!;
        const g = ease(f);
        x = mix(a.x, q.x, g);
        z = mix(a.z, q.z, g);
        y = mix(2.4, q.y, g) + Math.sin(g * Math.PI) * (13 + rnd(i) * 9);
        r = q.tilt + (1 - g) * 5;
        c = GREEN;
      }
      const down = broke > 0 ? fall(q, broke, i) : null;
      if (down) {
        y -= 17 * down * down;
        x += (rnd(i + 9) - 0.5) * 5 * down;
        z += (rnd(i + 3) - 0.5) * 5 * down;
        r = (rnd(i + 1) - 0.5) * 5 * down;
        if (y < -40) continue;
      }
      if (i === badPiece) {
        const seen = Math.max(span(0.4, 0.42, p) * (1 - S(0.5, 0.54, p)), known);
        c = c.map((v, k) => mix(v, WRONG[k]!, seen)) as V3;
        if (swap > 0) {
          // out with the weak piece, in with the new one
          const out = S(0, 0.48, swap);
          if (out < 1) put(x - out * 3, y + 9 * out - 32 * out * out * out, z + out * 13, q.sx, q.sy, q.sz, WRONG, 0, 1, out * 5, out * 3);
          const inn = S(0.38, 1, swap);
          if (inn > 0) put(mix(26, x, inn), y + (1 - inn) * 15, mix(-14, z, inn), q.sx, q.sy, q.sz, GREEN, 0, 1, (1 - inn) * 6);
          continue;
        }
        const big = 1 + known * 0.5;
        put(x, y + known * 0.35, z, q.sx * big, q.sy * big, q.sz * big, c, 0, 1, r);
        continue;
      }
      put(x, y, z, q.sx, q.sy, q.sz, c, 0, 1, r, (r - q.tilt) * 0.7);
    }

    // the copy, and the corners of the mark around it
    if (apart > 0.004) {
      const off = apart * 26;
      const gone = S(0.7, 0.76, p);
      for (let i = 0; i < pieces.length; i++) {
        const q = pieces[i]!;
        let { x, y, z } = q;
        let r = q.tilt;
        const down = copyBroke > 0 ? fall(q, copyBroke, i) : null;
        if (down) {
          y -= 17 * down * down;
          x += (rnd(i + 9) - 0.5) * 5 * down;
          r = (rnd(i + 1) - 0.5) * 5 * down;
          if (y < -40) continue;
        }
        const bad = i === badPiece && copyBroke > 0;
        put(x, y, z + off, q.sx, q.sy, q.sz, bad ? WRONG : GREEN, bad ? 0 : 1, 1 - gone, r);
      }
      const o = S(0.54, 0.6, p) * (1 - gone);
      if (o > 0)
        for (const x of [-34, 34])
          for (const y of [-27, 29]) {
            const l = 9 * o;
            put(x - Math.sign(x) * l / 2, y, off + 7, l, 1.3, 1.3, GREEN);
            put(x, y - Math.sign(y) * l / 2, off + 7, 1.3, l, 1.3, GREEN);
          }
      // the crowd that goes first
      const run = span(0.575, 0.7, p);
      for (let i = 0; i < 220; i++) {
        const s = i % 2 ? 1 : -1;
        const lane = ((i * 5) % 7) - 3;
        const x = s * (31 - run * 62 + Math.floor(i / 2) * 0.52 + rnd(i) * 1.5);
        if (Math.abs(x) > 30) continue;
        const hole = copyBroke > 0.1 && Math.abs(x - BAD_X) < clamp(copyBroke * 11, 0, 9);
        if (hole) continue;
        person(x, 0, lane + off, x * 2.2 + i, GREEN, PALE);
      }
    }

    // the army
    const busy = 1 - S(0.94, 1.05, build);
    const cheer = Math.max(S(0.79, 0.82, p) * (1 - S(0.87, 0.9, p)), 0);
    for (let i = 0; i < army.length; i++) {
      const a = army[i]!;
      const step = (busy || cheer) ? t * (3.4 + a.r) + a.r * 9 : a.r * 0.1;
      person(a.x, 0, a.z, (busy + cheer) > 0.02 ? step : 0, a.r > 0.86 ? PALE : GREEN, a.r > 0.86 ? GREEN : PALE);
    }

    // the customers: they stop where the bridge stopped, and cross when it holds
    const first = span(0.29, 0.43, p) * (1 - S(0.49, 0.54, p));
    if (first > 0) {
      const front = mix(-46, -7.5, first);
      for (let i = 0; i < 130; i++) {
        const x = front - Math.floor(i / 5) * 1.7 - rnd(i) * 0.7;
        person(x, 0, ((i % 5) - 2) * 1.25, first < 1 ? x * 2.4 + i : 0, PAPER, PAPER);
      }
    }
    const last = span(0.85, 0.99, p);
    if (last > 0) {
      const front = mix(-44, 74, last);
      for (let i = 0; i < 520; i++) {
        const x = front - Math.floor(i / 5) * 1.35 - rnd(i) * 0.6 + S(0.9, 1, last) * Math.sin(t * 0.7 + i) * 0.12;
        if (x < -76 || x > 76) continue;
        person(x, 0, ((i % 5) - 2) * 1.25, x * 2.4 + i, i % 9 === 0 ? GREEN : PAPER, i % 9 === 0 ? PALE : PAPER);
      }
    }

    // the camera
    const k = camera(p);
    const aspect = w / h;
    const wide = clamp(1.55 / aspect, 1, 2.35);
    const az = ((k[1] + lean[0] * 5) * Math.PI) / 180;
    const el = ((k[2] + lean[1] * 3) * Math.PI) / 180;
    const dist = k[3] * wide;
    // words stand at the left on a wide screen and above on a tall one, so the bridge steps aside
    const aside = aspect > 1.2 ? 0.23 : 0;
    const under = aspect > 1.2 ? 0.02 : 0.2;
    const at: V3 = [k[4], k[5], k[6]];
    const eye: V3 = [at[0] + Math.sin(az) * Math.cos(el) * dist, at[1] + Math.sin(el) * dist, at[2] + Math.cos(az) * Math.cos(el) * dist];
    const zf = 1 / Math.tan((34 * Math.PI) / 360);
    const near = 1;
    const far = 900;
    const norm = (v: V3): V3 => {
      const l = Math.hypot(...v);
      return [v[0] / l, v[1] / l, v[2] / l];
    };
    const cross = (a: V3, b: V3): V3 => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]];
    const dot = (a: V3, b: V3) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];
    const fz = norm([eye[0] - at[0], eye[1] - at[1], eye[2] - at[2]]);
    const fx = norm(cross([0, 1, 0], fz));
    const fy = cross(fz, fx);
    const m = (r: V3) => [...r, -dot(r, eye)];
    const [X, Y, Z] = [m(fx), m(fy), m(fz)] as [number[], number[], number[]];
    const view = new Float32Array(16);
    for (let c = 0; c < 4; c++) {
      const zc = Z[c]!;
      view[c * 4] = (X[c]! * zf) / aspect - zc * 2 * aside;
      view[c * 4 + 1] = Y[c]! * zf + zc * 2 * under;
      view[c * 4 + 2] = (zc * (far + near)) / (near - far) + (c === 3 ? (2 * far * near) / (near - far) : 0);
      view[c * 4 + 3] = -zc;
    }

    gl.viewport(0, 0, w, h);
    gl.clearColor(back[0], back[1], back[2], 1);
    gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT);
    gl.uniformMatrix4fv(u.view, false, view);
    gl.uniform3fv(u.eye, eye);
    gl.uniform3fv(u.back, back);
    gl.uniform3fv(u.line, INK);
    gl.uniform1f(u.reach, dist);
    gl.uniform1f(u.day, day);
    gl.bufferSubData(gl.ARRAY_BUFFER, 0, data, 0, count * FLOATS);
    gl.drawArraysInstanced(gl.TRIANGLES, 0, 36, count);
    return count;
  };
  return { frame, end: () => gl.getExtension("WEBGL_lose_context")?.loseContext() };
}
