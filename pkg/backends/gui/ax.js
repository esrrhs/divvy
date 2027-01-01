// divvy macOS accessibility helper, run with: osascript -l JavaScript ax.js <action> [args…]
// Actions:
//   trusted                     -> {trusted}
//   list                        -> [{pid,hwnd,title,process,width,height,minimized,visible}]
//   restore <pid> <windowIndex> -> {ok}
//   click-name <pid> <windowIndex> <nameRegex> -> {ok,name?,reason?}
//   click-xy <pid> <windowIndex> <fromLeft> <fromBottom> -> {ok,reason?}
//   bounds <pid> <windowIndex> -> {ok,x,y,w,h,reason?}
//   ocr <pngPath>               -> {width,height,lines:[{text,x,y,w,h}]}
//
// Windows have no HWND on macOS; divvy encodes them as pid*1000 + (1-based
// System Events window index), and every action re-resolves the window from
// that pair.

ObjC.import('ApplicationServices');
ObjC.import('AppKit');
ObjC.import('CoreGraphics');
ObjC.import('Foundation');
ObjC.import('Vision');
ObjC.import('unistd');

const MAX_NODES = 6000;
const BUTTON_ROLES = {
  AXButton: true, AXLink: true, AXMenuItem: true, AXCheckBox: true,
  AXRadioButton: true, AXTab: true, AXPopUpButton: true, AXMenuButton: true,
};

function run(argv) {
  const action = argv[0];
  if (action === 'trusted') {
    return JSON.stringify({ trusted: !!$.AXIsProcessTrusted() });
  }
  const se = Application('System Events');
  switch (action) {
    case 'list':
      return JSON.stringify(listWindows(se));
    case 'restore':
      return JSON.stringify(restore(se, parseInt(argv[1], 10), parseInt(argv[2], 10)));
    case 'click-name':
      return JSON.stringify(clickName(se, parseInt(argv[1], 10), parseInt(argv[2], 10), argv[3]));
    case 'click-xy':
      return JSON.stringify(clickXY(se, parseInt(argv[1], 10), parseInt(argv[2], 10), parseFloat(argv[3]), parseFloat(argv[4])));
    case 'bounds':
      return JSON.stringify(windowBounds(se, parseInt(argv[1], 10), parseInt(argv[2], 10)));
    case 'count':
      return JSON.stringify(contentCount(se, parseInt(argv[1], 10), parseInt(argv[2], 10)));
    case 'ocr':
      return JSON.stringify(ocrImage(argv[1]));
    default:
      throw new Error('unknown action: ' + action);
  }
}

// Apple Vision reads the captured window without requiring an external OCR
// executable. Vision uses a bottom-left normalized coordinate space; divvy's
// click logic expects capture pixels from the top-left, so convert each box.
function ocrImage(path) {
  const data = $.NSData.dataWithContentsOfFile(path);
  if (!data) throw new Error('cannot read screenshot: ' + path);
  const image = $.NSBitmapImageRep.imageRepWithData(data);
  if (!image) throw new Error('cannot decode screenshot: ' + path);
  const width = Number(image.pixelsWide);
  const height = Number(image.pixelsHigh);
  const full = $.VNRecognizeTextRequest.alloc.init;
  const card = $.VNRecognizeTextRequest.alloc.init;
  for (const request of [full, card]) {
    request.recognitionLanguages = $([ 'zh-Hans', 'zh-Hant', 'en-US' ]);
    request.recognitionLevel = $.VNRequestTextRecognitionLevelAccurate;
    request.usesLanguageCorrection = true;
  }
  // WorkBuddy's claim button is a 10-ish point label on a card in the
  // lower-left. A second request focused on that area avoids Vision dropping
  // the small text when it tries to recognize the whole 2K window at once.
  const cardRegion = { x: 0, y: 0, w: 0.16, h: 0.20 };
  card.regionOfInterest = $.CGRectMake(cardRegion.x, cardRegion.y, cardRegion.w, cardRegion.h);
  const handler = $.VNImageRequestHandler.alloc.initWithURL_options
    ? $.VNImageRequestHandler.alloc.initWithURL_options($.NSURL.fileURLWithPath(path), $())
    : $.VNImageRequestHandler.alloc.initWithURLOptions($.NSURL.fileURLWithPath(path), $());
  const failure = Ref();
  if (!handler.performRequests_error
    ? !handler.performRequestsError($([full, card]), failure)
    : !handler.performRequests_error($([full, card]), failure)) {
    throw new Error('Vision OCR failed: ' + String(ObjC.unwrap(failure[0])));
  }
  const lines = [];
  const append = (request, region) => {
    const observations = request.results || $([]);
    for (let i = 0; i < observations.count; i++) {
      const observation = observations.objectAtIndex(i);
      const candidates = observation.topCandidates(1);
      if (candidates.count === 0) continue;
      const box = observation.boundingBox;
      const x = region.x + Number(box.origin.x) * region.w;
      const yBottom = region.y + Number(box.origin.y) * region.h;
      const w = Number(box.size.width) * region.w;
      const h = Number(box.size.height) * region.h;
      lines.push({
        text: String(ObjC.unwrap(candidates.objectAtIndex(0).string)),
        x: Math.max(0, Math.floor(x * width)),
        y: Math.max(0, Math.floor((1 - yBottom - h) * height)),
        w: Math.max(1, Math.ceil(w * width)),
        h: Math.max(1, Math.ceil(h * height)),
      });
    }
  };
  append(full, { x: 0, y: 0, w: 1, h: 1 });
  append(card, cardRegion);
  for (let i = lines.length - 1; i >= 0; i--) {
    for (let j = 0; j < i; j++) {
      if (lines[j].text === lines[i].text && lines[j].x === lines[i].x && lines[j].y === lines[i].y) {
        lines.splice(i, 1);
        break;
      }
    }
  }
  return { width: width, height: height, lines: lines };
}

