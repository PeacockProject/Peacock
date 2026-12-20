// Original 30 fps Lottie. Markers delimit actions, so a device that skips
// a step can enter at the beginning of the next action without replaying it.
const beats = {
  none: 0,
  mtp: 56,
  authorize: 86,
  adb: 118,
  fastboot: 152,
  download: 180,
  verify: 226,
  unlock: 262,
  flash: 288,
  wait: 348,
  success: 378,
  prp: 408,
  network: 430,
  disk: 472,
  confirm: 516,
  install: 552,
  done: 752,
  oobe: 790,
  attention: 854,
};
const end = 899;
const white = [0.94, 0.96, 1],
  silver = [0.73, 0.78, 0.86],
  dim = [0.4, 0.47, 0.56];
const paper = [0.1, 0.135, 0.18],
  dark = [0.035, 0.051, 0.075];
const zero = [0, 0],
  full = [100, 100];
const fixed = (k) => ({ a: 0, k });
const key = (...frames) => ({
  a: 1,
  k: frames.map(([t, value]) => ({
    t,
    s: [value].flat(),
    o: { x: [0.4], y: [0] },
    i: { x: [0.25], y: [1] },
  })),
});
const property = (v) => (v.a === undefined ? fixed(v) : v);
const pop = (t) => key([t, zero], [t + 9, [112, 112]], [t + 14, [96, 96]], [t + 19, full]);
const fade = (start, stop = end) => key([start, 0], [start + 7, 100], [stop - 7, 100], [stop, 0]);
const rect = (x, y, w, h, r = 0) => ({ ty: "rc", d: 1, p: fixed([x, y]), s: fixed([w, h]), r: fixed(r) });
const dot = (x, y, r) => ({ ty: "el", d: 1, p: fixed([x, y]), s: fixed([r * 2, r * 2]) });
function curve(vertices, closed = false) {
  return {
    c: closed,
    v: vertices.map((p) => p.slice(0, 2)),
    i: vertices.map((p) => [...(p[2] || zero)]),
    o: vertices.map((p) => [...(p[3] || zero)]),
  };
}
const line = (...points) => ({ ty: "sh", ks: fixed(curve(points)) });
const polygon = (...points) => ({ ty: "sh", ks: fixed(curve(points, true)) });
function ink(shape, color = white, width = 2.4, fill, reveal) {
  const it = Array.isArray(shape) ? [...shape] : [shape];
  if (width) it.push({ ty: "st", c: fixed(color), o: fixed(100), w: fixed(width), lc: 2, lj: 2 });
  if (fill) it.push({ ty: "fl", c: fixed(fill), o: fixed(100), r: 1 });
  if (reveal) it.push({ ty: "tm", s: fixed(0), e: reveal, o: fixed(0), m: 1 });
  it.push({ ty: "tr", p: fixed(zero), a: fixed(zero), s: fixed(full), r: fixed(0), o: fixed(100) });
  return { ty: "gr", it };
}
const solid = (shape, color = white) => ink(shape, color, 0, color);
const tick = (t, color = white) =>
  ink(line([-10, 0], [-3, 7], [11, -8]), color, 3, null, key([t, 0], [t + 12, 100]));

