// Essai dans un vrai Chrome des écrans dans une fenêtre de 420 px. Aucune dépendance (Node 22 ou plus).
// Lancé par TestNarrowInBrowser, qui sert les pages.
//   node etroit.mjs <exécutable Chrome> <pages en JSON : [{nom, url, attendu, colonnes}]>
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, list] = process.argv.slice(2);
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
  await send("Emulation.setDeviceMetricsOverride", { width: 420, height: 800, deviceScaleFactor: 1, mobile: false });
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, returnByValue: true });
    return r.result?.result?.value;
  };
  const goto = async url => {
    await send("Page.navigate", { url });
    for (const end = Date.now() + 20000; Date.now() < end; await sleep(50))
      if (await js(`document.readyState === 'complete' && location.href === ${JSON.stringify(url)}`)) return;
    throw new Error("attente dépassée : chargement de " + url);
  };
  return { js, goto };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}

// Largeur du contenu et largeur visible de la page.
const widths = `[document.documentElement.scrollWidth, document.documentElement.clientWidth]`;
async function fits(page, name) {
  const [content, visible] = await page.js(widths);
  check(name, content <= visible, `${content} / ${visible}`);
}
// Bords gauche et droit d'éléments, et largeur visible.
const edges = selector => `[[...document.querySelectorAll('${selector}')].map(e => { const r = e.getBoundingClientRect(); return [Math.round(r.left), Math.round(r.right)]; }), document.documentElement.clientWidth]`;
async function inside(page, name, selector, count) {
  const [boxes, visible] = await page.js(edges(selector));
  check(name, boxes.length === count && boxes.every(([l, r]) => r > l && l >= 0 && r <= visible), `${JSON.stringify(boxes)} dans ${visible}`);
}

try {
  const page = await open();
  for (const { nom, url, attendu, colonnes } of JSON.parse(list)) {
    try {
      await page.goto(url);
      if (!(await page.js(`!!document.querySelector(${JSON.stringify(attendu)})`))) { check(nom, false, "écran attendu absent : " + attendu); continue; }
      await fits(page, nom);
      if (await page.js("!!document.querySelector('details.menu')")) {
        await page.js("document.querySelector('details.menu').open = true; 1");
        await fits(page, nom + ", menu ouvert");
        await inside(page, nom + ", panneau du menu dans la fenêtre", ".menu-body", 1);
      }
      if (await page.js("!!document.querySelector('.fam')")) await inside(page, nom + ", quatre familles visibles", ".fam a", 4);
      if (colonnes) {
        // Toutes les colonnes restent, et la dernière s'atteint en faisant défiler le tableau dans son cadre.
        const t = await page.js(`(() => {
          const table = document.querySelector('main table'), box = table.closest('.scroll');
          const heads = [...table.tHead.rows[table.tHead.rows.length - 1].cells];
          const count = heads.filter(c => c.getBoundingClientRect().width > 0).length;
          if (!box) return { count, box: false };
          box.scrollLeft = box.scrollWidth;
          return { count, box: true, last: Math.round(heads.at(-1).getBoundingClientRect().right), edge: Math.round(box.getBoundingClientRect().right) };
        })()`);
        check(nom + ", colonnes consultables", t.count === colonnes && t.box && t.last <= t.edge + 1, JSON.stringify(t));
      }
    } catch (e) {
      check(nom, false, e.message);
    }
  }
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
