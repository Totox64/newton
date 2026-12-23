// Essai dans un vrai Chrome des passes d'une fiche : une passe dépliée le reste à la mise à jour en direct.
// Aucune dépendance (Node 22 ou plus). Lancé par TestPassesInBrowser, qui sert les pages.
//   node passes.mjs <exécutable Chrome> <adresse de base> <numéro du ticket>
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, base, ticket] = process.argv.slice(2);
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

try {
  const page = await open();
  await page.goto(`${base}/tickets/${ticket}?partie=developpement`);
  const first = `passe-${ticket}-developpement-1`, second = `passe-${ticket}-developpement-2`;
  const state = id => page.js(`(() => { const d = document.getElementById(${JSON.stringify(id)}); return d ? d.open : null; })()`);
  check("passe 1 repliée à l'ouverture", (await state(first)) === false);
  await page.js(`document.querySelector('#${first} > summary').click(); 1`);
  check("passe 1 dépliée d'un clic", (await state(first)) === true);
  await page.js(`fetch('/test/passe').then(r => r.status)`);
  for (const end = Date.now() + 20000; Date.now() < end && (await state(second)) === null; ) await sleep(100);
  check("passe 2 repliée après la mise à jour", (await state(second)) === false);
  check("passe 1 restée dépliée", (await state(first)) === true);
  check("passe 3 en passe principale", await page.js(`document.querySelector('.pass-label').textContent.startsWith('Passe 3') && document.querySelector('#ticket .part > .prose').textContent.includes('texte trois')`));
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