// contentCount reports how many accessibility elements the window exposes.
// A Chromium shell that failed to render its UI leaves an almost empty tree.
function contentCount(se, pid, idx) {
  const p = processByPid(se, pid);
  try { p.attributes.byName('AXManualAccessibility').value = true; } catch (e) {}
  try {
    const elems = p.windows[idx - 1].entireContents();
    return { n: elems.length };
  } catch (e) {
    return { n: -1, reason: e.message };
  }
}

function processByPid(se, pid) {
  // System Events' process id is not the unix pid; match unixId explicitly.
  return se.processes.whose({ unixId: pid })()[0];
}

function listWindows(se) {
  const out = [];
  let procs;
  try {
    procs = se.processes.whose({ backgroundOnly: false })();
    procs.length; // force evaluation inside the guard
  } catch (e) { return out; }
  for (const p of procs) {
    let pid, name, wins;
    try {
      pid = p.unixId();
      name = p.name();
      wins = p.windows();
    } catch (e) { continue; }
    for (let i = 0; i < wins.length; i++) {
      const w = wins[i];
      let title = '';
      try { title = w.name() || ''; } catch (e) {}
      let pos = [0, 0], size = [0, 0];
      try { pos = w.position(); size = w.size(); } catch (e) { continue; }
      let minimized = false;
      try { minimized = !!w.attributes.byName('AXMinimized').value(); } catch (e) {}
      out.push({
        pid: pid,
        hwnd: pid * 1000 + i + 1,
        title: title,
        process: name,
        width: size[0],
        height: size[1],
        minimized: minimized,
        visible: true,
      });
    }
  }
  return out;
}

function restore(se, pid, idx) {
  const p = processByPid(se, pid);
  try { p.frontmost = true; } catch (e) {}
  try { p.windows[idx - 1].attributes.byName('AXMinimized').value = false; } catch (e) {}
  return { ok: true };
}

// batch reads one property from every element in a single Apple event;
// per-element reads are the slow fallback when the batch form fails.
function batch(elems, prop) {
  try {
    const values = elems[prop]();
    if (Array.isArray(values) && values.length === elems.length) return values;
  } catch (e) {}
  return elems.map(el => {
    try { return el[prop](); } catch (e) { return null; }
  });
}

function clickName(se, pid, idx, pattern) {
  const p = processByPid(se, pid);
  // Chromium/Electron builds its accessibility tree only on demand; this
  // attribute is the documented switch (harmless on native AppKit apps).
  try { p.attributes.byName('AXManualAccessibility').value = true; } catch (e) {}
  const win = p.windows[idx - 1];
  let elems;
  try { elems = win.entireContents(); } catch (e) {
    return { ok: false, reason: 'cannot read window contents: ' + e.message };
  }
  if (elems.length > MAX_NODES) elems = elems.slice(0, MAX_NODES);
  if (elems.length === 0) return { ok: false, reason: 'empty window' };
  const re = new RegExp(pattern);
  const roles = batch(elems, 'role');
  const names = batch(elems, 'name');
  const descs = batch(elems, 'description');
  let fallback = -1;
  for (let i = 0; i < elems.length; i++) {
    const nm = names[i] || '';
    const ds = descs[i] || '';
    if (!re.test(nm) && !re.test(ds)) continue;
    if (BUTTON_ROLES[roles[i]]) return press(elems[i], nm || ds);
    if (fallback < 0) fallback = i;
  }
  if (fallback >= 0) return press(elems[fallback], names[fallback] || descs[fallback] || '');
  return { ok: false, reason: 'no control matched name regex' };
}

function press(el, name) {
  try {
    el.actions.byName('AXPress').perform();
    return { ok: true, name: name };
  } catch (e) {}
  try {
    const pos = el.position();
    const size = el.size();
    if (size[0] > 0 && size[1] > 0) {
      clickAt(pos[0] + size[0] / 2, pos[1] + size[1] / 2);
      return { ok: true, name: name, clicked: true };
    }
  } catch (e) {}
  return { ok: false, reason: 'matched control is not invokable' };
}

function clickAt(x, y) {
  const pt = $.CGPointMake(x, y);
  // kCGEventLeftMouseDown=1, kCGEventLeftMouseUp=2, kCGHIDEventTap=0,
  // kCGMouseButtonLeft=0.
  const down = $.CGEventCreateMouseEvent(null, 1, pt, 0);
  const up = $.CGEventCreateMouseEvent(null, 2, pt, 0);
  $.CGEventPost(0, down);
  $.usleep(60000);
  $.CGEventPost(0, up);
}

// windowBounds resolves a window's screen rectangle in points.
function windowBounds(se, pid, idx) {
  const p = processByPid(se, pid);
  const w = p.windows[idx - 1];
  let pos, size;
  try { pos = w.position(); size = w.size(); } catch (e) {
    return { ok: false, reason: 'cannot read window bounds: ' + e.message };
  }
  return { ok: true, x: pos[0], y: pos[1], w: size[0], h: size[1] };
}

// clickXY presses a point given as offsets from the window's left edge and
// bottom edge, for self-drawn apps that expose no accessibility controls.
function clickXY(se, pid, idx, fromLeft, fromBottom) {
  const b = windowBounds(se, pid, idx);
  if (!b.ok) return b;
  clickAt(b.x + fromLeft, b.y + b.h - fromBottom);
  return { ok: true };
}