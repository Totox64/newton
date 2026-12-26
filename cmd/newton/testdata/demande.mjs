// « Modifier la demande » in a real Chrome. No dependency (Node 22 or later). Run by TestEditRequestInBrowser.
//   node demande.mjs <Chrome> <Newton URL> <ticket> <parent ticket> <work dir> [screenshots dir]
// Exit code: 0 all good, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, base, ticket, parent, work, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) if (await test()) return;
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
  await send("DOM.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: 1200, height: 900, deviceScaleFactor: 1, mobile: false });
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.pathname + location.search === '${path}'`));
  };
  const KEYS = { Escape: ["Escape", 27], Space: [" ", 32, " "] };
  const press = async name => {
    const [key, windowsVirtualKeyCode, text] = KEYS[name];
    const code = name;
    await send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", key, code, windowsVirtualKeyCode, text });
    await send("Input.dispatchKeyEvent", { type: "keyUp", key, code, windowsVirtualKeyCode });
  };
  // Chooses files in a file field, as the file chooser would.
  const choose = async (selector, files) => {
    const root = (await send("DOM.getDocument")).result.root.nodeId;
    const nodeId = (await send("DOM.querySelector", { nodeId: root, selector })).result.nodeId;
    await send("DOM.setFileInputFiles", { nodeId, files });
  };
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { captureBeyondViewport: true });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  return { js, goto, press, choose, shot };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
const same = (name, got, want) => check(name, JSON.stringify(got) === JSON.stringify(want), JSON.stringify(got));

const D = `document.getElementById('modifier-demande')`;
const OPEN = `!!${D} && ${D}.open`;
const click = selector => `document.querySelector(${JSON.stringify(selector)}).click(); 1`;
const OPENER = "#modifier-demande-ouvrir";
const SAVE = "#modifier-demande button[type=submit]";
// What the window holds.
const STATE = `(() => { const d = ${D}, f = d.querySelector('form'); return {
  title: f.title.value, description: f.description.value, kind: f.kind.value, parent: f.parent.value,
  dropped: [...f.querySelectorAll('input[name=retirer]:checked')].map(i => i.value),
  chosen: [...d.querySelectorAll('ul[aria-live] .n')].map(n => n.textContent),
  files: f.querySelector('input[type=file]').files.length,
  error: [...d.querySelectorAll('.msg.error')].map(m => m.textContent) }; })()`;
const BOX = `${D}.querySelector('input[name=retirer][value="ancien-journal.txt"]')`;
const type = (name, value) => `${D}.querySelector('[name=${name}]').value = ${JSON.stringify(value)};`;

const files = ["trace.log", "ecran-mesures.txt", "archive.zip"].map(n => {
  const path = join(work, n);
  writeFileSync(path, n);
  return path;
});
const [trace, twin, zip] = files;
const current = { title: "Essai", description: "Demande.", kind: "feature", parent: "", dropped: [], chosen: [], files: 0, error: [] };

try {
  const page = await open();
  const state = () => page.js(STATE);
  const opened = () => page.js(OPEN);
  const openWindow = async () => { await page.js(click(OPENER)); await until("ouverture", opened, 3000); };
  const escape = async () => { await page.press("Escape"); await until("fermeture", async () => !(await opened()), 3000); await sleep(200); /* the close event is delayed */ };
  const marker = () => page.js(`window.marker = 1`);
  const reloaded = () => page.js(`!window.marker && document.readyState === 'complete' && !!${D}`);

  await page.goto(`/tickets/${ticket}`);
  await page.shot("1-fiche");
  await openWindow();
  same("formulaire prérempli", await state(), current);

  // Removing and restoring with the keyboard.
  const style = () => page.js(`(() => { const li = ${BOX}.closest('li'); return [getComputedStyle(li.querySelector('.n')).textDecorationLine,
    getComputedStyle(li.querySelector('.gone')).display !== 'none', li.querySelector('.drop').innerText.trim()]; })()`);
  await page.js(`${BOX}.focus(); 1`);
  await page.press("Space");
  same("pièce marquée à retirer au clavier", await style(), ["line-through", true, "Rétablir"]);
  await page.press("Space");
  same("pièce rétablie au clavier", await style(), ["none", false, "Retirer"]);

  // Adding files, removing one of them, and the checks before sending, which count the kept pieces.
  await page.choose("#modifier-demande input[type=file]", [trace, zip]);
  await until("fichiers listés", async () => (await state()).chosen.length === 2, 3000);
  await page.js(click("#modifier-demande [data-retirer='1']"));
  same("nouveau fichier retiré", (await state()).chosen, ["trace.log"]);
  await page.choose("#modifier-demande input[type=file]", [twin]);
  await page.js(click(SAVE));
  check("même nom qu'une pièce gardée refusé avant envoi", (await state()).error.join().includes("Deux fichiers portent le nom « ecran-mesures.txt »"));
  check("la fenêtre reste ouverte", await opened());

  await page.js(type("title", "Abandonné"));
  await escape();
  same("focus rendu au bouton", await page.js(`document.activeElement.id`), "modifier-demande-ouvrir");
  await openWindow();
  same("réouverture aux valeurs actuelles", await state(), current);

  // Saving.
  await page.js(`${BOX}.click(); 1`);
  await page.choose("#modifier-demande input[type=file]", [trace]);
  await page.js(type("title", "Export des mesures sans effet") + type("kind", "bug") + type("parent", parent) +
    type("description", "Le bouton ne répond pas."));
  await page.shot("2-formulaire");
  await marker();
  await page.js(click(SAVE));
  await until("enregistrement", reloaded);
  check("fiche à jour", await page.js(`document.querySelector('h1').textContent.includes('Export des mesures sans effet') &&
    document.querySelector('#attente h2').textContent === 'En attente du ticket parent' &&
    [...document.querySelectorAll('.pj a')].map(a => a.textContent).join() === 'ecran-mesures.txt,trace.log'`));
  await page.shot("5-apres");

  // A refusal of the server: the window opens again with the input, and closing it starts from the ticket again.
  await openWindow();
  await page.js(type("title", "   ") + type("description", "Saisie refusée") + `${D}.querySelector('input[name=retirer]').click(); 1`);
  await marker();
  await page.js(click(SAVE));
  await until("refus", reloaded);
  await until("fenêtre rouverte", opened, 3000);
  let got = await state();
  check("saisie gardée après refus", got.description === "Saisie refusée" && got.dropped.join() === "ecran-mesures.txt" &&
    got.error.join().includes("obligatoire"), JSON.stringify(got));
  await page.shot("3-refus");
  await marker();
  await escape();
  await until("relecture de la fiche", reloaded);
  same("adresse de la fiche", await page.js(`location.pathname + location.search`), `/tickets/${ticket}`);
  await openWindow();
  got = await state();
  check("valeurs actuelles après un refus", got.title === "Export des mesures sans effet" && got.description === "Le bouton ne répond pas." &&
    !got.dropped.length && !got.error.length, JSON.stringify(got));

  // The ticket leaves during the input: the parent is removed first, so that it can start.
  await page.js(type("parent", ""));
  await marker();
  await page.js(click(SAVE));
  await until("parent retiré", reloaded);
  await openWindow();
  await page.js(type("title", "Texte à ne pas perdre"));
  await page.js(`fetch('/test/depart').then(r => r.status)`);
  await sleep(5000); // two rounds of the live update
  got = await state();
  check("fenêtre et saisie gardées après le départ", (await opened()) && got.title === "Texte à ne pas perdre", JSON.stringify(got));
  await marker();
  await page.js(click(SAVE));
  await until("bandeau", () => page.js(`!window.marker && document.readyState === 'complete' && !!document.querySelector('.unsent')`));
  check("bandeau « le ticket est parti »", await page.js(`document.querySelector('[role=alert] h2').textContent.startsWith('Le ticket est parti') &&
    document.querySelector('.unsent').textContent === 'Texte à ne pas perdre' && !${D} && !document.querySelector('${OPENER}')`));
  await page.shot("4-parti");
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
