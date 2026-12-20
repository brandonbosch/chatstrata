// One field of words. Every particle is a word-sized dash, so from a distance
// the field reads as lines of text. The hero lays the words down as folded
// strata; each section lifts some of them out into its own form and leaves the
// rest behind as a faint ghost of the layers. Local only: no network, no storage.

const TAU = Math.PI * 2;
const cv = document.getElementById("strata");
const ctx = cv.getContext("2d", { alpha: false });
const motionButton = document.getElementById("motion");
const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
let still = reduce;

// palette, as "r,g,b" so alpha can vary per word
const RGB = ["108,128,122", "147,167,160", "159,202,183", "108,196,185", "217,199,158", "201,147,130", "224,164,88", "238,246,241", "140,200,255"];
const DIM = 0, SOFT = 1, MINT = 2, TEAL = 3, SAND = 4, CLAY = 5, AMBER = 6, PALE = 7, ICE = 8;
const COL = RGB.map((c) => `rgb(${c})`);
const BG = "5,10,10";

// slot types: how a word in a form moves over time
const GHOST = 0, STRATA = 1, WIN = 2, FALL = 3, BED = 4, CELL = 5, QUERY = 6, BAR = 7, TXT = 8, SECRET = 9, LINE = 10;

const rng = (seed) => () => ((seed = (seed * 16807) % 2147483647) - 1) / 2147483646;
const sm = (x) => (x <= 0 ? 0 : x >= 1 ? 1 : x * x * (3 - 2 * x));
const wrap = (v, m) => ((v % m) + m) % m;

// word lengths in characters, weighted toward ordinary English words
function wordLen(r) {
  const u = r();
  return u < 0.12 ? 2 : u < 0.3 ? 3 : u < 0.5 ? 4 : u < 0.66 ? 5 : u < 0.78 ? 6 : u < 0.87 ? 7 : u < 0.94 ? 8 : 10;
}
// a ragged line of words between `from` and `to` (in characters): [[start, length], ...]
function words(r, to, from = 0) {
  const out = [];
  for (let x = from; ; ) {
    const n = wordLen(r);
    if (x + n > to) return out;
    out.push([x, n]);
    x += n + 1;
  }
}

let W = 0, H = 0, DPR = 1, wide = true;

// ---- forms: each returns slots {x, y, w, h, c, a, t, p, q} in viewport pixels ----

// 0 · strata: bands of text folded by one slow curve, a fault slipping the right block
function strata() {
  const r = rng(11);
  const R = wide ? { x: -8, y: H * 0.1, w: W + 16, h: H * 0.84 } : { x: -6, y: H * 0.05, w: W + 12, h: H * 0.52 };
  const cw = wide ? Math.min(8, Math.max(5, W / 190)) : Math.max(4.5, W / 64);
  const lh = cw * 2.5, hh = Math.max(1.2, cw * 0.26), cols = Math.floor(R.w / cw), lines = Math.floor(R.h / lh);
  const BANDS = [SAND, MINT, CLAY, TEAL, SOFT, SAND, MINT, TEAL, CLAY, PALE, MINT, SAND, TEAL, CLAY];
  const out = [];
  let band = 0, left = 2 + Math.floor(r() * 3);
  for (let L = 0; L < lines; L++) {
    if (left === 0) { band++; left = 2 + Math.floor(r() * 4); continue; } // the seam between two layers
    left--;
    const d = L / lines, col = BANDS[band % BANDS.length];
    for (const [s, n] of words(r, cols)) {
      if (r() < 0.05) continue;
      const u = (s + n / 2) / cols, x = R.x + s * cw;
      let y = R.y + L * lh + R.h * ((0.03 + 0.05 * d) * Math.sin(TAU * u * 0.85 + 0.5) + 0.014 * Math.sin(TAU * u * 2.6 + 1.9));
      if (u > 0.66 - 0.1 * d) y += lh * 1.6; // the fault
      let a = 0.4 + 0.5 * Math.pow(r(), 0.7);
      if (wide) a *= 0.22 + 0.78 * Math.max(sm((x / W - 0.1) / 0.45), sm((0.42 - y / H) / 0.15)); // quieter behind the hero text
      const c = r() < 0.8 ? col : r() < 0.5 ? DIM : SOFT;
      out.push({ x, y, w: n * cw, h: hh, c, a, t: STRATA, p: r(), q: band });
    }
  }
  return { slots: out, meta: { cw } };
}

