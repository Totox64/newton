// Essai dans un vrai Chrome d'un onglet resté ouvert pendant une mise à jour. Aucune dépendance (Node 22 ou plus).
// Lancé par TestStaleTabInBrowser, qui joue Newton : l'ancien (edb9df5) puis les versions courantes.
//   node onglet.mjs <adresse de Newton> <adresse de pilotage> <exécutable Chrome>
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
const drive = async path => { const r = await fetch(control + path, { method: "POST" }); if (!r.ok) throw new Error(path + " " + r.status); return r.text(); };
const serve = (mode, commit = "", seen = "") => drive(`/serveur?mode=${mode}&commit=${commit}&vu=${seen}`);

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
  // js évalue une expression dans la page ; undefined si la page est en train de se recharger.
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    return r.result?.result?.value;
  };
  const waitFor = (what, expr, ms) => until(what, () => js(expr), ms);
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await waitFor("chargement de " + path, `document.readyState === 'complete' && location.pathname === '${path}'`);
  };
  return { send, js, waitFor, goto };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
// Page d'edb9df5 (sans version), ou page d'une version donnée, sur un chemin donné.
const former = path => `document.readyState === 'complete' && location.pathname === '${path}' && !document.body.hasAttribute('data-commit')`;
const version = (commit, path) => `document.readyState === 'complete' && location.pathname === '${path}' && document.body.getAttribute('data-commit') === '${commit}'`;
const D = "document.getElementById('nouveau-ticket')";
const clickNew = "document.getElementById('nouveau-ticket-ouvrir').click(); 1";
const name = "document.querySelector('#ajouter-projet [name=name]')";

// Chaque scénario est indépendant : l'échec de l'un n'empêche pas de juger les autres.
async function scenario(title, run) {
  try { await run(); } catch (e) { check(title, false, e.message); }
}
// Après un rechargement : le clic ouvre la modale, et la page ne se recharge plus.
async function works(page, title) {
  await page.js("window.apres = 1; " + clickNew);
  check(`${title} : « Nouveau ticket » ouvre la modale`, await page.js(`${D}.open`));
  await page.js(`${D}.close(); 1`);
  await sleep(6000);
  check(`${title} : pas de second rechargement`, (await page.js("window.apres")) === 1);
}

