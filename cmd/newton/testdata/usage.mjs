// Essai des données d'usage dans un vrai Chrome, piloté par son protocole de débogage. Lancé par TestUsageInBrowser.
//   node usage.mjs <adresse de Newton> <dépôt git à cloner> <exécutable Chrome> <dossier de données>
// Les lignes d'usage se lisent directement dans la base (node:sqlite). Aucune dépendance : Node 24 ou plus.
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, remote, chrome, data] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
let DatabaseSync;
try { ({ DatabaseSync } = await import("node:sqlite")); } catch { console.log("node:sqlite absent"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
const db = new DatabaseSync(join(data, "newton.db"), { readOnly: true });
const rows = () => db.prepare("SELECT * FROM usage_actions ORDER BY id").all().map(r => ({ ...r }));

// Une requête sans navigateur, comme le ferait curl ou un agent.
function request(method, path, form = {}) {
  const body = new URLSearchParams(form).toString();
  return new Promise((resolve, reject) => {
    const req = http.request(base + path, { method, headers: { "Content-Type": "application/x-www-form-urlencoded", "Content-Length": Buffer.byteLength(body) } },
      res => { let s = ""; res.on("data", d => (s += d)); res.on("end", () => resolve({ status: res.statusCode, body: s })); });
    req.on("error", reject);
    req.end(body);
  });
}
const post = (path, form) => request("POST", path, form).then(r => r.status);
const get = path => request("GET", path).then(r => r.body);
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const state = (id, want) => until(`ticket ${id} : ${want}`, async () => (await get(`/tickets/${id}/etat`)).includes(want));

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
async function stop() {
  proc.kill("SIGKILL");
  await gone;
  rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}
// Chrome choisit un port libre et l'écrit dans son profil.
let debugPort;
const devtools = path => `http://127.0.0.1:${debugPort}${path}`;

// attach pilote un onglet déjà ouvert.
async function attach(target) {
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise(r => (ws.onopen = r));
  let id = 0;
  const pending = new Map();
  ws.onmessage = m => { const d = JSON.parse(m.data); if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); } };
  const send = (method, params = {}) => new Promise(r => { pending.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
  await send("Runtime.enable");
  await send("Page.enable");
  const js = async (expr, userGesture = false) => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true, userGesture });
    if (r.result.exceptionDetails) throw new Error("dans la page : " + (r.result.exceptionDetails.exception?.description || r.result.exceptionDetails.text));
    return r.result.result.value;
  };
  const loaded = async path => (await js("document.readyState")) === "complete" && (path === undefined || (await js("location.pathname + location.search")) === path);
  return {
    js, id: target.id,
    // goto saisit une adresse : le navigateur l'envoie comme une navigation.
    goto: async (path, final = path) => {
      await send("Page.navigate", { url: base + path });
      await until("chargement de " + path, () => loaded(final));
    },
    waitFor: (what, expr, ms) => until(what, () => js(expr), ms),
    // click clique comme un utilisateur (l'événement « click » passe par les mêmes écouteurs).
    click: sel => js(`document.querySelector(${JSON.stringify(sel)}).click(); 1`),
    set: (sel, value) => js(`document.querySelector(${JSON.stringify(sel)}).value = ${JSON.stringify(value)}; 1`),
    loaded,
  };
}
async function newTab(url = "about:blank") {
  const target = await (await fetch(devtools(`/json/new?${encodeURIComponent(url)}`), { method: "PUT" })).json();
  return attach(target);
}
async function waitChrome() {
  for (let i = 0; i < 150; i++) {
    try {
      debugPort = readFileSync(join(profile, "DevToolsActivePort"), "utf8").split("\n")[0];
      if ((await fetch(devtools("/json/version"))).ok) return;
    } catch {}
    await sleep(100);
  }
  console.log("Chrome n'a pas démarré");
  await stop();
  process.exit(77);
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
const show = r => r ? `${r.action}/${r.screen}${r.part ? "/" + r.part : ""} p${r.project_id ?? 0} t${r.ticket_id ?? 0} rang ${r.rank} clics ${r.clicks} ${r.result} ${r.journey}` : "aucune ligne";
// nouvelle attend qu'il y ait n lignes et rend la dernière.
async function lines(n) {
  await until(`${n} lignes d'usage (${rows().length} présentes)`, async () => rows().length >= n, 10000);
  return rows();
}
// stable vérifie, après un instant, qu'aucune ligne de plus n'est arrivée.
async function stable(n, what) {
  await sleep(1500);
  check(what, rows().length === n, `${rows().length} lignes au lieu de ${n}`);
}

try {
  await waitChrome();
  // Préparation sans navigateur : aucune ligne, et les actions s'exécutent quand même.
  await post("/reglages/abonnements", { name: "perso", token: "jeton", expires: new Date(Date.now() + 365 * 864e5).toISOString().slice(0, 10) });
  await post("/projets", { name: "boutique", remote_url: remote });
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket A", description: "d" });
  await state(1, '"step":"specification","state":"validation"');
  for (const p of ["/healthz", "/version", "/static/newton.css", "/tickets/1/etat", "/projets", "/a-traiter", "/tickets/1"]) await get(p);
  await stable(0, "sans navigateur (curl, script), rien n'est enregistré, actions comprises");

  // Parcours : Projets, un projet, « Nouveau ticket », « Créer le ticket ».
  const tab1 = await newTab();
  await tab1.goto("/projets");
  let r = await lines(1);
  check("ouvrir « Projets » : une ligne ouvrir_ecran", show(r[0]).startsWith("ouvrir_ecran/projets p0 t0 rang 1 clics 1 acceptee"), show(r[0]));
  await tab1.click('a[href="/projets/1"]');
  await tab1.waitFor("projet ouvert", 'location.pathname === "/projets/1" && document.readyState === "complete"');
  r = await lines(2);
  check("ouvrir un projet : kanban, rang 2, 2 clics", show(r[1]).startsWith("ouvrir_ecran/kanban p1 t0 rang 2 clics 2 acceptee"), show(r[1]));
  await tab1.click("#nouveau-ticket-ouvrir");
  await tab1.set("#nouveau-ticket [name=title]", "TITRE-secret-1");
  await tab1.set("#nouveau-ticket [name=description]", "DESCR-secrete-1");
  await tab1.click("#nouveau-ticket button[type=submit]");
  await tab1.waitFor("Kanban avec la confirmation", 'location.pathname === "/projets/1" && !!document.querySelector(".toast") && document.readyState === "complete"');
  r = await lines(3);
  check("créer un ticket : creer_ticket, 4 clics, rang 3", show(r[2]).startsWith("creer_ticket/kanban p1 t2 rang 3 clics 4 acceptee"), show(r[2]));
  check("les deux ouvertures et l'action forment un seul parcours", r[0].journey === r[1].journey && r[1].journey === r[2].journey && r[0].journey.length === 16);
  await stable(3, "la page affichée après l'action n'ajoute aucune ligne");
  await tab1.click(".toast a");
  await tab1.waitFor("fiche du ticket créé", 'location.pathname === "/tickets/2" && document.readyState === "complete"');
  r = await lines(4);
  check("« Voir la fiche » : ouverture d'écran normale, 1 clic, rang 4", // The part shown depends on how far the ticket has gone.
    /^ouvrir_ecran\/fiche(\/\w+)? p1 t2 rang 4 clics 1 acceptee /.test(show(r[3])), show(r[3]));
  await tab1.click("#menu-2 > summary");
  await tab1.click('form[action="/tickets/2/premier"] button');
  r = await lines(5);
  check("l'action suivante compte aussi le clic du lien (3 clics)", show(r[4]).startsWith("passer_premier/fiche p1 t2 rang 5 clics 3"), show(r[4]));
  await stable(5, "l'action sur la fiche n'ajoute pas de ligne pour la page qui suit");

  // Retour arrière.
  await tab1.js("history.back(); 1");
  r = await lines(6);
  check("un retour arrière ajoute une ouverture d'écran qui compte 1 clic", r[5].action === "ouvrir_ecran" && r[5].clicks === 1 && r[5].rank === 6, show(r[5]));

  // Deux onglets.
  const tab2 = await newTab("about:blank");
  await tab2.goto("/projets");
  r = await lines(7);
  check("un second onglet commence un parcours neuf", r[6].journey !== r[0].journey && r[6].rank === 1 && r[6].clicks === 1, show(r[6]));
  await tab1.click("a.brand");
  await tab1.waitFor("accueil", 'location.pathname === "/a-traiter" && document.readyState === "complete"');
  await tab2.click('a[href="/projets/1"]');
  await tab2.waitFor("projet dans l'onglet 2", 'location.pathname === "/projets/1" && document.readyState === "complete"');
  r = await lines(9);
  const t1 = r[7], t2 = r[8];
  check("les clics des deux onglets ne se mélangent pas",
    t1.journey === r[0].journey && t1.rank === 7 && t1.clicks === 2 && t2.journey === r[6].journey && t2.rank === 2 && t2.clicks === 2, `${show(t1)} | ${show(t2)}`);
  const known = new Set((await (await fetch(devtools("/json/list"))).json()).map(t => t.id));
  await tab2.js("window.open(location.href); 1", true);
  r = await lines(10);
  check("un onglet ouvert depuis un autre ne reprend pas ses clics", r[9].journey !== r[6].journey && r[9].journey !== r[0].journey && r[9].rank === 1 && r[9].clicks === 1, show(r[9]));
  for (const t of await (await fetch(devtools("/json/list"))).json()) if (!known.has(t.id) && t.type === "page") await fetch(devtools("/json/close/" + t.id));
  await tab2.js("window.close(); 1").catch(() => {});

  // Les six écrans, et /.
  const six = await newTab();
  const expect = [
    ["/projets", "/projets", x => x.screen === "projets" && !x.project_id && !x.ticket_id],
    ["/projets/1", "/projets/1", x => x.screen === "kanban" && x.project_id === 1 && !x.ticket_id],
    ["/tickets/1", "/tickets/1", x => x.screen === "fiche" && x.project_id === 1 && x.ticket_id === 1 && x.part],
    ["/tickets/1/journal", "/tickets/1/journal", x => x.screen === "journal" && x.project_id === 1 && x.ticket_id === 1],
    ["/a-traiter?ticket=1", "/a-traiter?ticket=1", x => x.screen === "a_traiter" && x.project_id === 1 && x.ticket_id === 1],
    ["/reglages", "/reglages", x => x.screen === "reglages" && !x.project_id && !x.ticket_id],
    ["/", "/a-traiter", x => x.screen === "a_traiter"],
  ];
  for (const [path, final, ok] of expect) {
    const before = rows().length;
    await six.goto(path, final);
    // Une page n'a pas fini d'arriver tant que sa ligne n'y est pas.
    await lines(before + 1);
    await sleep(700);
    const now = rows();
    check(`ouvrir ${path} : une seule ligne juste`, now.length === before + 1 && now[before].action === "ouvrir_ecran" && ok(now[before]), show(now[before]));
  }

  // Captures : l'affichage ne compte rien, un clic sur une capture compte.
  mkdirSync(join(data, "pieces", "1"), { recursive: true });
  writeFileSync(join(data, "pieces", "1", "capture.png"), Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==", "base64"));
  let before = rows().length;
  await six.goto("/tickets/1?partie=recette");
  await lines(before + 1);
  await six.waitFor("capture affichée", "!!document.querySelector('.shots img') && document.querySelector('.shots img').complete");
  await sleep(1000);
  check("afficher une fiche avec captures : seulement l'ouverture d'écran", rows().length === before + 1 && rows().at(-1).action === "ouvrir_ecran" && rows().at(-1).part === "recette", show(rows().at(-1)));
  await six.click(".shots a");
  r = await lines(before + 2);
  check("cliquer sur une capture : une ligne ouvrir_piece", show(r.at(-1)).startsWith("ouvrir_piece/fiche/recette p1 t1"), show(r.at(-1)));
  for (const t of await (await fetch(devtools("/json/list"))).json()) if (t.type === "page" && t.url.includes("/pieces/")) await fetch(devtools("/json/close/" + t.id));

  // La même capture ouverte depuis « À traiter », à la recette : comptée sur cet écran.
  await post("/tickets/1/valider");
  await state(1, '"step":"recette","state":"validation"');
  before = rows().length;
  await six.goto("/a-traiter?ticket=1");
  await lines(before + 1);
  await six.click(".shots a");
  r = await lines(before + 2);
  check("cliquer sur une capture dans « À traiter » : une ligne ouvrir_piece", show(r.at(-1)).startsWith("ouvrir_piece/a_traiter p1 t1"), show(r.at(-1)));
  for (const t of await (await fetch(devtools("/json/list"))).json()) if (t.type === "page" && t.url.includes("/pieces/")) await fetch(devtools("/json/close/" + t.id));

  // Page laissée ouverte pendant que des tickets avancent : la mise à jour en direct ne laisse rien.
  await six.goto("/projets/1");
  await lines(rows().length);
  await sleep(700);
  before = rows().length;
  const t0 = Date.now();
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket en direct", description: "d" });
  await six.waitFor("mise à jour en direct", "document.body.innerText.includes('Ticket en direct')", 20000);
  await sleep(Math.max(0, 10500 - (Date.now() - t0)));
  check("10 secondes de mises à jour en direct n'ajoutent aucune ligne", rows().length === before, `${rows().length - before} lignes de plus`);

  // Textes saisis : aucun n'arrive dans les données d'usage.
  await six.goto("/reglages");
  await six.click("#ajouter-abonnement > summary");
  await six.set("#ajouter-abonnement [name=name]", "NOM-abo-secret");
  await six.set("#ajouter-abonnement [name=token]", "TOKEN-secret-xyz");
  await six.click("#ajouter-abonnement button");
  await until("abonnement ajouté", async () => rows().some(x => x.action === "ajouter_abonnement"));
  // Resuming from the pause box takes a single click and counts as "reprendre".
  await six.goto("/tickets/2");
  before = rows().length;
  await six.click("#menu-2 > summary");
  await six.click('#menu-2 form[action="/tickets/2/pause"] button');
  await six.waitFor("encadré de pause", "!!document.querySelector('#pause button') && document.readyState === 'complete'");
  r = await lines(before + 1);
  check("mettre en pause par le menu : mettre_en_pause", show(r.at(-1)).startsWith("mettre_en_pause/fiche p1 t2") && r.at(-1).result === "acceptee", show(r.at(-1)));
  await six.click("#pause button");
  await six.waitFor("retour sur la fiche reprise", "location.pathname === '/tickets/2' && document.readyState === 'complete' && !document.getElementById('pause')");
  r = await lines(before + 2);
  check("reprendre depuis l'encadré : un clic, compté reprendre", show(r.at(-1)).startsWith("reprendre/fiche p1 t2") && r.at(-1).clicks === 1 && r.at(-1).result === "acceptee", show(r.at(-1)));

  const all = rows();
  const last = all.find(x => x.action === "ajouter_abonnement");
  check("ajouter un abonnement : une ligne, écran réglages", last.screen === "reglages" && last.result === "acceptee" && last.clicks >= 1, show(last));
  const dump = JSON.stringify(all);
  check("aucun texte saisi, ni token, dans les données d'usage", !["TITRE-secret", "DESCR-secrete", "NOM-abo-secret", "TOKEN-secret-xyz"].some(s => dump.includes(s)));
  check("toutes les lignes ont une action et un écran de la liste", all.every(x => x.action && x.screen && ["acceptee", "refusee"].includes(x.result)));
} catch (err) {
  failed++;
  console.log("ÉCHEC " + err.message);
}
await stop();
process.exit(failed ? 1 : 0);