// the region a section's form occupies; text keeps the left of the screen
function region() {
  return wide ? { x: W * 0.53, y: H * 0.17, w: W * 0.41, h: H * 0.66 } : { x: W * 0.06, y: H * 0.08, w: W * 0.88, h: H * 0.38 };
}
// fit a block of `cols` characters by `rows` lines into the region, centred
function fit(R, cols, rows, ratio = 2.4, max = 8) {
  const cw = Math.min(max, R.w / cols, R.h / (rows * ratio)), lh = cw * ratio;
  return { cw, lh, hh: Math.max(1.1, cw * 0.26), x: R.x + (R.w - cols * cw) / 2, y: R.y + (R.h - rows * lh) / 2 };
}

// 1 · six transcripts, scrolling as their tools write; the bottom row drains into the log
const SOURCES = ["claude code", "codex", "opencode", "oh my pi", "hermes", "claude.ai"];
function collect() {
  const r = rng(23), R = region();
  const WC = wide ? 24 : 18, GAP = 3, VIS = wide ? 8 : 5, BUF = VIS * 2 + 2;
  const cols = 3 * WC + 2 * GAP, rows = 2 * (VIS + 2) + 1 + 3.5 + 3;
  const F = fit(R, cols, rows);
  const { cw, lh, hh } = F, out = [], windows = [];
  for (let k = 0; k < 6; k++) {
    const row = Math.floor(k / 3), col = k % 3;
    const wx = F.x + col * (WC + GAP) * cw, wy = F.y + row * (VIS + 3) * lh;
    const top = wy + 1.6 * lh;
    windows.push({ x: wx, y: wy, top, h: VIS * lh, total: BUF * lh, speed: lh * (0.22 + ((k * 7) % 5) * 0.07), name: SOURCES[k] });
    // a transcript: short user turns, longer assistant turns, the odd tool call
    let L = 0;
    while (L < BUF) {
      const user = L % 2 === 0 ? r() < 0.75 : r() < 0.3;
      const n = user ? 1 + Math.floor(r() * 2) : 2 + Math.floor(r() * 3);
      for (let j = 0; j < n && L < BUF; j++, L++) {
        const tool = !user && j === 0 && r() < 0.35;
        const end = WC - 1 - (j === n - 1 ? Math.floor(r() * WC * 0.45) : Math.floor(r() * 3));
        if (user && j === 0) out.push({ x: wx + cw, y: top, w: cw * 0.7, h: hh, c: MINT, a: 0.95, t: WIN, p: L * lh, q: k });
        for (const [s, len] of words(r, end, user ? 3 : 1)) {
          const c = user ? (r() < 0.8 ? PALE : MINT) : tool ? (s === 1 ? TEAL : DIM) : r() < 0.85 ? SOFT : DIM;
          out.push({ x: wx + s * cw, y: top, w: len * cw, h: hh, c, a: user ? 0.9 : 0.6 + r() * 0.3, t: WIN, p: L * lh, q: k });
        }
      }
    }
  }
  // the log: three layers under the windows, fed by falling words
  const bedTop = F.y + (2 * (VIS + 3) + 3.5 - 1) * lh;
  [SAND, MINT, CLAY].forEach((c, L) => {
    for (const [s, len] of words(r, cols)) out.push({ x: F.x + s * cw, y: bedTop + L * lh, w: len * cw, h: hh, c, a: 0.55 + r() * 0.35, t: BED, p: r(), q: L });
  });
  for (let k = 3; k < 6; k++) {
    const w = windows[k], y0 = w.top + w.h + 0.4 * lh;
    for (let j = 0; j < 12; j++)
      out.push({ x: w.x + (2 + r() * (WC - 6)) * cw, y: y0, w: (1 + Math.floor(r() * 3)) * cw, h: hh, c: [SAND, MINT, CLAY][Math.floor(r() * 3)], a: 0.85, t: FALL, p: r(), q: bedTop - y0 - 0.6 * lh });
  }
  return { slots: out, meta: { cw, lh, windows, wc: WC, bedX: F.x, bedTop, bedW: cols * cw } };
}