try {
  const page = await open();

  await scenario("ancien onglet", async () => {
    await serve("ancien");
    await page.goto("/projets/1");
    await page.waitFor("page de l'ancienne version", former("/projets/1"));
    await page.js("window.temoin = 1");
    await serve("courant", "aaa");
    // Sans rechargement, on clique quand même : l'échec montre alors le bouton inerte.
    const reloaded = version("aaa", "/projets/1") + " && window.temoin === undefined";
    await page.waitFor("rechargement de l'ancien onglet", reloaded, 10000).catch(() => {});
    check("ancien onglet : rechargé seul, sur la même page", await page.js(reloaded));
    await works(page, "ancien onglet");
  });

  await scenario("ancien onglet avec saisie", async () => {
    await serve("ancien");
    await page.goto("/projets");
    await page.waitFor("page de l'ancienne version", former("/projets"));
    await page.js(`document.getElementById('ajouter-projet').open = true; ${name}.focus(); ${name}.value = 'en-cours'; window.temoin = 2`);
    await serve("courant", "aaa");
    await drive("/ticket?titre=Ecrit%20apres");
    await sleep(5000);
    check("ancien onglet : la saisie en cours est gardée", (await page.js(`window.temoin === 2 && ${name}.value`)) === "en-cours");
    check("ancien onglet : pendant la saisie, l'ancien contenu reste", await page.js(`${former("/projets")} && !!document.querySelector('main table.overview') && !document.querySelector('main meta')`));
    await page.js(`${name}.value = ''; ${name}.blur(); 1`);
    await page.waitFor("rechargement après la saisie", version("aaa", "/projets") + " && window.temoin === undefined", 10000);
    check("ancien onglet : rechargé une fois la saisie abandonnée", true);
  });

  await scenario("retour arrière", async () => {
    // The former page reloads itself within milliseconds of coming back: polling can miss it. So each document
    // logs its own display in sessionStorage, which survives the reload, and the test reads that log afterwards.
    const key = "essai-affichages";
    const { result: logger } = await page.send("Page.addScriptToEvaluateOnNewDocument", { source: `addEventListener("pageshow", () => {
      const seen = JSON.parse(sessionStorage.getItem("${key}") || "[]");
      seen.push({ path: location.pathname, commit: document.body.getAttribute("data-commit") });
      sessionStorage.setItem("${key}", JSON.stringify(seen));
    })` });
    try {
      await serve("ancien");
      await page.goto("/projets/1");
      await page.goto("/projets");
      await serve("courant", "aaa");
      await page.js(`sessionStorage.removeItem("${key}"); history.back(); 1`);
      let first;
      await until("retour à l'ancienne page", async () => {
        first = JSON.parse(await page.js(`sessionStorage.getItem("${key}")`) || "[]").find(d => d.path === "/projets/1");
        return first;
      }, 5000);
      check("« Précédent » : l'ancienne page revient bien", first.commit === null,
        first.commit === null ? "" : `version ${first.commit} affichée directement, sans l'ancienne page`);
      await page.waitFor("rechargement après le retour", version("aaa", "/projets/1"), 10000);
      check("« Précédent » : la page se recharge seule", true);
      await works(page, "« Précédent »");
    } finally {
      await page.send("Page.removeScriptToEvaluateOnNewDocument", { identifier: logger.identifier });
    }
  });

  await scenario("onglet à jour", async () => {
    await serve("courant", "bbb");
    await page.goto("/projets/1");
    await page.js("window.temoin = 3");
    await serve("courant", "ccc");
    await page.waitFor("rechargement", version("ccc", "/projets/1") + " && window.temoin === undefined", 10000);
    check("onglet à jour : rechargé seul, sur la même page", true);
    await works(page, "onglet à jour");
  });

  await scenario("onglet à jour avec saisie", async () => {
    await serve("courant", "bbb");
    await page.goto("/projets/1");
    const title = "document.querySelector('#nouveau-ticket [name=title]')";
    await page.js(`${clickNew}; ${title}.value = 'en cours'; window.temoin = 4`);
    await serve("courant", "ccc");
    await sleep(5000);
    check("onglet à jour : la saisie en cours est gardée", (await page.js(`window.temoin === 4 && ${title}.value`)) === "en cours");
    check("onglet à jour : pendant la saisie, l'ancienne version reste", await page.js(version("bbb", "/projets/1")));
    await page.js(`${D}.close(); 1`);
    await page.waitFor("rechargement après la saisie", version("ccc", "/projets/1") + " && window.temoin === undefined", 10000);
    check("onglet à jour : rechargé une fois la saisie abandonnée", true);
  });

  await scenario("changement entre les deux lectures", async () => {
    await serve("courant", "bbb");
    await page.goto("/projets/1");
    const shown = "document.querySelector('header.bar').innerHTML + document.querySelector('main').innerHTML";
    await page.js("window.temoin = 5");
    const before = await page.js(shown);
    await drive("/ticket?titre=Autre%20version");
    await serve("entre", "ccc", "bbb");
    await until("relecture de la page", async () => Number(await drive("/relectures")) > 0, 10000);
    await sleep(1000);
    check("entre deux versions : ni la barre ni le contenu ne changent", (await page.js(shown)) === before && (await page.js("window.temoin")) === 5);
    await serve("courant", "ccc");
    await page.waitFor("rechargement", version("ccc", "/projets/1") + " && window.temoin === undefined", 10000);
    check("entre deux versions : la page se recharge ensuite", true);
  });

  await scenario("à version égale", async () => {
    await serve("courant", "bbb");
    await page.goto("/projets/1");
    await page.js("window.temoin = 6");
    await drive("/ticket?titre=Meme%20version");
    await page.waitFor("contenu à jour", "document.querySelector('main').innerText.includes('Meme version')", 10000);
    check("à version égale : mise à jour en place, sans rechargement", (await page.js("window.temoin")) === 6);
  });
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