export function installation() {
  const layers = [];
  // Draw from back to front. Child coordinates are local to their device.
  function draw(nm, p, groups, { parent, s = full, r = 0, o = 100, ip = 0, op = end } = {}) {
    const ind = layers.length + 1;
    layers.unshift({
      nm,
      ind,
      ty: groups.length ? 4 : 3,
      parent,
      ip,
      op,
      st: 0,
      sr: 1,
      ks: { p: property(p), a: fixed(zero), s: property(s), r: property(r), o: property(o) },
      shapes: groups.slice().reverse(),
    });
    return ind;
  }

  // The loop of slack changes shape with the plug. It springs back on contact.
  const plug = [
    [0, 237, 153, -28],
    [15, 260, 163, -12],
    [24, 253, 160, -18],
    [41, 278, 163, 3],
    [55, 276, 162, 0],
    [62, 276, 166, 0],
    [69, 276, 143, 0],
    [73, 276, 147, 0],
    [81, 276, 145, 0],
  ];
  const cable = key(
    ...plug.map(([t, x, y]) => [
      t,
      curve([
        [154, 118, zero, [40, 0]],
        [211, 186, [-36, 0], [31, 0]],
        [x, y + 13, [0, 18]],
      ]),
    ]),
  );
  const wired = { op: 805, o: key([0, 100], [790, 100], [804, 0]) };
  draw("USB lead", zero, [ink({ ty: "sh", ks: cable }, silver, 3)], wired);
  draw(
    "USB-C plug",
    key(...plug.map(([t, x, y]) => [t, [x, y]])),
    [ink(rect(0, -3, 10, 8, 2), silver, 2, dark), solid(rect(0, 7, 16, 15, 4), white)],
    { ...wired, r: key(...plug.map(([t, x, y, r]) => [t, r])) },
  );

  const host = draw("Computer", key([0, [87, 82]], [804, [87, 82]], [822, [-112, 82]]), []);
  function laptop(name, items, opts = {}) {
    return draw(name, zero, items, { parent: host, ...opts });
  }
  laptop("Laptop case", [
    ink(rect(0, 0, 138, 92, 7), silver, 2.6, dark),
    ink(polygon([-81, 46], [81, 46], [73, 54], [-73, 54]), white, 2.2, paper),
    ink(line([-13, 48], [13, 48]), dim, 3),
    solid(dot(0, -39, 1.6), silver),
  ]);
  const device = draw(
    "Handset",
    key(
      [0, [276, 78]],
      [67, [276, 78]],
      [71, [276, 73]],
      [76, [276, 80]],
      [82, [276, 78]],
      [804, [276, 78]],
      [823, [171, 96]],
      [832, [183, 96]],
      [843, [180, 96]],
    ),
    [],
    {
      r: key(
        [0, -5],
        [42, -5],
        [55, 0],
        [68, 0],
        [72, 3],
        [83, 0],
        [314, 0],
        [325, 6],
        [332, -2],
        [342, 0],
        [804, 0],
        [815, -6],
        [826, 3],
        [840, 0],
        [854, 0],
        [860, 7],
        [865, -6],
        [870, 4],
        [875, -2],
        [883, 0],
      ),
      s: key([0, full], [804, full], [824, [129, 129]], [842, [120, 120]]),
    },
  );
  function phone(name, items, opts = {}) {
    return draw(name, zero, items, { parent: device, ...opts });
  }
  phone("Phone glass", [
    ink(rect(0, 0, 72, 134, 11), white, 2.6, dark),
    solid(dot(0, -58, 2.4), silver),
    ink(line([-10, 59], [10, 59]), silver, 2.5),
    ink(line([37, -22], [37, -6]), silver, 2),
  ]);
  laptop(
    "Listening",
    [-1, 0, 1].map((i) => solid(dot(i * 12, 0, 2.7), silver)),
    { o: fade(1, 82), op: 82 },
  );
  for (let i = 0; i < 3; i++) {
    const t = 69 + i * 4;
    draw(
      "Contact",
      key([t, [244, 143]], [t + 13, [219, 143 + (i - 1) * 20]]),
      [ink(line([-5, 0], [5, 0]), white, 2)],
      { r: (1 - i) * 36, ip: t, op: t + 11, o: key([t, 0], [t + 3, 100], [t + 11, 0]) },
    );
  }
  // A permission card lifts from the bottom; the press ripples outwards.
  phone(
    "USB permission",
    [
      ink(rect(0, 0, 56, 49, 5), silver, 2, paper),
      ink([line([-19, -13], [17, -13]), line([-19, -5], [4, -5])], silver, 2.7),
      solid(rect(10, 12, 21, 9, 4), white),
    ],
    { ip: 86, op: 132, s: pop(86), o: fade(86, 132) },
  );
  draw("Press", [10, 12], [ink(dot(0, 0, 10), white, 2)], {
    parent: device,
    ip: 118,
    op: 134,
    s: key([118, [40, 40]], [134, [220, 220]]),
    o: fade(118, 134),
  });
  laptop(
    "Debug shell",
    [ink(line([-38, -11], [-26, 0], [-38, 11]), white, 3), ink(line([-17, 11], [0, 11]), white, 3)],
    { ip: 77, op: 188, o: fade(77, 188) },
  );
  for (let i = 0; i < 3; i++) {
    const t = 119 + 5 * i;
    draw("Handshake", key([t, [254, 82]], [t + 20, [112, 82]]), [solid(rect(0, 0, 13, 5, 2))], {
      ip: t,
      op: t + 21,
      o: fade(t, t + 21),
    });
  }
  phone("Link accepted", [tick(131)], { ip: 131, op: 160, o: fade(131, 160) });
  const boot = [
    ink(rect(0, 0, 29, 29, 4), silver, 2.5),
    solid(rect(0, 0, 14, 14, 2)),
    ink(
      [-9, 0, 9].flatMap((x) =>
        [-1, 1].flatMap((d) => [line([x, d * 15], [x, d * 21]), line([d * 15, x], [d * 21, x])]),
      ),
      silver,
      2,
    ),
  ];
  phone("Bootloader", boot, { ip: 152, op: 269, s: pop(152), o: fade(152, 269) });

  // A folded image file downloads into the tray, is scanned, then takes
  // a curved flight across the gap. The same sheet lands in recovery.
  const sheet = draw(
    "Recovery image",
    key(
      [180, [87, 7]],
      [201, [87, 88]],
      [209, [87, 77]],
      [218, [87, 82]],
      [288, [87, 82]],
      [296, [78, 91]],
      [315, [185, 33]],
      [330, [276, 85]],
      [336, [276, 74]],
      [343, [276, 78]],
    ),
    [
      ink(polygon([-20, -26], [6, -26], [20, -12], [20, 26], [-20, 26]), white, 2.4, paper),
      ink(line([6, -26], [6, -12], [20, -12]), white, 2),
      ink([line([-11, -4], [8, -4]), line([-11, 4], [3, 4]), line([-11, 12], [11, 12])], silver, 2),
    ],
    {
      ip: 180,
      op: 356,
      o: fade(180, 356),
      r: key([180, -8], [203, 3], [215, 0], [288, 0], [298, -12], [317, 17], [333, -5], [344, 0]),
      s: key(
        [180, [45, 45]],
        [197, [93, 110]],
        [202, [115, 80]],
        [212, full],
        [288, full],
        [297, [105, 82]],
        [312, [85, 100]],
        [327, [75, 90]],
        [332, [98, 66]],
        [348, [80, 80]],
        [356, [80, 0]],
      ),
    },
  );
  draw("Signature scan", key([226, [0, -22]], [247, [0, 22]]), [ink(line([-27, 0], [27, 0]), white, 3.5)], {
    parent: sheet,
    ip: 226,
    op: 248,
    o: fade(226, 248),
  });
  draw("Verified stamp", [18, 17], [ink(dot(0, 0, 14), white, 2, paper), tick(248)], {
    parent: sheet,
    ip: 244,
    op: 303,
    s: pop(244),
    o: fade(244, 303),
  });
  phone("Lock body", [ink(rect(0, 8, 34, 24, 4), white, 2.4, paper), solid(dot(0, 8, 3))], {
    ip: 262,
    op: 307,
    o: fade(262, 307),
  });
  draw(
    "Shackle",
    key([262, [0, 0]], [287, [0, 0]], [298, [0, -9]]),
    [ink(line([-11, -4], [-11, -11, zero, [0, -15]], [11, -11, [0, -15]], [11, -4]), white, 3)],
    { parent: device, ip: 262, op: 307, o: fade(262, 307) },
  );
  laptop(
    "Write log",
    [
      ink(line([-38, -16], [-31, -10], [-38, -4]), white, 2.5),
      ink(line([-20, -10], [35, -10]), silver, 2.5, null, key([309, 0], [334, 100])),
      ink(line([-20, 2], [18, 2]), silver, 2.5, null, key([334, 0], [362, 100])),
      ink(line([-20, 14], [28, 14]), silver, 2.5, null, key([362, 0], [387, 100])),
    ],
    { ip: 308, op: 430, o: fade(308, 430) },
  );
  phone("Power cycle", [solid(rect(0, 0, 50, 3, 1))], {
    ip: 347,
    op: 378,
    o: fade(347, 378),
    s: key([347, full], [360, [8, 100]], [374, full]),
  });
  phone("Recovery ready", [ink(dot(0, 0, 20), silver, 2), tick(382)], {
    ip: 378,
    op: 418,
    s: pop(378),
    o: fade(378, 418),
  });

  // Recovery exposes the target volumes. Spread the stack, lift one,
  // then fold it into a dock that will receive the installed system.
  const volume = () => polygon([-28, 0], [0, -13], [28, 0], [0, 13]);
  for (let i = 0; i < 3; i++) {
    const t = 408 + i * 3;
    draw(
      "Volume " + (i + 1),
      key(
        [t, [0, 26]],
        [t + 14, [0, 10 - 10 * i]],
        [472, [0, 10 - 10 * i]],
        [500, [0, 24 - i * 24]],
        [516, [0, 24 - i * 24]],
        [545, [0, 39]],
      ),
      [ink(volume(), i === 2 ? white : silver, 2.2, i === 2 ? paper : dark)],
      {
        parent: device,
        ip: t,
        op: i === 2 ? 754 : 535,
        o: fade(t, i === 2 ? 754 : 535),
        s: key([472, full], [500, i === 2 ? [104, 104] : [80, 80]], [516, full], [546, [90, 22]]),
      },
    );
  }
  laptop("Network source", [solid(dot(0, 17, 4))], { ip: 430, op: 480, o: fade(430, 480) });
  for (let i = 0; i < 3; i++) {
    const radius = 14 + 12 * i,
      t = 430 + 7 * i;
    laptop(
      "Wireless wave",
      [
        ink(
          line(
            [-radius * 0.8, 17 - radius * 0.7, zero, [radius * 0.42, -radius * 0.44]],
            [radius * 0.8, 17 - radius * 0.7, [-radius * 0.42, -radius * 0.44]],
          ),
          white,
          3,
        ),
      ],
      { ip: t, op: 481, o: fade(t, 481), s: pop(t) },
    );
  }
  laptop(
    "Target list",
    [-17, 0, 17].map((y) => ink([rect(-30, y, 8, 8, 2), line([-17, y], [29, y])], silver, 2)),
    { ip: 472, op: 556, o: fade(472, 556) },
  );
  laptop("Selection", [ink(rect(0, -17, 86, 16, 4), white, 2)], { ip: 493, op: 556, o: fade(493, 556) });
  phone("Confirm target", [tick(527)], { ip: 524, op: 561, o: fade(524, 561) });

  // Six package tiles leave their slots on the host and seat in the phone.
  // They stay in place as the first-boot launcher opens.
  for (let i = 0; i < 6; i++) {
    const start = 568 + i * 30;
    const x = ((i % 3) - 1) * 31,
      y = i < 3 ? -14 : 14;
    const col = ((i % 2) - 0.5) * 26,
      row = 22 - 24 * Math.floor(i / 2);
    laptop("Package slot", [ink(rect(x, y, 21, 21, 4), dim, 1.6)], { ip: 552, op: 769, o: fade(552, 769) });
    const flight = key(
      [552, [87 + x, 82 + y]],
      [start, [87 + x, 82 + y]],
      [start + 5, [80 + x, 88 + y]],
      [start + 16, [187, 26 + i * 3]],
      [start + 24, [276 + col, 82 + row]],
      [start + 29, [276 + col, 78 + row]],
      [804, [276 + col, 78 + row]],
      [823, [171 + 1.29 * col, 96 + 1.29 * (row + 13)]],
      [832, [183 + 1.23 * col, 96 + 1.23 * (row + 13)]],
      [843, [180 + 1.2 * col, 96 + 1.2 * (row + 13)]],
    );
    // Keep the momentum through the apex.
    flight.k[2].o = { x: [0.48], y: [0] };
    flight.k[2].i = { x: [0.8], y: [0.65] };
    flight.k[3].to = [29, 0];
    flight.k[3].ti = [-8, -21];
    flight.k[2].to = [12, -28];
    flight.k[2].ti = [-34, 0];
    flight.k[3].o = { x: [0.25], y: [0.35] };
    draw(
      "Package " + (i + 1),
      flight,
      [
        ink(rect(0, 0, 18, 18, 4), white, 1.8, i % 3 === 0 ? white : paper),
        solid(dot(0, 0, 2.6), i % 3 === 0 ? paper : white),
      ],
      {
        ip: 552,
        op: 854,
        o: fade(552, 865),
        r: key([start, 0], [start + 5, -12], [start + 16, 32], [start + 25, -5], [start + 29, 0]),
        s: key(
          [start, full],
          [start + 5, [112, 82]],
          [start + 15, [90, 110]],
          [start + 24, [109, 80]],
          [start + 29, full],
          [804, full],
          [824, [128, 128]],
          [842, [120, 120]],
        ),
      },
    );
  }
  laptop("Installed", [tick(761), ink(dot(0, 0, 23), silver, 2)], {
    ip: 754,
    op: 812,
    o: fade(754, 812),
    s: pop(754),
  });
  phone(
    "First boot",
    [ink(rect(0, -36, 48, 15, 5), silver, 2), solid(dot(-15, -36, 3)), ink(line([-6, -36], [15, -36]), silver, 2)],
    { ip: 822, op: 854, o: fade(822, 865) },
  );
  phone("Stopped", [ink(dot(0, 0, 21), silver, 2), ink(line([0, -11], [0, 3]), white, 3), solid(dot(0, 11, 2))], {
    ip: 854,
    o: fade(854, 910),
    s: pop(854),
  });
  const names = Object.keys(beats);
  return {
    v: "5.12.2",
    nm: "Peacock installation",
    w: 360,
    h: 196,
    fr: 30,
    ip: 0,
    op: end,
    assets: [],
    layers,
    markers: names.map((cm, i) => ({ cm, tm: beats[cm], dr: (beats[names[i + 1]] ?? end) - beats[cm] })),
  };
}
