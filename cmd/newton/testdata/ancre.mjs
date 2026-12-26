// Links to a section of a page, tried in a real Chrome: the sticky top bar must not cover the title of the section.
// No dependency (Node 22 or later). Started by TestSectionLinksInBrowser, which serves Newton.
//   node ancre.mjs <Chrome executable> <states as JSON: [{name, base, drive, project, ticket, bar, suspended}]> <screenshots or "">
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, list, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(20)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "--password-store=basic", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
async function stop() {
  proc.kill("SIGKILL");
  await gone;
  rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}

let failed = 0, passed = 0;
function check(name, pass, detail = "") {
  if (pass) { passed++; return; }
  failed++;
  console.log("ÉCHEC " + name + (detail ? " — " + detail : ""));
}

async function open() {
  const portFile = join(profile, "DevToolsActivePort");
  for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100);
  if (!existsSync(portFile)) { console.log("Chrome n'a pas démarré"); await stop(); process.exit(77); }
  await sleep(200);
  const port = readFileSync(portFile, "utf8").split("\n")[0];
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: "PUT" })).json();
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise(r => (ws.onopen = r));
  let id = 0;
  const pending = new Map();
  ws.onmessage = m => { const d = JSON.parse(m.data); if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); } };
  const send = (method, params = {}) => new Promise(r => { pending.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
  await send("Runtime.enable");
  await send("Page.enable");
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  // Two frames: the jump to the section and its layout are done.
  const settle = () => js("new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))");
  const goto = async url => {
    // A blank page first: going to the same address would otherwise only move to the anchor, without loading.
    await send("Page.navigate", { url: "about:blank" });
    await until("page vide", () => js(`location.href === 'about:blank'`));
    await send("Page.navigate", { url });
    await until("chargement de " + url, () => js(`document.readyState === 'complete' && location.href === ${JSON.stringify(url)}`));
    await settle();
  };
  const size = (width, height = 700) => send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
  // A real mouse click in the middle of the first line of the element.
  const click = async selector => {
    const at = await js(`(() => { const r = document.querySelector('${selector}').getClientRects()[0];
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`);
    for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, ...at, button: "left", clickCount: 1 });
    await settle();
  };
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  return { send, js, settle, goto, size, click, shot };
}

const widths = [1280, 900, 761, 760, 600, 420, 320];

// Where the bar ends and where the target is.
const measure = (page, selector) => page.js(`(() => {
  const bar = document.querySelector('header.bar').getBoundingClientRect();
  const r = document.querySelector('${selector}').getBoundingClientRect();
  return { bar: bar.bottom, top: r.top, bottom: r.bottom, height: innerHeight, scrolled: scrollY };
})()`);
const below = m => m.top >= m.bar && m.bottom <= m.height;

// Suspends the launches of a server, or resumes them.
const suspend = async (s, on) => {
  const r = await fetch(`${s.drive}/${on ? "?suspendu" : ""}`);
  if (!r.ok) throw new Error("pilotage " + r.status);
};

// The titles reached by their address.
const titles = s => [
  ["/reglages#agents", "#agents > h2"],
  ["/reglages#version", "#version > h2"],
  ["/projets#machine", "#pts-h"],
  [`/projets/${s.project}#poids`, "#poids > summary"],
];

// Each link to a section, on a page long enough for the section to reach the bar.
async function reached(page, s, width) {
  for (const [path, title] of titles(s)) {
    const name = `${s.name}, ${width} px, ${path}`;
    await page.goto(s.base + path);
    check(name + " : barre dans l'état voulu", await page.js(`!!document.querySelector('${s.bar}')`));
    const m = await measure(page, title);
    check(name + " : titre visible sous la barre", m.scrolled > 0 && below(m), JSON.stringify(m));
    await page.shot(`${s.name}-${width}-${title.slice(1).split(" ")[0]}`);
  }
  for (const path of [`/tickets/${s.ticket}`, `/a-traiter?ticket=${s.ticket}`]) {
    const name = `${s.name}, ${width} px, ${path} puis #decision`;
    await page.goto(s.base + path);
    await page.click("main .goto");
    const m = await measure(page, "#decision");
    check(name + " : bloc d'action sous la barre", m.scrolled > 0 && m.top >= m.bar && m.top < m.height, JSON.stringify(m));
  }
}

