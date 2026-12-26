// Real-Chrome trial of the consumption of the subscriptions in the top bar. No dependency (Node 22 or later).
// Run by TestUsageBarInBrowser, which serves Newton.
//   node consommation.mjs <Chrome> <captures directory or ""> layout <pages as JSON: [{nom, url}]>
//   node consommation.mjs <Chrome> <captures directory or ""> behaviour <Newton URL> <control URL> <sheet path>
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, shots, mode, ...args] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}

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
  const goto = async url => {
    await send("Page.navigate", { url: "about:blank" });
    await until("page vide", () => js(`location.href === 'about:blank'`));
    await send("Page.navigate", { url });
    await until("chargement de " + url, () => js(`document.readyState === 'complete' && location.href === ${JSON.stringify(url)}`));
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

// Elements of the bar that must stay readable and clickable: inside the window and covered by nothing.
const reachable = `(() => {
  const out = [], width = document.documentElement.clientWidth;
  for (const e of document.querySelectorAll('.bar .tab, #machine-resume, #consommation-resume, .bar .sub, .bar .gear')) {
    const r = e.getClientRects()[0];
    const hit = r && document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
    if (!r || r.left < 0 || r.right > width + 0.5 || !hit || !(e === hit || e.contains(hit)))
      out.push((e.id || e.className) + " " + (r ? Math.round(r.left) + "-" + Math.round(r.right) : "absent"));
  }
  return out;
})()`;
const overflow = `[document.documentElement.scrollWidth, document.documentElement.clientWidth]`;
const panel = `(() => { const d = document.querySelector('#consommation-detail'), r = d.getBoundingClientRect();
  return { left: Math.round(r.left), right: Math.round(r.right), width: document.documentElement.clientWidth,
    inner: d.scrollWidth - d.clientWidth }; })()`;

async function layout(page, pages) {
  for (const width of [360, 800, 1440]) {
    for (const theme of ["light", "dark"]) {
      await page.view(width, theme, 900);
      for (const { nom, url } of pages) {
        const name = `${nom} ${width} ${theme}`;
        await page.goto(url);
        const closed = await page.js(overflow);
        check(name + ", pas de défilement horizontal", closed[0] <= closed[1], closed.join(" / "));
        const hidden = await page.js(reachable);
        const count = await page.js("document.querySelectorAll('#machine-resume, #consommation-resume, .bar .sub, .bar .gear').length");
        check(name + ", barre lisible et cliquable", count === 4 && hidden.length === 0, `${count} ${JSON.stringify(hidden)}`);
        const id = `${width}-${theme}-${nom.replace(/[^a-z0-9]+/gi, "-")}`;
        if (url.endsWith("/a-traiter")) await page.shot("consommation-" + id);
        await page.click("#consommation-resume");
        await until("détail ouvert", () => page.js("document.querySelector('#consommation').open"));
        const open = await page.js(overflow), d = await page.js(panel);
        check(name + ", détail dans la fenêtre", open[0] <= open[1] && d.left >= 0 && d.right <= d.width && d.inner <= 0,
          `${open.join(" / ")} ${JSON.stringify(d)}`);
        if (url.endsWith("/a-traiter")) await page.shot("consommation-" + id + "-detail");
      }
    }
  }
  for (const width of [360, 1440]) {
    await page.view(width, "light", 900);
    await page.goto(pages[0].url);
    await page.click(".bar .gear");
    await until("réglages", () => page.js("location.pathname === '/reglages'"));
    check(`${width} px, un clic sur ⚙ ouvre « Réglages »`, true);
  }
}

const tests = {
  layout: page => layout(page, JSON.parse(args[0])),
};

try {
  await tests[mode](await open());
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