// 2 · a result table; a cursor sweeps down and the rows that don't match fall away
const COLS = [["source", 11], ["project", 12], ["activity", 13], ["turns", 6], ["ended", 6]];
function query() {
  const r = rng(37), R = region();
  const ROWS = wide ? 16 : 9, cols = COLS.reduce((s, c) => s + c[1] + 2, 0) - 2, rows = ROWS + 5;
  const F = fit(R, cols, rows, 2.3);
  const { cw, lh, hh } = F, out = [];
  // the query itself, two lines
  for (let L = 0; L < 2; L++)
    for (const [s, len] of words(r, L ? cols - 14 : cols - 2, L ? 4 : 2)) out.push({ x: F.x + s * cw, y: F.y + L * lh, w: len * cw, h: hh, c: ICE, a: 0.85, t: QUERY, p: r(), q: 0 });
  const head = F.y + 3 * lh, starts = [];
  COLS.reduce((s, c) => (starts.push(s), s + c[1] + 2), 0);
  for (let row = 0; row < ROWS; row++) {
    const y = head + (row + 1.4) * lh, match = r() < 0.38 ? 1 : 0;
    COLS.forEach(([, width], ci) => {
      const x0 = F.x + starts[ci] * cw;
      if (ci === 3) { const n = 1 + Math.floor(r() * 3); out.push({ x: x0 + (width - n) * cw, y, w: n * cw, h: hh, c: SOFT, a: 0.6, t: CELL, p: row, q: match }); return; }
      if (ci === 4) { out.push({ x: x0, y, w: (r() < 0.5 ? 2 : 4) * cw, h: hh, c: SOFT, a: 0.6, t: CELL, p: row, q: match }); return; }
      const n = Math.min(width - 1, 4 + Math.floor(r() * (width - 4)));
      out.push({ x: x0, y, w: n * cw, h: hh, c: SOFT, a: 0.6, t: CELL, p: row, q: match });
    });
  }
  return { slots: out, meta: { cw, lh, x: F.x, y: F.y, w: cols * cw, head, rows: ROWS, starts } };
}

// 3 · Jev's answers to one typed question, as bars made of the words they describe
const ACTS = [["feature_impl", 0.29], ["bug_fix", 0.21], ["investigation", 0.15], ["refactor", 0.11], ["cli_work", 0.09], ["planning", 0.07], ["research_qa", 0.05], ["docs_writing", 0.03]];
const BAR_C = [MINT, SAND, TEAL, CLAY, MINT, SAND, TEAL, CLAY];
function classify() {
  const r = rng(53), R = region();
  const LABEL = 15, TRACK = wide ? 40 : 26, cols = LABEL + TRACK + 6, rows = ACTS.length * 4 + 2;
  const F = fit(R, cols, rows, 2.2);
  const { cw, lh, hh } = F, out = [], bars = [];
  ACTS.forEach(([name], b) => {
    const y = F.y + (2 + b * 4) * lh;
    bars.push({ name, y });
    for (let L = 0; L < 3; L++)
      for (const [s, len] of words(r, TRACK)) out.push({ x: F.x + (LABEL + s) * cw, y: y + L * lh * 0.62, w: len * cw, h: hh, c: BAR_C[b], a: 0.9, t: BAR, p: b, q: (s + len / 2) / TRACK });
  });
  return { slots: out, meta: { cw, lh, x: F.x, y: F.y, bars, trackX: F.x + LABEL * cw, trackW: TRACK * cw } };
}
function share(b, t) {
  return ACTS[b][1] * (1 + 0.14 * Math.sin(t * 0.33 + b * 1.7) + 0.06 * Math.sin(t * 0.81 + b * 0.6));
}

