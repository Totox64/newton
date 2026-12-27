// Essai de la mise à jour en direct dans un vrai Chrome, piloté par son protocole de débogage.
// Aucune dépendance : Node 22 ou plus (WebSocket intégré). Lancé par TestLiveUpdateInBrowser.
//   node navigateur.mjs <adresse de Newton> <dépôt git à cloner> <exécutable Chrome> <dossier de données> <dossier des fichiers à choisir>
// Avec NEWTON_CAPTURES=<dossier>, les captures de la barre du haut y sont enregistrées.
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, remote, chrome, data, dir] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
let DatabaseSync;
try { ({ DatabaseSync } = await import("node:sqlite")); } catch { console.log("node:sqlite absent"); process.exit(77); }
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

// The files chosen in the "new ticket" modal. Written before Chrome starts, so that a test can cut the script here.
// They must not outlive the run: the Go test removes their directory, but dies without doing so on Ctrl-C, so the
// script removes it on exit too, and makes SIGINT go through that exit.
process.on("exit", () => rmSync(dir, { recursive: true, force: true }));
process.on("SIGINT", () => process.exit(130));
const fichier = (nom, taille) => { const f = join(dir, nom); writeFileSync(f, "x".repeat(taille)); return f; };
const f1 = fichier("erreur.log", 2048), f2 = fichier("capture.png", 3 * 1024 * 1024), f3 = fichier("archive.zip", 10);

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
  return { js, send, goto, waitFor: (what, expr, ms) => until(what, () => js(expr), ms) };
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

  // Les replis choisis survivent à la mise à jour en direct : un repli refermé le reste, un repli ouvert aussi.
  const repli = id => `!!document.getElementById('${id}') && document.getElementById('${id}').open`;
  await page.goto("/a-traiter?ticket=1");
  await page.js("document.getElementById('lire-spec-1').open = false; document.getElementById('lire-architecture-1').open = true; window.__avant = document.getElementById('lire-spec-1'); 1");
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket replis", description: "d" });
  await state(3, '"step":"specification","state":"validation"');
  await page.waitFor("contenu remplacé", "document.querySelector('.inbox-list').innerText.includes('Ticket replis') && !window.__avant.isConnected", 20000);
  check("mise à jour en direct : un repli refermé reste fermé", !(await page.js(repli("lire-spec-1"))));
  check("mise à jour en direct : un repli ouvert reste ouvert", await page.js(repli("lire-architecture-1")));
  await post("/tickets/3/annuler");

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
  // The pause box follows the ticket too.
  const pauseBox = "!!document.getElementById('pause')";
  await post("/tickets/1/pause", { on: "1" });
  await page.waitFor("encadré de pause", pauseBox, 20000).catch(() => {});
  check("la fiche fait apparaître l'encadré de pause", await page.js(pauseBox));
  await post("/tickets/1/pause", { on: "0" });
  await page.waitFor("encadré de pause retiré", "!" + pauseBox, 20000).catch(() => {});
  check("la fiche retire l'encadré à la reprise", !(await page.js(pauseBox)));
  check("sans rechargement complet (pause)", (await page.js("window.__marque")) === 1);
  await post("/tickets/1/valider");
  await page.waitFor("fiche à jour", "document.querySelector('main').innerText.includes('Valider la recette')", 20000).catch(() => {});
  check("la fiche suit son ticket", (await page.js("document.querySelector('main').innerText")).includes("Valider la recette"));
  check("sans rechargement complet", (await page.js("window.__marque")) === 1);
  await post("/tickets/1/annuler");
  await page.waitFor("départ de la fiche annulée", "!location.pathname.startsWith('/tickets/')", 8000).catch(() => {});
  check("un ticket annulé ramène à une page utile", !(await page.js("location.pathname")).startsWith("/tickets/"), await page.js("location.pathname"));

  // 4. La modale « Nouveau ticket » : clavier, focus, fichiers choisis et mise à jour en direct.
  const D = "document.getElementById('nouveau-ticket')";
  const OPEN = "document.getElementById('nouveau-ticket-ouvrir')";
  const key = async (k, code) => {
    for (const type of ["rawKeyDown", "keyUp"]) await page.send("Input.dispatchKeyEvent", { type, key: k, code: k, windowsVirtualKeyCode: code });
  };
  const choose = async (...files) => {
    const doc = (await page.send("DOM.getDocument", {})).result.root.nodeId;
    const node = (await page.send("DOM.querySelector", { nodeId: doc, selector: "#nouveau-ticket input[type=file]" })).result.nodeId;
    await page.send("DOM.setFileInputFiles", { files, nodeId: node });
  };
  const listed = "[...document.querySelectorAll('#pieces-choisies li')].map(li => li.innerText.replace(/\\s+/g, ' ').trim())";
  await page.goto("/projets/1");
  await page.send("Page.bringToFront");
  check("modale : fermée au départ", !(await page.js(`${D}.open`)) && !(await page.js("!!document.querySelector('details#nouveau-ticket')")));
  // Le focus revient sur l'événement close, qui arrive en différé : on l'attend avant de juger.
  const focusRendu = () => page.waitFor("retour du focus", `!${D}.open && document.activeElement === ${OPEN}`, 5000).catch(() => {});
  await page.js(`${OPEN}.click(); 1`);
  check("modale : ouverte au clic, en modale", await page.js(`${D}.open && ${D}.matches(':modal')`));
  check("modale : le focus est dedans", await page.js(`${D}.contains(document.activeElement)`));
  await key("Escape", 27);
  await focusRendu();
  check("modale : Échap ferme et rend le focus au bouton", !(await page.js(`${D}.open`)) && (await page.js(`document.activeElement === ${OPEN}`)));
  await page.js(`${OPEN}.click(); 1`);
  const tabbed = [];
  for (let i = 0; i < 12; i++) { await key("Tab", 9); tabbed.push(await page.js(`${D}.contains(document.activeElement) || document.activeElement === document.body`)); }
  check("modale : la tabulation ne sort pas de la boîte (ni sur la page)", tabbed.every(Boolean), tabbed.join(","));
  check("modale : le reste de la page est inatteignable", await page.js("!document.querySelector('main .board a') || !document.querySelector('main .board a').matches(':focus')"));
  await page.js(`${D}.close(); 1`);
  for (const [nom, sel] of [["Fermer", ".modal-h [data-modal-close]"], ["Annuler", ".actions [data-modal-close]"]]) {
    await page.js(`${OPEN}.click(); 1`);
    await page.js(`document.querySelector('#nouveau-ticket ${sel}').click(); 1`);
    await focusRendu();
    check(`modale : « ${nom} » ferme et rend le focus au bouton`, !(await page.js(`${D}.open`)) && (await page.js(`document.activeElement === ${OPEN}`)));
  }

  // The cursor is in the title as soon as the dialog opens, and the keyboard order around it is unchanged.
  const TITLE = `${D}.querySelector('[name=title]')`;
  const titleValue = () => page.js(`${TITLE}.value`);
  const onTitle = () => page.js(`${D}.open && document.activeElement === ${TITLE}`);
  const active = () => page.js("document.activeElement.getAttribute('name') || document.activeElement.innerText");
  // Enter and Space need their text to act on a button or a field.
  const press = async (k, code, vk, text) => {
    await page.send("Input.dispatchKeyEvent", { type: "keyDown", key: k, code, text, windowsVirtualKeyCode: vk });
    await page.send("Input.dispatchKeyEvent", { type: "keyUp", key: k, code, windowsVirtualKeyCode: vk });
  };
  const activations = [["Entrée", "Enter", "Enter", 13, "\r"], ["Espace", " ", "Space", 32, " "]];
  const shiftTab = async () => {
    for (const type of ["rawKeyDown", "keyUp"]) await page.send("Input.dispatchKeyEvent", { type, key: "Tab", code: "Tab", windowsVirtualKeyCode: 9, modifiers: 8 });
  };
  // The dialog is emptied on the close event, which is deferred: reopening before it would keep the input.
  const closedBy = async fermer => {
    await page.js(`window.__closed = false; ${D}.addEventListener('close', () => (window.__closed = true), { once: true }); 1`);
    await fermer();
    await page.waitFor("événement close", "window.__closed", 5000).catch(() => {});
  };
  const close = () => closedBy(() => page.js(`${D}.close(); 1`));
  await page.js(`${OPEN}.click(); 1`);
  check("titre : actif après un clic", await onTitle(), await active());
  await page.send("Input.insertText", { text: "Sans autre geste" });
  check("titre : le texte tapé s'y inscrit", (await titleValue()) === "Sans autre geste", await titleValue());
  await close();
  for (const [nom, k, code, vk, text] of activations) {
    await page.js(`${OPEN}.focus(); 1`);
    await press(k, code, vk, text);
    check(`titre : actif et vide après ouverture par ${nom}`, (await onTitle()) && (await titleValue()) === "", await active());
    await close();
  }
  for (const [nom, k, code, vk, text] of activations) {
    await page.js(`${OPEN}.click(); 1`);
    await press(k, code, vk, text);
    await sleep(300);
    check(`titre : ${nom} juste après l'ouverture ne ferme pas la fenêtre`, await page.js(`${D}.open`));
    await close();
  }
  for (const [nom, fermer] of [
    ["Fermer", () => page.js(`${D}.querySelector('.modal-h [data-modal-close]').click(); 1`)],
    ["Annuler", () => page.js(`${D}.querySelector('.actions [data-modal-close]').click(); 1`)],
    ["Échap", () => key("Escape", 27)],
  ]) {
    await page.js(`${OPEN}.click(); 1`);
    await closedBy(fermer);
    check(`titre, « ${nom} » : le focus revient sur « Nouveau ticket »`, await page.js(`!${D}.open && document.activeElement === ${OPEN}`));
    await page.js(`${OPEN}.click(); 1`);
    check(`titre, « ${nom} » : actif à la réouverture`, await onTitle(), await active());
    await close();
  }
  await page.js(`${OPEN}.click(); 1`);
  const back = [];
  for (let i = 0; i < 3; i++) { await shiftTab(); back.push(await active()); }
  check("titre : Maj + Tab atteint la priorité, le type puis « Fermer »", back.join(",") === "prio,kind,✕ Fermer", back.join(","));
  check("titre : « Fermer » montre son contour au clavier", await page.js(`document.activeElement.matches('.modal-h [data-modal-close]:focus-visible') && getComputedStyle(document.activeElement).outlineStyle !== 'none'`));
  await page.js(`${TITLE}.focus(); 1`);
  await key("Tab", 9);
  check("titre : Tab atteint la description", (await active()) === "description", await active());
  await close();

  await page.js(`${OPEN}.click(); document.querySelector('#nouveau-ticket [name=title]').value = 'Titre saisi'; document.querySelector('#nouveau-ticket [name=description]').value = 'Texte saisi'; 1`);
  await choose(f1);
  await choose(f2);
  let l = await page.js(listed);
  check("fichiers : les choix successifs s'ajoutent, avec leur taille", l.length === 2 && l[0].includes("erreur.log") && l[0].includes("2,0 Ko") && l[1].includes("capture.png") && l[1].includes("3,0 Mo"), l.join(" | "));
  check("fichiers : le champ porte les deux fichiers", (await page.js(`${D}.querySelector('input[type=file]').files.length`)) === 2);
  // Un changement côté serveur pendant que la modale est ouverte ne touche à rien.
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket C", description: "d" });
  await sleep(5500);
  check("rafraîchissement : la modale reste ouverte", await page.js(`${D}.open`));
  check("rafraîchissement : le texte saisi reste", (await page.js("document.querySelector('#nouveau-ticket [name=title]').value")) === "Titre saisi" && (await page.js("document.querySelector('#nouveau-ticket [name=description]').value")) === "Texte saisi");
  check("rafraîchissement : les fichiers choisis restent", (await page.js(listed)).length === 2 && (await page.js(`${D}.querySelector('input[type=file]').files.length`)) === 2);
  await page.js("document.querySelector('#pieces-choisies [data-retirer]').click(); 1");
  l = await page.js(listed);
  check("fichiers : « Retirer » enlève un fichier de la liste et du champ", l.length === 1 && l[0].includes("capture.png") && (await page.js(`${D}.querySelector('input[type=file]').files.length`)) === 1, l.join(" | "));

  // Refus avant envoi (type non accepté) : rien n'est envoyé, la saisie reste.
  await choose(f3);
  const avant = await page.js("location.href");
  await page.js(`${D}.querySelector('form').requestSubmit(); 1`);
  check("envoi : un type refusé est signalé dans la modale, sans envoi", (await page.js(`!!${D}.querySelector('[data-client-error]') && ${D}.querySelector('[data-client-error]').innerText.includes('archive.zip')`)) && (await page.js("location.href")) === avant);
  await page.js("document.querySelectorAll('#pieces-choisies [data-retirer]')[1].click(); 1");
  check("envoi : le message disparaît quand le fichier est retiré", !(await page.js(`!!${D}.querySelector('[data-client-error]')`)));

  // Refus du serveur : la modale se rouvre avec le message et la saisie.
  await page.js(`const t = document.querySelector('#nouveau-ticket [name=title]'); t.removeAttribute('maxlength'); t.value = 'é'.repeat(201); ${D}.querySelector('form').requestSubmit(); 1`);
  await page.waitFor("refus du serveur", `!!document.querySelector('#nouveau-ticket .msg.error[role=alert]') && ${D}.open`, 10000).catch(() => {});
  check("refus serveur : la modale est ouverte avec le message", await page.js(`${D}.open && ${D}.querySelector('.msg.error').innerText.includes('200 caractères') && ${D}.querySelector('.msg.error').innerText.includes('Choisis de nouveau')`));
  check("refus serveur : type, titre et description conservés", (await page.js("document.querySelector('#nouveau-ticket [name=title]').value")).length === 201 && (await page.js("document.querySelector('#nouveau-ticket [name=description]').value")) === "Texte saisi");

  // After a server refusal, the cursor is at the end of the kept title and the message is visible. The refusal
  // comes from the description: a title over its maxlength would block any further typing.
  await page.goto("/projets/1");
  await page.js(`${OPEN}.click(); ${D}.querySelector('select').value = 'bug'; ${D}.querySelector('[name=prio]').checked = true; ${TITLE}.value = 'Titre gardé'; const desc = ${D}.querySelector('[name=description]'); desc.removeAttribute('maxlength'); desc.value = 'd'.repeat(20001); window.__old = true; ${D}.querySelector('form').requestSubmit(); 1`);
  await page.waitFor("refus de la description", `!window.__old && document.readyState === 'complete' && !!document.querySelector('#nouveau-ticket .msg.error') && ${D}.open`, 10000);
  check("refus : le titre est actif", await onTitle(), await active());
  const caret = await page.js(`[${TITLE}.selectionStart, ${TITLE}.selectionEnd, ${TITLE}.value.length]`);
  check("refus : le curseur est à la fin du titre", caret[0] === caret[2] && caret[1] === caret[2], caret.join(","));
  await page.send("Input.insertText", { text: "!" });
  check("refus : un caractère tapé complète le titre conservé", (await titleValue()) === "Titre gardé!", await titleValue());
  check("refus : type, description et priorité conservés", await page.js(`${D}.querySelector('select').value === 'bug' && ${D}.querySelector('[name=description]').value.length === 20001 && ${D}.querySelector('[name=prio]').checked`));
  check("refus : le message est annoncé et relié au titre", await page.js(`${D}.querySelector('.msg.error').getAttribute('role') === 'alert' && document.getElementById(${TITLE}.getAttribute('aria-describedby')) === ${D}.querySelector('.msg.error')`));
  check("refus : le message est visible sans faire défiler", await page.js(`(() => { const m = ${D}.querySelector('.msg.error').getBoundingClientRect(), d = ${D}.getBoundingClientRect(); return m.height > 0 && m.top >= Math.max(d.top, 0) && m.bottom <= Math.min(d.bottom, innerHeight) && m.left >= Math.max(d.left, 0) && m.right <= Math.min(d.right, innerWidth); })()`));
  await closedBy(() => key("Escape", 27));
  check("refus : Échap ferme et rend le focus au bouton", await page.js(`!${D}.open && document.activeElement === ${OPEN}`));
  check("refus : fermé, le titre ne renvoie plus au message", !(await page.js(`${TITLE}.hasAttribute('aria-describedby')`)));

  // Une modale fermée après une saisie ne fige pas le kanban, y compris après un refus du serveur.
  const board = "document.querySelector('.board').innerText";
  const filled = `[...${D}.querySelectorAll('input[name=title], textarea')].some(f => f.value !== '') || ${D}.querySelector('select').value !== 'feature' || ${D}.querySelector('input[type=file]').files.length > 0 || !!document.querySelector('#pieces-choisies li') || !!${D}.querySelector('.msg.error')`;
  const closers = {
    "Annuler": () => page.js(`${D}.querySelector('.actions [data-modal-close]').click(); 1`),
    "Fermer": () => page.js(`${D}.querySelector('.modal-h [data-modal-close]').click(); 1`),
    "Échap": () => key("Escape", 27),
  };
  let n = 0;
  const closedThenLive = async (nom, contexte) => {
    await closers[nom]();
    await page.waitFor("fermeture par " + nom, `!${D}.open`, 5000).catch(() => {});
    const titre = "Ticket ailleurs " + ++n;
    await post("/projets/1/tickets", { kind: "feature", title: titre, description: "d" });
    await page.waitFor(titre, `${board}.includes('${titre}')`, 8000).catch(() => {});
    check(`${contexte}, « ${nom} » : le kanban suit de nouveau`, (await page.js(board)).includes(titre));
    await page.js(`${OPEN}.click(); 1`);
    check(`${contexte}, « ${nom} » : la modale rouvre vide`, !(await page.js(filled)));
    await page.js(`${D}.close(); 1`);
  };
  await closedThenLive("Annuler", "après un refus");
  for (const nom of Object.keys(closers)) {
    // Un refus frais pour chaque moyen de fermeture, puis une saisie sur une page neuve.
    await page.goto("/projets/1");
    await page.js(`${OPEN}.click(); const t = document.querySelector('#nouveau-ticket [name=title]'); t.removeAttribute('maxlength'); t.value = 'é'.repeat(201); ${D}.querySelector('form').requestSubmit(); 1`);
    await page.waitFor("refus du serveur", `!!document.querySelector('#nouveau-ticket .msg.error') && ${D}.open`, 10000);
    if (nom !== "Annuler") await closedThenLive(nom, "après un refus");
    await page.goto("/projets/1");
    await page.js(`${OPEN}.click(); ${D}.querySelector('select').value = 'bug'; ${D}.querySelector('[name=title]').value = 'Abandonné'; ${D}.querySelector('[name=description]').value = 'Abandonné'; 1`);
    await choose(f1);
    await closedThenLive(nom, "après une saisie");
  }
  // The « Autonome » box: keyboard, and closing drops the choice, both on a plain and on an autonomous project.
  const BOX = `${D}.querySelector('input[name=autonome]')`;
  const boxState = () => page.js(`${BOX}.checked`);
  for (const autonomous of [false, true]) {
    const projet = autonomous ? "projet autonome" : "projet non autonome";
    await post("/projets/1/autonome", { on: autonomous ? "1" : "0" });
    await page.goto("/projets/1");
    await page.js(`${OPEN}.click(); 1`);
    check(`case, ${projet} : elle s'ouvre dans l'état du projet`, (await boxState()) === autonomous);
    for (let i = 0; i < 12 && !(await page.js(`document.activeElement === ${BOX}`)); i++) await key("Tab", 9);
    check(`case, ${projet} : Tab lui donne le focus`, await page.js(`document.activeElement === ${BOX}`));
    await page.send("Input.dispatchKeyEvent", { type: "keyDown", key: " ", code: "Space", text: " ", windowsVirtualKeyCode: 32 });
    await page.send("Input.dispatchKeyEvent", { type: "keyUp", key: " ", code: "Space", windowsVirtualKeyCode: 32 });
    check(`case, ${projet} : Espace la bascule`, (await boxState()) === !autonomous);
    const size = await page.js(`(r => [r.width, r.height])(${BOX}.getBoundingClientRect())`);
    check(`case, ${projet} : taille normale`, size.every(v => v >= 10 && v <= 24), size.join(" × "));
    await page.js(`${D}.close(); 1`);
    for (const nom of Object.keys(closers)) {
      for (const refus of [false, true]) {
        const contexte = `case, ${projet}, « ${nom} » après ${refus ? "un refus" : "une saisie"}`;
        await page.goto("/projets/1");
        await page.js(`${OPEN}.click(); ${BOX}.click(); 1`);
        if (refus) {
          await page.js(`const t = document.querySelector('#nouveau-ticket [name=title]'); t.removeAttribute('maxlength'); t.value = 'é'.repeat(201); ${D}.querySelector('form').requestSubmit(); 1`);
          await page.waitFor("refus du serveur", `!!document.querySelector('#nouveau-ticket .msg.error') && ${D}.open`, 10000);
          check(`${contexte} : le choix est conservé après le refus`, (await boxState()) === !autonomous);
        }
        await closers[nom]();
        await page.waitFor("fermeture par " + nom, `!${D}.open`, 5000).catch(() => {});
        // The close event is deferred: wait for the focus to be back before judging.
        await focusRendu();
        await page.js(`${OPEN}.click(); 1`);
        check(`${contexte} : elle revient à l'état du projet`, (await boxState()) === autonomous);
        await page.js(`${D}.close(); 1`);
        await focusRendu();
      }
    }
  }
  await post("/projets/1/autonome", { on: "0" });

  // The PRIO box: a tick left in a closed modal does not freeze the board, and the modal reopens unticked.
  await page.goto("/projets/1");
  const prioBox = `${D}.querySelector('[name=prio]')`;
  await page.js(`${OPEN}.click(); 1`);
  check("PRIO : la case est décochée au départ", !(await page.js(`${prioBox}.checked`)));
  await page.js(`${prioBox}.click(); 1`);
  await closers["Annuler"]();
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket après PRIO", description: "d" });
  await page.waitFor("kanban après la case PRIO", `${board}.includes('Ticket après PRIO')`, 8000).catch(() => {});
  check("PRIO : case cochée puis modale fermée, le kanban suit", (await page.js(board)).includes("Ticket après PRIO"));
  await page.js(`${OPEN}.click(); 1`);
  check("PRIO : la modale rouvre case décochée", !(await page.js(`${prioBox}.checked`)));
  // Same after a refusal, where the server renders the box ticked.
  await page.js(`${prioBox}.click(); const titre = ${D}.querySelector('[name=title]'); titre.removeAttribute('maxlength'); titre.value = 'é'.repeat(201); ${D}.querySelector('form').requestSubmit(); 1`);
  await page.waitFor("refus avec la case PRIO", `!!document.querySelector('#nouveau-ticket .msg.error') && ${D}.open`, 10000);
  check("PRIO : après un refus, la case reste cochée", await page.js(`${prioBox}.checked`));
  await closers["Annuler"]();
  await page.js(`${OPEN}.click(); 1`);
  check("PRIO : après un refus abandonné, la modale rouvre case décochée", !(await page.js(`${prioBox}.checked`)));
  await page.js(`${D}.close(); 1`);

  // 5. Le bouton « Nouveau ticket » est aligné avec les autres commandes de l'en-tête.
  // En dernier : changer la taille de la fenêtre perturbe les contrôles de focus qui suivraient.
  await page.goto("/projets/1");
  await page.send("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  const boxes = await page.js(`["#nouveau-ticket-ouvrir", ".head form.inline select", ".head form.inline button", ".head .toggle"].map(s => { const r = document.querySelector(s).getBoundingClientRect(); return { milieu: r.top + r.height / 2, hauteur: r.height }; })`);
  const milieux = boxes.map(b => b.milieu);
  check("en-tête : « Nouveau ticket », la fusion et « Autonome » sont sur le même axe", Math.max(...milieux) - Math.min(...milieux) <= 1.5, milieux.join(" / "));
  check("en-tête : « Nouveau ticket » a la hauteur du choix de fusion", Math.abs(boxes[0].hauteur - boxes[1].hauteur) <= 1.5, boxes[0].hauteur + " / " + boxes[1].hauteur);

  // 6. Le lien du projet dans la barre : clic, mise à jour en direct, retour arrière.
  const LIEN = "document.querySelector('header.bar .tab.project')";
  const lien = () => page.js(`(a => a ? a.getAttribute('href') + (a.classList.contains('on') ? ' actif ' : ' ') + a.textContent.trim() : 'absent')(${LIEN})`);
  const lire = (sql, ...args) => {
    const db = new DatabaseSync(join(data, "newton.db"), { readOnly: true, timeout: 5000 });
    try { return db.prepare(sql).get(...args); } finally { db.close(); }
  };
  const ouvertures = () => lire("SELECT count(*) AS n FROM usage_actions WHERE action = 'ouvrir_ecran' AND screen = 'kanban' AND project_id = 1").n;
  const dernier = () => lire("SELECT project_id AS id FROM last_project")?.id;
  await page.goto("/reglages");
  const avantClic = ouvertures();
  await page.js(`${LIEN}.click(); 1`);
  await page.waitFor("kanban par la barre", "location.pathname === '/projets/1' && document.readyState === 'complete'", 8000).catch(() => {});
  check("barre : un clic sur le lien ouvre le kanban du projet", (await page.js("location.pathname")) === "/projets/1" && (await lien()) === "/projets/1 actif boutique", await lien());
  await until("ouverture comptée", () => ouvertures() > avantClic, 8000).catch(() => {});
  check("barre : l'ouverture par le lien est comptée comme une ouverture du kanban", ouvertures() === avantClic + 1, avantClic + " puis " + ouvertures());

  // Une autre fenêtre consulte un second projet : la page rechargée en place garde son projet, actif.
  await post("/projets", { name: "atelier", remote_url: remote });
  await new Promise((resolve, reject) => {
    http.get(base + "/projets/2", { headers: { "Sec-Fetch-Mode": "navigate" } }, res => { res.resume(); res.on("end", resolve); }).on("error", reject);
  });
  await page.js(`window.__marque = 1; ${LIEN}.dataset.ancien = 1; 1`);
  await post("/projets/1/tickets", { kind: "feature", title: "Ticket direct", description: "d" });
  await page.waitFor("barre rechargée", `!!${LIEN} && !${LIEN}.dataset.ancien && document.querySelector('.board').innerText.includes('Ticket direct')`, 10000).catch(() => {});
  check("barre : après la mise à jour en direct, même lien, toujours actif", (await lien()) === "/projets/1 actif boutique" && !(await page.js(`!!${LIEN}.dataset.ancien`)) && (await page.js("window.__marque")) === 1, await lien());
  check("barre : la mise à jour en direct n'est pas une consultation", dernier() === 2, String(dernier()));

  await page.goto("/projets/1");
  await page.goto("/projets/2");
  await page.js("history.back(); 1");
  await page.waitFor("retour arrière", "location.pathname === '/projets/1' && document.readyState === 'complete'", 8000).catch(() => {});
  await until("retour arrière noté", () => dernier() === 1, 8000).catch(() => {});
  await page.goto("/reglages");
  check("barre : après un retour arrière, le lien désigne le kanban réaffiché", (await lien()) === "/projets/1 boutique", await lien());

  // 7. La barre sur une fenêtre étroite, avec un nom de projet de 80 caractères sans espace.
  // Le formulaire s'arrête à 40 : le nom est allongé directement dans la base de l'essai.
  await post("/projets", { name: "long", remote_url: remote });
  const long = "x".repeat(80);
  const db = new DatabaseSync(join(data, "newton.db"), { timeout: 5000 });
  const longId = db.prepare("SELECT id FROM projects WHERE name = 'long'").get().id;
  db.prepare("UPDATE projects SET name = ? WHERE id = ?").run(long, longId);
  db.close();
  await page.goto("/projets/" + longId);
  // La fiche est désignée par son titre : les numéros dépendent des tickets créés plus haut.
  const fiche = "/tickets/" + lire("SELECT id FROM tickets WHERE title = 'Ticket direct'").id;
  const capture = async nom => {
    if (!process.env.NEWTON_CAPTURES) return;
    const r = await page.send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(process.env.NEWTON_CAPTURES, nom), Buffer.from(r.result.data, "base64"));
  };
  for (const width of [420, 1280]) {
    await page.send("Emulation.setDeviceMetricsOverride", { width, height: 700, deviceScaleFactor: 1, mobile: false });
    for (const [ecran, path] of [["kanban", "/projets/" + longId], ["reglages", "/reglages"], ["a-traiter", "/a-traiter"], ["mesures", "/mesures"], ["projets", "/projets"], ["fiche", fiche]]) {
      await page.goto(path);
      const m = await page.js(`({
        scroll: document.documentElement.scrollWidth, width: document.documentElement.clientWidth,
        links: [...document.querySelectorAll('header.bar a, header.bar .usage-bar > summary')].map(a => {
          const r = a.getBoundingClientRect(), hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
          return { nom: a.textContent.trim().slice(0, 20), ok: r.width > 0 && r.left >= 0 && r.right <= document.documentElement.clientWidth && a.contains(hit) };
        }),
      })`);
      const bar = await page.js("document.querySelector('header.bar').scrollWidth <= document.querySelector('header.bar').clientWidth");
      check(`${width} px, ${ecran} : la barre tient`, bar);
      // À 420 px, les tableaux de Mesures débordent d'eux-mêmes, avec ou sans lien de projet : seule la barre y est jugée.
      if (ecran !== "mesures" || width > 420) check(`${width} px, ${ecran} : pas de défilement horizontal`, m.scroll <= m.width, m.scroll + " / " + m.width);
      // Newton, À traiter, le projet, Projets, Mesures, the machine summary, the subscriptions (a frame that opens, not a link) and ⚙.
      check(`${width} px, ${ecran} : les 8 liens de la barre sont visibles et cliquables`, m.links.length === 8 && m.links.every(l => l.ok), JSON.stringify(m.links.filter(l => !l.ok)));
      await capture(`barre-${width}-${ecran}.png`);
    }
  }
  await page.goto("/projets/" + longId);
  check("nom tronqué : le nom complet est au survol et dans le texte du lien", (await page.js(`const a = document.querySelector('.bar .tab.project'); a.title === '${long}' && a.textContent.trim() === '${long}'`)));
  check("nom tronqué : le texte est bien coupé à l'affichage", await page.js("const s = document.querySelector('.bar .tab.project span'); s.scrollWidth > s.clientWidth"));
  // 8. Mesures : la mise à jour en direct garde l'axe, la période, le détail et la page choisis.
  await page.send("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false });
  const modele = "modèle & co ? #1 100%+";
  const ecrire = fn => {
    const db = new DatabaseSync(join(data, "newton.db"), { timeout: 5000 });
    try { fn(db); } finally { db.close(); }
  };
  const maintenant = () => new Date().toISOString().replace(/\.\d+Z$/, "Z");
  const executions = (db, agent, model, n) => {
    const q = db.prepare("INSERT INTO runs (project_id, subscription_id, agent, model, status, duration_ms, started_at) VALUES (1, 1, ?, ?, 'done', 1000, ?)");
    for (let i = 0; i < n; i++) q.run(agent, model, maintenant());
  };
  ecrire(db => {
    executions(db, "testeur", modele, 120);
    // Le nombre de pages attendu plus bas ne doit pas dépendre de ce que les tickets des étapes précédentes ont journalisé.
    db.exec("DELETE FROM events");
    const q = db.prepare("INSERT INTO events (at, kind, message) VALUES (?, 'echec', ?)");
    for (let i = 0; i < 120; i++) q.run(maintenant(), "essai " + i);
  });
  // Ce que l'utilisateur a choisi : famille, axe, période, titre, colonne d'axe et page de la liste.
  const vue = () => page.js(`[...document.querySelectorAll('main .fam a.on, main .pills a.on, main .crumb, main h1, main table.axis tr:not(.grp) th:first-child, main .pager span:not(.off)')]
    .map(e => e.textContent.trim().replace(/ · \\d+ exécutions/, '')).join(' | ')`);
  const executionsAgent = () => page.js("Number(document.querySelector('main tfoot td').textContent.replace(/\\s/g, ''))");
  let changements = 0;
  const vues = [
    ["axe et période", "/mesures?axe=agent&periode=30j", ["Agent", "30 jours"]],
    ["détail en page 2", "/mesures?" + new URLSearchParams({ axe: "modele", page: "2", periode: "30j", valeur: modele }), [modele, "30 jours", "Page 2 sur 3"]],
    ["technique en page 2", "/mesures/technique?page=2", ["Technique", "Page 2 sur 3"]],
    ["usage sur 30 jours", "/mesures/usage?periode=30j", ["Usage de l'interface", "30 jours"]],
  ];
  for (const [nom, path, attendu] of vues) {
    await page.goto(path);
    const avantMaj = await vue();
    check(`mesures, ${nom} : la vue demandée est affichée`, attendu.every(t => avantMaj.includes(t)), avantMaj);
    await page.js("window.__marque = 1");
    for (const tour of [1, 2]) {
      // La première vue reçoit aussi une exécution : elle doit apparaître seule.
      const total = nom === "axe et période" ? await executionsAgent() : null;
      if (total !== null) ecrire(db => executions(db, "architecte", "opus", 1));
      await page.js("window.__ancien = document.querySelector('main h1'); 1");
      await post("/projets/1/tickets", { kind: "feature", title: "Changement " + ++changements, description: "d" });
      await page.waitFor("contenu remplacé sur " + path, "!window.__ancien.isConnected", 20000);
      const apres = await vue();
      check(`mesures, ${nom}, mise à jour ${tour} : la vue ne change pas`, apres === avantMaj, apres);
      check(`mesures, ${nom}, mise à jour ${tour} : sans rechargement complet`, (await page.js("window.__marque")) === 1);
      if (total !== null) {
        await page.waitFor("nouvelle exécution", `Number(document.querySelector('main tfoot td').textContent.replace(/\\s/g, '')) > ${total}`, 20000).catch(() => {});
        check(`mesures, ${nom}, mise à jour ${tour} : la nouvelle exécution apparaît seule`, (await executionsAgent()) > total, total + " puis " + (await executionsAgent()));
      }
    }
  }
} catch (err) {
  failed++;
  console.log("ÉCHEC " + err.message);
}
await stop();
process.exit(failed ? 1 : 0);
