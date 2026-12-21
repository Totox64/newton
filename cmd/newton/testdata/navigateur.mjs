// Essai de la mise à jour en direct dans un vrai Chrome, piloté par son protocole de débogage.
// Aucune dépendance : Node 22 ou plus (WebSocket intégré). Lancé par TestLiveUpdateInBrowser.
//   node navigateur.mjs <adresse de Newton> <dépôt git à cloner> <exécutable Chrome>
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, remote, chrome] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));

// Envoie un formulaire à Newton, comme le ferait une autre fenêtre.
function post(path, form = {}) {
  const body = new URLSearchParams(form).toString();
  return new Promise((resolve, reject) => {
    const req = http.request(base + path, { method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded", "Content-Length": Buffer.byteLength(body) } },
      res => { res.resume(); res.on("end", () => resolve(res.statusCode)); });
    req.on("error", reject);
    req.end(body);
  });
}
const get = path => new Promise((resolve, reject) => {
  http.get(base + path, res => { let s = ""; res.on("data", d => (s += d)); res.on("end", () => resolve(s)); }).on("error", reject);
});
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const state = (id, want) => until(`ticket ${id} : ${want}`, async () => (await get(`/tickets/${id}/etat`)).includes(want));

// Chrome sans affichage, avec un profil jetable.
const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
// stop arrête Chrome, attend sa fin, puis supprime son profil : rien ne reste derrière l'essai.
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
  // js évalue une expression dans la page et rend sa valeur.
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result.exceptionDetails) throw new Error("dans la page : " + (r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text));
    return r.result.result.value;
  };
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, async () => (await js("document.readyState")) === "complete" && (await js("location.pathname + location.search")) === path);
  };
  return { js, goto, waitFor: (what, expr, ms) => until(what, () => js(expr), ms) };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
const bar = "document.querySelector('header.bar nav').innerText";
const detail = "document.querySelector('.inbox-detail').innerText";

try {
  await post("/reglages/abonnements", { name: "perso", token: "jeton", expires: new Date(Date.now() + 365 * 864e5).toISOString().slice(0, 10) });
  await post("/projets", { name: "boutique", remote_url: remote });
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket A", description: "d" });
  await state(1, '"step":"specification","state":"validation"');
  const page = await open(base + "/a-traiter");
  await page.goto("/a-traiter");

  // 1. Une saisie en cours n'est pas écrasée, la barre du haut suit quand même,
  //    et le ticket affiché ne change pas quand un ticket plus avancé arrive en tête.
  await page.js("document.getElementById('modifier-1').open = true; document.querySelector('#modifier-1 textarea').value = 'Ajoute le cas des remises'; 1");
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket B", description: "d" });
  await state(2, '"step":"specification","state":"validation"');
  await post("/tickets/2/valider");
  await state(2, '"step":"recette","state":"validation"');
  await page.waitFor("barre à jour pendant la saisie", bar + ".includes('À traiter · 2')", 8000).catch(() => {});
  check("pendant une saisie, la barre du haut suit", (await page.js(bar)).includes("À traiter · 2"), (await page.js(bar)).trim());
  check("pendant une saisie, le texte commencé reste", (await page.js("document.querySelector('#modifier-1 textarea').value")) === "Ajoute le cas des remises");
  check("pendant une saisie, la liste n'est pas remplacée", !(await page.js("document.querySelector('.inbox-list').innerText")).includes("Ticket B"));
  await page.js("document.querySelector('#modifier-1 textarea').value = ''; 1");
  await page.waitFor("liste à jour après la saisie", "document.querySelector('.inbox-list').innerText.includes('Ticket B')", 8000).catch(() => {});
  check("la saisie effacée, la liste se met à jour", (await page.js("document.querySelector('.inbox-list').innerText")).includes("Ticket B"));
  const shown = await page.js(detail);
  check("le ticket affiché ne change pas sous les yeux", shown.includes("Ticket A") && !shown.includes("Valider la recette"), shown.replace(/\s+/g, " ").slice(0, 80));
  check("le formulaire déplié reste déplié", await page.js("document.getElementById('modifier-1').open"));

  // 2. Un formulaire refusé garde son message et ce qui était saisi, et la barre continue de suivre.
  await page.goto("/projets");
  await page.js("document.getElementById('ajouter-projet').open = true; document.querySelector('[name=name]').value = 'vitrine'; document.querySelector('[name=remote_url]').value = '/depot/absent'; document.querySelector('#ajouter-projet form').submit(); 1");
  await page.waitFor("refus du projet", "!!document.querySelector('main > .msg.error')", 10000);
  await post("/tickets/2/annuler");
  await page.waitFor("barre à jour sur la page du refus", bar + ".includes('À traiter · 1')", 8000).catch(() => {});
  check("après un refus, la barre du haut suit", (await page.js(bar)).includes("À traiter · 1"), (await page.js(bar)).trim());
  check("après un refus, le message reste", await page.js("!!document.querySelector('main > .msg.error') && document.querySelector('main > .msg.error').innerText.includes('Clone impossible')"));
  check("après un refus, la saisie reste", (await page.js("document.querySelector('[name=remote_url]').value")) === "/depot/absent" && (await page.js("document.querySelector('[name=name]').value")) === "vitrine");

  // 3. Une fiche ouverte suit son ticket sans rechargement complet, puis quitte la page quand il est annulé.
  await page.goto("/tickets/1");
  await page.js("window.__marque = 1");
  await post("/tickets/1/valider");
  await page.waitFor("fiche à jour", "document.querySelector('main').innerText.includes('Valider la recette')", 20000).catch(() => {});
  check("la fiche suit son ticket", (await page.js("document.querySelector('main').innerText")).includes("Valider la recette"));
  check("sans rechargement complet", (await page.js("window.__marque")) === 1);
  await post("/tickets/1/annuler");
  await page.waitFor("départ de la fiche annulée", "!location.pathname.startsWith('/tickets/')", 8000).catch(() => {});
  check("un ticket annulé ramène à une page utile", !(await page.js("location.pathname")).startsWith("/tickets/"), await page.js("location.pathname"));
} catch (err) {
  failed++;
  console.log("ÉCHEC " + err.message);
}
await stop();
process.exit(failed ? 1 : 0);