// 4 · a transcript with secrets in it; a scan line passes and each becomes a typed placeholder
const SECRETS = [["OPENAI_PROJECT_KEY", 22], ["EMAIL", 13], ["PASSWORD_ASSIGNMENT", 15], ["USERNAME", 6], ["IP", 11], ["HOSTNAME", 9]];
function redact() {
  const r = rng(71), R = region();
  const cols = wide ? 46 : 34, rows = wide ? 21 : 12;
  const F = fit(R, cols, rows, 2.4);
  const { cw, lh, hh } = F, out = [], secrets = [];
  const at = wide ? [1, 5, 8, 12, 15, 19] : [1, 4, 6, 8, 10, 11];
  let since = 0;
  for (let L = 0; L < rows; L++, since++) {
    if (since > 2 && !at.includes(L) && r() < 0.25) { since = -1; continue; } // a paragraph break
    const end = cols - Math.floor(r() * 10), ws = words(r, end);
    const si = at.indexOf(L), pick = si >= 0 && si < SECRETS.length ? 1 + Math.floor(r() * Math.max(1, ws.length - 3)) : -1;
    let shift = 0;
    ws.forEach(([s, len], j) => {
      if (j === pick) {
        const n = SECRETS[si][1];
        if (s + shift + n > cols) return;
        secrets.push({ name: SECRETS[si][0], x: F.x + (s + shift) * cw, y: F.y + L * lh, w: n * cw });
        out.push({ x: F.x + (s + shift) * cw, y: F.y + L * lh, w: n * cw, h: hh, c: CLAY, a: 1, t: SECRET, p: secrets.length - 1, q: 0 });
        shift += n - len;
        return;
      }
      if (s + shift + len > cols) return;
      out.push({ x: F.x + (s + shift) * cw, y: F.y + L * lh, w: len * cw, h: hh, c: r() < 0.88 ? SOFT : PALE, a: 0.55 + r() * 0.3, t: TXT, p: r(), q: 0 });
    });
  }
  return { slots: out, meta: { cw, lh, x: F.x, y: F.y, w: cols * cw, h: rows * lh, secrets } };
}
const scanAt = (m, t) => m.y - m.lh + wrap(t * 0.075, 1.35) * (m.h + m.lh * 2);

// ---- particles: the strata decide how many there are; other forms borrow ----
const FORMS = 6;
let N = 0, META = [];
let X, Y, Wd, Hh, Cc, Aa, Tt, Pp, Qq, D, U1, U2, U3;
const FIELDS = 9;

