// Real-Chrome trial of the machine summary of the top bar. No dependency (Node 22 or later).
// Run by TestMachineSummaryInBrowser, which serves Newton and drives the state of the machine.
//   node machine.mjs <Newton address> <drive address> <Chrome executable> <kanban path> [captures directory]
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, board, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const state = async name => { const r = await fetch(`${control}/?cas=${name}`); if (!r.ok) throw new Error(name + " " + r.status); };

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
async function stop() {
  proc.kill("SIGKILL");
  await gone;
  rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}

async function open() {
  const portFile = join(profile, "DevToolsActivePort");
  for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100);
  if (!existsSync(portFile)) { console.log("Chrome n'a pas démarré"); await stop(); process.exit(77); }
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
  // js évalue une expression dans la page.
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.pathname === '${path}'`));
  };
  const view = (width, theme = "light", height = 900) => Promise.all([
    send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false }),
    send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] }),
  ]);
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  const press = async (key, code, windowsVirtualKeyCode, text) => {
    await send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", key, code, windowsVirtualKeyCode, text });
    await send("Input.dispatchKeyEvent", { type: "keyUp", key, code, windowsVirtualKeyCode });
  };
  // A real mouse click in the middle of the first line of the element.
  const click = async selector => {
    const at = await js(`(() => { const r = document.querySelector('${selector}').getClientRects()[0];
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`);
    for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, ...at, button: "left", clickCount: 1 });
  };
  return { js, goto, view, shot, send, click, press };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}

const TEXT = `document.querySelector('#machine-resume').textContent.replace(/\\s+/g, ' ').trim()`;
const FOCUSED = `document.activeElement.id === 'machine-resume'`;

try {
  const page = await open();
  const summary = async (what, part) => until(what, async () => (await page.js(TEXT)).includes(part));
  const stayed = () => page.js("window.__stay === 1");

  await page.view(1280);
  await page.goto(board);
  await page.js("window.__stay = 1");
  check("at rest: no waiting count", (await page.js(TEXT)) === "Machine 8 sur 10 points", await page.js(TEXT));

  await state("attente");
  await summary("waiting count", "2 en attente");
  check("live: the summary follows without reloading", await stayed());

  await page.click("#nouveau-ticket-ouvrir");
  await until("dialog", () => page.js("document.querySelector('#nouveau-ticket').open"));
  await page.js("document.querySelector('#nouveau-ticket input:not([type=hidden]):not([type=radio]):not([type=checkbox])').focus()");
  await page.send("Input.insertText", { text: "saisie en cours" });
  await state("alertes");
  await summary("alerts while typing", "file bloquée");
  check("typing: both alerts are shown", (await page.js(TEXT)).includes("capacité dépassée"), await page.js(TEXT));
  check("typing: the input is kept", (await stayed()) && (await page.js("document.activeElement.value")) === "saisie en cours");

  await page.goto(board);
  await page.js("window.__stay = 1");
  await page.js("document.querySelector('#machine-resume').focus()");
  await state("repos");
  await summary("back to rest", "Machine 8 sur 10");
  check("live: the focus stays on the summary", (await stayed()) && (await page.js(FOCUSED)));

  await page.goto(board);
  for (let i = 0; i < 20 && !(await page.js(FOCUSED)); i++) await page.press("Tab", "Tab", 9);
  check("keyboard: Tab reaches the summary", await page.js(FOCUSED));
  await page.press("Enter", "Enter", 13, "\r");
  await until("anchor", () => page.js("location.pathname === '/projets' && location.hash === '#machine'"));
  check("keyboard: Enter opens /projets#machine", true);

  // Where the bar ends and where the block is, once reached through the summary.
  const reach = async () => {
    await page.goto(board);
    await page.click("#machine-resume");
    await until("block", () => page.js("location.hash === '#machine' && document.readyState === 'complete' && !!document.querySelector('#pts-h')"));
    await sleep(500);
    return page.js(`(() => { const r = s => document.querySelector(s).getBoundingClientRect();
      return { bar: Math.round(r('header.bar').bottom), title: Math.round(r('#pts-h').top), end: Math.round(r('#machine').bottom),
        height: innerHeight, scrolled: Math.round(scrollY) }; })()`);
  };
  for (const width of [1280, 420]) {
    await page.view(width, "light", 800);
    for (const name of ["repos", "alertes"]) {
      await state(name);
      const m = await reach();
      check(`${width} px, ${name}: the title of the block is below the bar`, m.scrolled > 0 && m.title >= m.bar && m.title < m.height, JSON.stringify(m));
      await page.shot(`machine-${width}-${name}`);
    }
    await state("alertes&suspendu");
    const m = await reach();
    check(`${width} px, suspended: the block stays visible below the bar`, m.end > m.bar && m.title < m.height, JSON.stringify(m));
    await page.shot(`machine-${width}-suspendu`);
  }
} catch (e) {
  check("flow", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