// The summary of the bar followed from « Projets » itself: as it is, then after a live update that makes the bar
// taller without reloading the page.
async function followed(page, s, width) {
  await suspend(s, false);
  await page.goto(`${s.base}/projets`);
  await page.js("window.__stay = 1");
  const follow = async what => {
    const name = `${s.name}, ${width} px, lien suivi dans la page ${what}`;
    await page.js("window.scrollTo(0, document.documentElement.scrollHeight)");
    await page.click("#machine-resume");
    const m = await measure(page, "#pts-h");
    check(name + " : titre visible sous la barre", m.scrolled > 0 && below(m), JSON.stringify(m));
    check(name + " : page non rechargée", await page.js("window.__stay === 1 && location.hash === '#machine'"));
    return m.bar;
  };
  const before = await follow("telle quelle");
  await suspend(s, true);
  await until("bandeau de suspension", () => page.js("!!document.querySelector('header.bar .susp')"));
  await page.settle();
  const after = await follow("après la mise à jour en direct");
  check(`${s.name}, ${width} px : la barre a grandi`, after > before, `${before} puis ${after}`);
}

// A page that is not lengthened: the last section cannot reach the bar, its title must show all the same.
async function short(page, s, width) {
  const name = `${s.name}, ${width} px, page non allongée`;
  await page.goto(`${s.base}/reglages#version`);
  const m = await measure(page, "#version > h2");
  check(name + ", /reglages#version : titre visible", below(m), JSON.stringify(m));
  // Proves that the case is the wanted one, where the window is wide enough to tell.
  if (width === 1280) {
    const atEnd = await page.js("scrollY + innerHeight >= document.documentElement.scrollHeight - 1");
    check(name + " : la section ne peut pas remonter jusqu'à la barre", atEnd && m.top > m.bar + 16, JSON.stringify(m));
  }
}

// Without a section in the address, the page opens at its top, its content right below the bar.
async function plain(page, s, width) {
  for (const path of ["/reglages", "/projets", `/projets/${s.project}`]) {
    await page.goto(s.base + path);
    const m = await measure(page, "main");
    check(`${s.name}, ${width} px, ${path} : en haut, sans espace ajouté`,
      m.scrolled === 0 && Math.abs(m.top - m.bar) <= 1, JSON.stringify(m));
  }
}

try {
  const page = await open();
  const states = JSON.parse(list);
  // Lengthens the page before its load event, so that every section can be scrolled up to the bar. A padding, not a
  // margin: a margin would fall out of <body>, and the sticky bar would leave the window at the bottom of the page.
  const { result: longer } = await page.send("Page.addScriptToEvaluateOnNewDocument",
    { source: "document.addEventListener('DOMContentLoaded', () => { document.querySelector('main').style.paddingBottom = '2000px'; })" });
  for (const s of states) {
    await suspend(s, s.suspended);
    const bars = [];
    for (const width of widths) {
      await page.size(width);
      await reached(page, s, width);
      bars.push(Math.round((await measure(page, "main")).bar));
    }
    // Once per server, from the state without the banner: the banner then appears during the visit.
    if (!s.suspended) {
      for (const width of widths) {
        await page.size(width);
        await followed(page, s, width);
      }
      console.log(`fait  ${s.name}, lien suivi dans la page`);
    }
    console.log(`fait  ${s.name} (barre de ${Math.min(...bars)} à ${Math.max(...bars)} px)`);
  }
  await page.send("Page.removeScriptToEvaluateOnNewDocument", { identifier: longer.identifier });
  for (const s of states) {
    await suspend(s, s.suspended);
    for (const width of widths) {
      // Taller than the last section: it cannot reach the bar.
      await page.size(width, 1000);
      await short(page, s, width);
      await plain(page, s, width);
    }
  }
  console.log("fait  page non allongée et sans section visée");
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
console.log(`${passed} contrôles réussis, ${failed} en échec`);
process.exit(failed ? 1 : 0);