function build() {
  DPR = Math.min(devicePixelRatio || 1, 2);
  W = innerWidth; H = innerHeight; wide = W >= 900;
  cv.width = Math.round(W * DPR); cv.height = Math.round(H * DPR);
  ctx.setTransform(DPR, 0, 0, DPR, 0, 0);

  const base = strata(), forms = [base, collect(), query(), classify(), redact()];
  N = base.slots.length;
  X = []; Y = []; Wd = []; Hh = []; Cc = []; Aa = []; Tt = []; Pp = []; Qq = [];
  for (let k = 0; k < FORMS; k++) {
    X.push(new Float32Array(N)); Y.push(new Float32Array(N)); Wd.push(new Float32Array(N)); Hh.push(new Float32Array(N));
    Cc.push(new Uint8Array(N)); Aa.push(new Float32Array(N)); Tt.push(new Uint8Array(N)); Pp.push(new Float32Array(N)); Qq.push(new Float32Array(N));
  }
  const r = rng(97);
  D = new Float32Array(N); U1 = new Float32Array(N); U2 = new Float32Array(N); U3 = new Float32Array(N);
  for (let i = 0; i < N; i++) { D[i] = r(); U1[i] = r(); U2[i] = r(); U3[i] = r(); }
  const put = (k, i, s) => { X[k][i] = s.x; Y[k][i] = s.y; Wd[k][i] = s.w; Hh[k][i] = s.h; Cc[k][i] = s.c; Aa[k][i] = s.a; Tt[k][i] = s.t; Pp[k][i] = s.p; Qq[k][i] = s.q; };

  // particle i sits at a shuffled strata slot, so any prefix of particles is spread through every layer
  const order = base.slots.map((_, j) => j);
  for (let j = order.length - 1; j > 0; j--) { const m = Math.floor(r() * (j + 1)); [order[j], order[m]] = [order[m], order[j]]; }
  order.forEach((j, i) => put(0, i, base.slots[j]));
  const byPlace = (a, b) => a.y - b.y || a.x - b.x;

  for (let k = 1; k < 5; k++) {
    let slots = forms[k].slots;
    while (slots.length > N) slots.splice(Math.floor(r() * slots.length), 1);
    slots = slots.slice().sort(byPlace);
    const n = slots.length;
    // the borrowed words keep their top-to-bottom order, so each form reads as the layers re-sorting
    const used = Array.from({ length: n }, (_, i) => i).sort((a, b) => Y[0][a] - Y[0][b] || X[0][a] - X[0][b]);
    used.forEach((i, rank) => put(k, i, slots[rank]));
    for (let i = n; i < N; i++) { put(k, i, { x: X[0][i], y: Y[0][i], w: Wd[0][i], h: Hh[0][i], c: Cc[0][i], a: 0.07, t: GHOST, p: Pp[0][i], q: Qq[0][i] }); }
  }
  // 5 · every layer pressed into one seam: one binary, one archive
  // narrow: just above the install label, where it sits once the page is scrolled to the end
  const label = sections[5].querySelector(".label"), end = document.documentElement.scrollHeight - H;
  const cy = wide ? H * 0.21 : Math.max(H * 0.1, label.getBoundingClientRect().top + scrollY - end - 40), x0 = wide ? W * 0.06 : W * 0.04, lw = wide ? W * 0.88 : W * 0.92;
  for (let i = 0; i < N; i++) {
    const g = (U1[i] + U2[i] + U3[i] - 1.5) * 2.2;
    put(5, i, { x: x0 + ((X[0][i] + Wd[0][i] / 2) / W) * lw - Wd[0][i] * 0.25, y: cy + g * (wide ? 2.6 : 2), w: Wd[0][i] * 0.5, h: Hh[0][i], c: Cc[0][i], a: 0.12 + 0.22 * U3[i], t: LINE, p: U1[i], q: 0 });
  }
  META = [base.meta, forms[1].meta, forms[2].meta, forms[3].meta, forms[4].meta, { cy, x0, lw }];
  measure();
  ctx.fillStyle = `rgb(${BG})`; ctx.fillRect(0, 0, W, H);
}

// ---- scroll: which form, and how far into the next ----
const sections = [...document.querySelectorAll("[data-form]")];
let anchors = [];
function measure() {
  // wide: a form holds while its section is centred; narrow: while the section's top is, above its text
  anchors = sections.map((s) => s.offsetTop + (wide ? s.offsetHeight / 2 - H / 2 : 0));
  anchors[0] = 0;
  anchors[anchors.length - 1] = Math.min(anchors[anchors.length - 1], document.documentElement.scrollHeight - H);
}
function formAt(y) {
  if (y <= anchors[0]) return 0;
  for (let k = 0; k < anchors.length - 1; k++) {
    if (y < anchors[k + 1]) {
      const f = (y - anchors[k]) / (anchors[k + 1] - anchors[k]);
      return k + Math.min(1, Math.max(0, (f - 0.15) / 0.7)); // hold each form while its text is read
    }
  }
  return anchors.length - 1;
}

