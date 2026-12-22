// Essai dans un vrai Chrome d'une page ouverte pendant une mise à jour. Aucune dépendance (Node 22 ou plus).
// Lancé par TestUpdatePageInBrowser, qui joue Newton et ses redémarrages.
//   node maj.mjs <adresse de Newton> <adresse de pilotage> <exécutable Chrome>
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const drive = async path => { const r = await fetch(control + path, { method: "POST" }); if (!r.ok) throw new Error(path + " " + r.status); };

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
async function stop() {
  proc.kill("SIGKILL");
  await gone;
  rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}

async function open(url) {
  const portFile = join(profile, "DevToolsActivePort");
  for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100);
  if (!existsSync(portFile)) { console.log("Chrome n'a pas démarré"); await stop(); process.exit(77); }
  const port = readFileSync(portFile, "utf8").split("\n")[0];
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?${encodeURIComponent(url)}`, { method: "PUT" })).json();
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise(r => (ws.onopen = r));
  let id = 0;
  const pending = new Map();
  ws.onmessage = m => { const d = JSON.parse(m.data); if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); } };
  const send = (method, params = {}) => new Promise(r => { pending.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
  await send("Runtime.enable");
  await send("Page.enable");
  await send("Page.navigate", { url });
  // js évalue une expression dans la page ; undefined si la page est en train de se recharger.
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    return r.result?.result?.value;
  };
  return { js, waitFor: (what, expr) => until(what, () => js(expr)) };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
const banner = "document.getElementById('maj-bandeau').textContent.trim()";
const loaded = commit => `document.readyState === 'complete' && document.body.getAttribute('data-commit') === '${commit}'`;

try {
  const page = await open(base + "/projets/1");
  await page.waitFor("page chargée", loaded("aaa"));

  // 1. Mise à jour réussie : bandeau pendant la coupure, puis rechargement sur la nouvelle version.
  await page.js("window.temoin = 1");
  await drive("/annoncer");
  await sleep(2500);
  await drive("/arreter");
  await page.waitFor("bandeau de redémarrage", `${banner} === 'Newton redémarre…'`);
  check("bandeau pendant la coupure", true);
  await drive("/demarrer?commit=bbb");
  await page.waitFor("rechargement", loaded("bbb") + " && window.temoin === undefined");
  check("la page revient seule après une réussite", (await page.js(banner)) === "");

  // 2. Retour arrière : la même version revient, la page relit son contenu sans rechargement.
  await page.js("window.temoin = 2");
  await drive("/annoncer");
  await sleep(2500);
  await drive("/arreter");
  await page.waitFor("bandeau de redémarrage", `${banner} === 'Newton redémarre…'`);
  await drive("/demarrer?commit=bbb&ticket=Ticket%20de%20bug");
  await page.waitFor("contenu relu", "document.querySelector('main').innerText.includes('Ticket de bug')");
  check("la page revient seule après un retour arrière", (await page.js(banner)) === "" && (await page.js("window.temoin")) === 2);

  // 3. Une saisie en cours retient le rechargement.
  await page.js("document.getElementById('nouveau-ticket-ouvrir').click(); document.querySelector('#nouveau-ticket input[name=title]').value = 'en cours'; window.temoin = 3");
  await drive("/arreter");
  await drive("/demarrer?commit=ccc");
  await sleep(5000);
  check("saisie en cours gardée", (await page.js("window.temoin === 3 && document.querySelector('#nouveau-ticket input[name=title]').value")) === "en cours");
  await page.js("document.getElementById('nouveau-ticket').close()");
  await page.waitFor("rechargement après la saisie", loaded("ccc") + " && window.temoin === undefined");
  check("rechargement une fois la saisie abandonnée", true);
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
