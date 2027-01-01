// Tries the block of several questions in a real Chrome: at a desktop width and at a phone width, and across the live
// update. No dependency (Node 22 or later). Started by TestSeveralQuestionsInBrowser, which serves the pages.
//   node questions.mjs <Chrome executable> <base address> <address which changes the database> <ticket number>
// Exit code: 0 all good, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, base, drive, ticket] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));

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
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
    return r.result?.result?.value;
  };
  const goto = async url => {
    await send("Page.navigate", { url });
    for (const end = Date.now() + 20000; Date.now() < end; await sleep(50))
      if (await js(`document.readyState === 'complete' && location.href === ${JSON.stringify(url)}`)) return;
    throw new Error("attente dépassée : chargement de " + url);
  };
  return { js, goto, send };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}

// What is visible of the block: overflow of the page, then the fields and buttons which fit in the window.
const layout = `(() => {
  const visible = document.documentElement.clientWidth;
  const fits = e => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0 && r.left >= 0 && r.right <= visible; };
  const all = s => [...document.querySelectorAll('form.asks ' + s)];
  return { content: document.documentElement.scrollWidth, visible,
    fields: all('textarea').length, fieldsIn: all('textarea').filter(fits).length,
    buttons: all('button').length, buttonsIn: all('button').filter(fits).length };
})()`;

async function until(page, what, expr) {
  for (const end = Date.now() + 20000; Date.now() < end; await sleep(100)) if (await page.js(expr)) return;
  throw new Error("attente dépassée : " + what);
}

try {
  const page = await open();
  for (const width of [1000, 390]) {
    await page.send("Emulation.setDeviceMetricsOverride", { width, height: 800, deviceScaleFactor: 1, mobile: false });
    for (const [screen, path] of [["À traiter", `/a-traiter?ticket=${ticket}`], ["fiche", `/tickets/${ticket}`]]) {
      const name = `${screen}, ${width} px`;
      await page.goto(base + path);
      const l = await page.js(layout);
      check(name + " : pas de débordement horizontal", l.content <= l.visible, `${l.content} / ${l.visible}`);
      check(name + " : trois champs visibles", l.fields === 3 && l.fieldsIn === 3, JSON.stringify(l));
      check(name + " : un seul bouton, visible", l.buttons === 1 && l.buttonsIn === 1, JSON.stringify(l));

      // The field loses the focus: only its text then holds the content back. The top bar is always rebuilt, so the
      // mark left in it tells when the update has happened.
      const typed = "Nom et adresse, " + width;
      await page.js(`(() => {
        const field = document.querySelectorAll('form.asks textarea')[1];
        field.focus(); field.value = ${JSON.stringify(typed)}; field.blur();
        document.querySelector('header.bar').firstElementChild.dataset.mark = '1';
        return true;
      })()`);
      await fetch(`${drive}/?titre=${encodeURIComponent(name)}`);
      await until(page, "mise à jour en direct", `!document.querySelector('header.bar [data-mark]')`);
      await sleep(300);
      const kept = await page.js(`[...document.querySelectorAll('form.asks textarea')].map(f => f.value)`);
      check(name + " : le texte saisi survit à la mise à jour", JSON.stringify(kept) === JSON.stringify(["", typed, ""]), JSON.stringify(kept));
    }
  }
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