// ---- one word, in one form, at time t ----
let ox = 0, oy = 0, ow = 0, oh = 0, oc = 0, oa = 0;
function place(k, i, t) {
  ox = X[k][i]; oy = Y[k][i]; ow = Wd[k][i]; oh = Hh[k][i]; oc = Cc[k][i]; oa = Aa[k][i];
  const p = Pp[k][i], q = Qq[k][i], m = META[k];
  switch (Tt[k][i]) {
    case GHOST: case STRATA: case BED:
      oy += Math.sin(t * 0.22 + ox * 0.003 + q * 0.7) * 1.6;
      oa *= 0.82 + 0.18 * Math.sin(t * (0.4 + p) + p * TAU);
      break;
    case WIN: {
      const w = m.windows[q], rel = wrap(p - t * w.speed, w.total);
      oy = w.top + rel;
      oa *= rel > w.h ? 0 : Math.min(1, rel / (m.lh * 0.8), (w.h - rel) / (m.lh * 0.8));
      break;
    }
    case FALL: {
      const f = wrap(p + t * 0.16, 1);
      oy += f * q; oa *= Math.sin(Math.PI * f);
      break;
    }
    case CELL: {
      const cur = wrap(t * 1.5, m.rows + 6);
      if (Math.floor(cur) === p) { oc = PALE; oa = 0.95; }
      else if (p < cur) { if (q) { oc = ICE; oa = 0.85; } else { oc = DIM; oa = 0.18; } }
      break;
    }
    case QUERY:
      oa *= 0.75 + 0.25 * Math.sin(t * 0.9 + p * TAU);
      break;
    case BAR: {
      const on = q < share(p, t) / ACTS[0][1] / 1.16;
      if (!on) { oc = DIM; oa = 0.16; }
      break;
    }
    case SECRET:
      if (oy < scanAt(m, t)) { oc = AMBER; ox -= m.cw * 0.3; ow += m.cw * 0.6; oy -= m.cw * 0.4; oh = m.cw * 1.05; oa = 0.85; }
      break;
    case LINE:
      oy += Math.sin(t * 0.7 + p * TAU) * 0.7;
      ox += Math.sin(t * 0.13 + p * TAU) * 3;
      break;
  }
}

// ---- input: the cursor parts the layers, like a trowel ----
let mx = -1e4, my = -1e4, lmx = -1e4, lmy = -1e4, lens = 0, lensTarget = 0;
addEventListener("pointermove", (e) => {
  if (e.pointerType !== "mouse") return;
  mx = e.clientX; my = e.clientY; lensTarget = 1;
  if (lmx < -1e3) { lmx = mx; lmy = my; }
  if (still) kick();
});
document.documentElement.addEventListener("pointerleave", () => (lensTarget = 0));

