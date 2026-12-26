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
  // The action block reached through its link stays below the bar, three subscriptions and an alert included.
  const sheet = pages.find(p => p.nom.startsWith("trois abonnements · /tickets/")).url;
  for (const width of [1280, 800, 420, 360]) {
    await page.view(width, "light", 800);
    await page.goto(sheet);
    await page.click("main .goto");
    await until("bloc d'action", () => page.js("location.hash === '#decision'"));
    await sleep(500);
    const m = await page.js(`(() => ({ bar: Math.round(document.querySelector('header.bar').getBoundingClientRect().bottom),
      block: Math.round(document.getElementById('decision').getBoundingClientRect().top),
      margin: parseFloat(getComputedStyle(document.getElementById('decision')).scrollMarginTop) }))()`);
    // The margin too: at the end of a page the block stays low whatever it is.
    check(`${width} px, le bloc d'action reste sous la barre`, m.block >= m.bar && m.margin >= m.bar, JSON.stringify(m));
    // The line of a defect reported outside the ticket, reached the same way.
    await page.goto(sheet + "#defaut-1");
    await sleep(500);
    const d = await page.js(`(() => ({ bar: Math.round(document.querySelector('header.bar').getBoundingClientRect().bottom),
      line: Math.round(document.getElementById('defaut-1').getBoundingClientRect().top),
      margin: parseFloat(getComputedStyle(document.getElementById('defaut-1')).scrollMarginTop) }))()`);
    check(`${width} px, la ligne d'un défaut reste sous la barre`, d.line >= d.bar && d.margin >= d.bar, JSON.stringify(d));
  }
}

const SUMMARY = `document.querySelector('#consommation-resume').textContent.replace(/\\s+/g, '')`;
const PANEL = `document.querySelector('#consommation-detail').textContent.replace(/\\s+/g, ' ').trim()`;
const OPEN = `document.querySelector('#consommation').open`;
const focused = id => `document.activeElement.id === '${id}'`;

async function behaviour(page, base, control, sheet) {
  const drive = async query => { const r = await fetch(`${control}/?${query}`); if (!r.ok) throw new Error(query + " " + r.status); };
  const tab = () => page.press("Tab", "Tab", 9);
  const enter = () => page.press("Enter", "Enter", 13, "\r");
  const escape = () => page.press("Escape", "Escape", 27);
  const tabTo = async id => { for (let i = 0; i < 30 && !(await page.js(focused(id))); i++) await tab(); return page.js(focused(id)); };
  const stayed = () => page.js("window.__stay === 1");

  await page.view(1280, "light", 900);
  await page.goto(base + sheet);
  check("keyboard: Tab reaches the consumption", await tabTo("consommation-resume"));
  const outline = await page.js("[getComputedStyle(document.activeElement).outlineStyle, parseFloat(getComputedStyle(document.activeElement).outlineWidth)]");
  check("keyboard: visible focus", outline[0] !== "none" && outline[1] >= 2, JSON.stringify(outline));
  await enter();
  await until("open with Enter", () => page.js(OPEN));
  await tab();
  check("keyboard: Tab goes into the detail", await page.js(focused("consommation-detail")));
  check("keyboard: the detail is read", /5 heures 100 % \d\d\/\d\d à \d\d:\d\d/.test(await page.js(PANEL)), await page.js(PANEL));
  await escape();
  check("keyboard: Escape closes", !(await page.js(OPEN)));
  check("keyboard: the focus is back on the consumption", await page.js(focused("consommation-resume") + " && document.activeElement.matches(':focus-visible')"));

  await enter();
  await until("open again", () => page.js(OPEN));
  await tab();
  await tab();
  check("keyboard: leaving the detail closes it", !(await page.js(OPEN)), await page.js("document.activeElement.outerHTML.slice(0, 80)"));

  await page.goto(base + sheet);
  await page.click("#consommation-resume");
  await until("open with the mouse", () => page.js(OPEN));
  await page.click("#consommation-detail [role=row]");
  check("mouse: a click inside keeps it open", await page.js(OPEN));
  await page.click("main h1");
  check("mouse: a click elsewhere closes it", !(await page.js(OPEN)));

  // Live update, in a window short enough for the detail to scroll.
  let percent = 30;
  for (const on of ["consommation-resume", "consommation-detail"]) {
    await page.view(1280, "light", 320);
    await page.goto(base + sheet);
    await page.js("window.__stay = 1");
    await page.js("document.querySelector('#consommation-resume').focus()");
    await enter();
    await until("open", () => page.js(OPEN));
    if (on === "consommation-detail") await tab();
    const before = await page.js("(() => { const d = document.querySelector('#consommation-detail'); d.scrollTop = 40; return d.scrollTop; })()");
    percent += 7;
    await drive("do=reading&percent=" + percent);
    await until("new reading", async () => (await page.js(SUMMARY)).includes(`pro5h5heures:${percent}%`));
    check(`live, focus on ${on}: the values follow without reloading`, (await stayed()) && (await page.js(PANEL)).includes(`5 heures ${percent} %`));
    check(`live, focus on ${on}: the detail stays open`, await page.js(OPEN));
    check(`live, focus on ${on}: the focus is kept`, await page.js(focused(on)), await page.js("document.activeElement.outerHTML.slice(0, 80)"));
    const after = await page.js("document.querySelector('#consommation-detail').scrollTop");
    check(`live, focus on ${on}: the scroll is kept`, before > 0 && after === before, `${before} -> ${after}`);
  }

  // The highest bar in a small window: the bottom of the detail is still reached.
  await drive("do=worst");
  await page.view(360, "light", 640);
  await page.goto(base + sheet);
  await page.click("#consommation-resume");
  await until("open", () => page.js(OPEN));
  await sleep(200);
  const m = await page.js(`(() => {
    const d = document.querySelector('#consommation-detail');
    d.scrollTop = d.scrollHeight;
    const rows = d.querySelectorAll('[role=row]'), last = rows[rows.length - 1].getBoundingClientRect(), r = d.getBoundingClientRect();
    const hit = document.elementFromPoint(last.left + 20, last.top + last.height / 2);
    return { bar: Math.round(document.querySelector('header.bar').getBoundingClientRect().bottom), top: Math.round(r.top), bottom: Math.round(r.bottom),
      last: Math.round(last.bottom), height: innerHeight, hit: !!hit && d.contains(hit) };
  })()`);
  check("360 × 640, highest bar: the bottom of the detail is reached by scrolling", m.bottom <= m.height && m.last <= m.height && m.hit, JSON.stringify(m));
  await page.shot("consommation-360-barre-la-plus-haute");
}

const tests = {
  layout: page => layout(page, JSON.parse(args[0])),
  behaviour: page => behaviour(page, args[0], args[1], args[2]),
};

try {
  await tests[mode](await open());
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
