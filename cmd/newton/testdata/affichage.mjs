// Mesures et gestes dans un vrai Chrome : commandes du bloc « Machine » et largeur du Kanban. Aucune dépendance
// (Node 22 ou plus). Lancé par TestLayoutInBrowser, qui sert Newton et choisit l'état des points.
//   node affichage.mjs <adresse de Newton> <adresse de pilotage> <exécutable Chrome> [dossier des captures]
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const state = async name => { const r = await fetch(`${control}/?cas=${name}`); if (!r.ok) throw new Error(name + " " + r.status); return r.json(); };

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
    const r = await send("Page.captureScreenshot", { captureBeyondViewport: true });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  return { js, goto, view, shot, send };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
// Chaque scénario est indépendant : l'échec de l'un n'empêche pas de juger les autres.
async function scenario(title, run) {
  try { await run(); } catch (e) { check(title, false, e.message); }
}

// Hauteur et coupure de chaque commande du bloc « Machine ».
const COMMANDS = `[...document.querySelectorAll('.points .cmdline')].map(b => { const c = b.querySelector('code'); return {
  id: b.id, open: b.getAttribute('aria-expanded') === 'true', height: c.getBoundingClientRect().height,
  cut: c.scrollHeight > c.clientHeight + 1, text: c.textContent }; })`;
// Ce qui entoure les commandes : les éléments qui sortent du bloc, sont rognés ou se chevauchent.
const MISPLACED = `(() => {
  const bad = [], box = document.querySelector('.points').getBoundingClientRect();
  const name = e => (e.id || e.className || e.tagName) + ' « ' + e.textContent.trim().slice(0, 30) + ' »';
  for (const group of document.querySelectorAll('.queue li, .points tbody tr')) {
    const parts = [...group.querySelectorAll('a, .what > span, .muted, .cmdline, .w, .since, .why')];
    parts.forEach((a, i) => {
      const r = a.getBoundingClientRect();
      if (r.left < box.left - 1 || r.right > box.right + 1) bad.push('hors du bloc : ' + name(a));
      if (!a.matches('.cmdline') && a.clientWidth && a.scrollWidth > a.clientWidth + 1) bad.push('rogné : ' + name(a));
      parts.slice(i + 1).forEach(b => {
        const s = b.getBoundingClientRect();
        if (!a.contains(b) && !b.contains(a) && Math.min(r.right, s.right) - Math.max(r.left, s.left) > 1 &&
          Math.min(r.bottom, s.bottom) - Math.max(r.top, s.top) > 1) bad.push('chevauchement : ' + name(a) + ' / ' + name(b));
      });
    });
  }
  return bad;
})()`;
const TABLE_TOP = "document.querySelector('.overview').getBoundingClientRect().top + window.scrollY";

try {
  const page = await open();

  await scenario("commandes coupées", async () => {
    for (const width of [420, 1280, 2532]) {
      await page.view(width);
      const tops = {};
      for (const size of ["300", "3000"]) {
        await state(size);
        await page.goto("/projets");
        const cmds = await page.js(COMMANDS);
        check(`${width} px, ${size} caractères : chaque commande repliée tient sur une ligne, coupée`,
          cmds.length >= 6 && cmds.every(c => c.height < 30 && c.cut), JSON.stringify(cmds.map(c => [Math.round(c.height), c.cut])));
        const bad = await page.js(MISPLACED);
        check(`${width} px, ${size} caractères : rien de rogné ni de chevauchant`, bad.length === 0, bad.slice(0, 4).join(" ; "));
        tops[size] = await page.js(TABLE_TOP);
      }
      check(`${width} px : le tableau des projets ne descend pas avec la longueur`, Math.abs(tops["300"] - tops["3000"]) <= 5,
        `${Math.round(tops["300"])} px puis ${Math.round(tops["3000"])} px`);
      await state("courtes");
      await page.goto("/projets");
      const short = await page.js(COMMANDS);
      const one = short.filter(c => !c.text.includes("\n")), two = short.filter(c => c.text.includes("\n"));
      check(`${width} px : une commande d'une ligne est entière`, one.length > 0 && one.every(c => !c.cut && c.height < 30), JSON.stringify(one));
      check(`${width} px : une commande de deux lignes est coupée à une`, two.length > 0 && two.every(c => c.cut && c.height < 30), JSON.stringify(two));
    }
  });
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