// ---- overlays: the few real words each form needs ----
function text(s, x, y, c, a, size, align = "left") {
  if (a < 0.01) return;
  ctx.globalAlpha = a; ctx.fillStyle = COL[c]; ctx.textAlign = align;
  ctx.font = `${size}px Mono, ui-monospace, monospace`;
  ctx.fillText(s, x, y);
}
function overlay(k, w, t, keep) {
  if (w < 0.01) return;
  const m = META[k], fs = Math.max(9, Math.min(11, m.cw * 1.35)), a = w * keep;
  if (k === 1) {
    for (const win of m.windows) {
      text(win.name, win.x + m.cw, win.y + m.lh * 0.75, SOFT, 0.75 * a, fs);
      ctx.globalAlpha = 0.14 * a; ctx.strokeStyle = COL[SOFT]; ctx.lineWidth = 1;
      ctx.strokeRect(Math.round(win.x) + 0.5, Math.round(win.y - m.lh * 0.2) + 0.5, Math.round(m.cw * (m.wc - 1)), Math.round(win.top - win.y + win.h + m.lh * 0.5));
    }
    text("chatstrata-go.log/", m.bedX, m.bedTop - m.lh * 0.7, DIM, 0.8 * a, fs);
  } else if (k === 2) {
    text("›", m.x, m.y + fs * 0.4, ICE, a, fs + 2);
    COLS.forEach(([name], ci) => text(name, m.x + m.starts[ci] * m.cw, m.head + m.lh * 0.35, DIM, 0.85 * a, fs));
    ctx.globalAlpha = 0.18 * a; ctx.fillStyle = COL[SOFT]; ctx.fillRect(m.x, m.head + m.lh * 0.75, m.w, 1);
    const cur = Math.floor(wrap(t * 1.5, m.rows + 6));
    if (cur < m.rows) { ctx.globalAlpha = 0.07 * a; ctx.fillStyle = COL[ICE]; ctx.fillRect(m.x - m.cw, m.head + (cur + 1) * m.lh, m.w + m.cw * 2, m.lh * 0.85); }
  } else if (k === 3) {
    text("session-triage · primary_activity", m.x, m.y + m.lh * 0.4, DIM, 0.85 * a, fs);
    m.bars.forEach((b, j) => {
      const by = b.y + m.lh * 0.62 + fs * 0.35;
      text(b.name, m.trackX - m.cw * 1.5, by, SOFT, 0.85 * a, fs, "right");
      text(share(j, t).toFixed(2).slice(1), m.trackX + m.trackW + m.cw * 1.2, by, BAR_C[j], 0.9 * a, fs);
    });
  } else if (k === 4) {
    const sy = scanAt(m, t);
    if (sy > m.y - m.lh && sy < m.y + m.h) { ctx.globalAlpha = 0.3 * a; ctx.fillStyle = COL[AMBER]; ctx.fillRect(m.x - m.cw * 2, sy, m.w + m.cw * 4, 1); }
    for (const s of m.secrets) if (s.y < sy) text(`[REDACTED:${s.name}]`, s.x, s.y - m.cw * 1.1, AMBER, 0.75 * a, Math.max(8, fs - 1.5));
  }
}
function glow(x, y, rx, ry, rgb, a) {
  if (a < 0.002) return;
  ctx.save(); ctx.translate(x, y); ctx.scale(rx / ry, 1);
  const g = ctx.createRadialGradient(0, 0, 0, 0, 0, ry);
  g.addColorStop(0, `rgba(${rgb},${a})`); g.addColorStop(1, `rgba(${rgb},0)`);
  ctx.fillStyle = g; ctx.fillRect(-ry, -ry, ry * 2, ry * 2);
  ctx.restore();
}

// ---- HUD ----
const HUD = ["strata · every conversation", "collect · six sources", "query · read-only sql", "classify · typesafe jev", "redact · typed placeholders", "one binary · one archive"];
const hudLayer = document.getElementById("hud-layer"), hudName = document.getElementById("hud-name");
let hudLast = -1;
function hud(f) {
  const k = Math.min(FORMS - 1, Math.round(f));
  if (k === hudLast) return;
  hudLast = k; hudLayer.textContent = `layer 0${k} / 05`; hudName.textContent = HUD[k];
}

// ---- render ----
let clock = 4, last = 0, intro = reduce ? 1 : 0;
function frame(now) {
  if (!still) {
    const dt = last ? Math.min(0.05, (now - last) / 1000) : 0;
    clock += dt; intro = Math.min(1, intro + dt / 3.8);
  }
  last = still ? 0 : now;
  const t = reduce ? 40 : clock;
  const f = formAt(scrollY);
  const k0 = Math.floor(f), k1 = Math.min(FORMS - 1, k0 + 1), fr = f - k0;
  const keep = still ? 1 : 0.55; // words leave a short trail; alpha is scaled so a still word settles at its own value
  lens += (lensTarget - lens) * 0.05;
  lmx += (mx - lmx) * 0.1; lmy += (my - lmy) * 0.1;

  ctx.globalCompositeOperation = "source-over";
  ctx.globalAlpha = 1;
  ctx.fillStyle = still ? `rgb(${BG})` : `rgba(${BG},${keep})`;
  ctx.fillRect(0, 0, W, H);
  ctx.globalCompositeOperation = "lighter";

  // on a phone the text scrolls up over the form, so the form recedes as you read
  const recede = wide ? 1 : 1 - 0.75 * sm((scrollY - anchors[Math.round(f)]) / (H * 0.3));
  const wt = (k) => (k === k0 ? 1 - fr : k === k1 ? fr : 0) * intro * (k ? recede : 1);
  const m5 = META[5];
  glow(W / 2, m5.cy, m5.lw * 0.5, 26, "159,202,183", 0.05 * wt(5) * keep);
  glow(W / 2, m5.cy, m5.lw * 0.3, 6, "238,246,241", 0.14 * wt(5) * keep);

  const R = 110, lensOn = lens > 0.01;
  let lastC = -1;
  for (let i = 0; i < N; i++) {
    place(k0, i, t);
    let x = ox, y = oy, w = ow, h = oh, c = oc, a = oa;
    if (fr > 0) {
      const e = sm(fr * 1.6 - D[i] * 0.6);
      if (e > 0) {
        place(k1, i, t);
        x += (ox - x) * e; y += (oy - y) * e; w += (ow - w) * e; h += (oh - h) * e; a += (oa - a) * e;
        if (e > 0.5) c = oc;
        const arc = Math.sin(Math.PI * e); // lifted out of the layer, set down in the next form
        x += arc * (U1[i] - 0.5) * 70; y -= arc * (20 + U2[i] * 60);
      }
    }
    if (intro < 1) { // sediment settling on first load
      const e = sm(intro * 1.7 - D[i] * 0.7);
      y -= (1 - e) * (H * 0.25 + U3[i] * H * 0.35); a *= e;
    }
    if (lensOn) {
      const dx = x + w / 2 - lmx, dy = y - lmy;
      if (dx * dx + dy * dy < R * R) {
        const d = Math.sqrt(dx * dx + dy * dy), p = (R - d) / R;
        y += Math.sign(dy || 1) * p * p * 26 * lens; a = Math.min(1, a * (1 + p * lens));
      }
    }
    if (!wide && (Tt[k0][i] !== GHOST || Tt[k1][i] !== GHOST) && k0 + k1 > 0) a *= recede;
    if (a < 0.01) continue;
    ctx.globalAlpha = Math.min(1, a) * keep;
    if (c !== lastC) { lastC = c; ctx.fillStyle = COL[c]; }
    ctx.fillRect(x, y - h / 2, w, h);
  }

  ctx.globalCompositeOperation = "source-over";
  for (let k = 1; k < 5; k++) overlay(k, wt(k), t, keep);
  ctx.globalAlpha = 1;
  hud(f);
  if (!still) requestAnimationFrame(frame);
}
let queued = false;
function kick() { if (!queued) { queued = true; requestAnimationFrame((n) => { queued = false; frame(n); }); } }
const onScroll = () => kick();
function setStill(v) {
  still = v;
  if (v) intro = 1;
  motionButton.textContent = v ? "resume motion" : "pause motion";
  motionButton.setAttribute("aria-pressed", String(v));
  if (v) { addEventListener("scroll", onScroll, { passive: true }); kick(); }
  else { removeEventListener("scroll", onScroll); requestAnimationFrame(frame); }
}

build();
addEventListener("resize", () => { build(); if (still) kick(); });
if (!reduce) { motionButton.hidden = false; motionButton.addEventListener("click", () => setStill(!still)); }
if (still) setStill(true); else requestAnimationFrame(frame);
document.fonts?.load("10px Mono").then(() => still && kick());

// ---- text arrives as its section does ----
const io = new IntersectionObserver((es) => es.forEach((e) => e.isIntersecting && e.target.classList.add("in")), { threshold: 0.25 });
sections.forEach((s) => io.observe(s));

document.querySelectorAll("[data-copy]").forEach((b) =>
  b.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText("curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | sh"); b.textContent = "copied"; }
    catch { b.textContent = "select it"; }
    setTimeout(() => (b.textContent = "copy"), 1600);
  })
);
