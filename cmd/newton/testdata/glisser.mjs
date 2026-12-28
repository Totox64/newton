// Cards dragged with the mouse in a real Chrome, driven by its debugging protocol. No dependency (Node 22 or later).
// Started by TestDragInBrowser, which serves Newton.
//   node glisser.mjs <Newton URL> <control URL> <Chrome executable> [screenshot directory]
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const drive = async query => (await fetch(`${control}/?${query}`)).json();

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
async function stop() {
  proc.kill("SIGKILL");
  await gone;
  rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}

async function run() {
  const portFile = join(profile, "DevToolsActivePort");
  for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100);
  if (!existsSync(portFile)) { console.log("Chrome n'a pas démarré"); await stop(); process.exit(77); }
  await sleep(200);
  const port = readFileSync(portFile, "utf8").split("\n")[0];
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: "PUT" })).json();
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise(r => (ws.onopen = r));
  let id = 0, intercepted = null;
  const pending = new Map();
  ws.onmessage = m => {
    const d = JSON.parse(m.data);
    if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); }
    if (d.method === "Input.dragIntercepted") intercepted = d.params.data;
  };
  const send = (method, params = {}) => new Promise(r => { pending.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
  await send("Runtime.enable");
  await send("Page.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: 1500, height: 900, deviceScaleFactor: 1, mobile: false });
  await send("Input.setInterceptDrags", { enabled: true });
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  const loaded = path => js(`document.readyState === 'complete' && location.pathname === '${path}'`);
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => loaded(path));
  };
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };

  // The card of a title, and the titles of a column as displayed.
  const card = title => `[...document.querySelectorAll('.card')].find(c => c.querySelector('.t').lastChild.textContent.trim() === '${title}')`;
  const column = step => js(`[...document.querySelectorAll('.col[data-step="${step}"] .card .t')].map(t => t.lastChild.textContent.trim()).join(' ')`);
  const rect = expr => js(`(() => { const r = (${expr}).getBoundingClientRect(); return { left: r.left, top: r.top, width: r.width, height: r.height, bottom: r.bottom }; })()`);
  const top = async title => { const r = await rect(card(title)); return { x: r.left + r.width / 2, y: r.top + 5 }; };
  const low = async title => { const r = await rect(card(title)); return { x: r.left + r.width / 2, y: r.bottom - 5 }; };
  const foot = async step => { const r = await rect(`document.querySelector('.col[data-step="${step}"]')`); return { x: r.left + r.width / 2, y: r.bottom - 3 }; };

  const mouse = (type, p, extra = {}) => send("Input.dispatchMouseEvent", { type, x: p.x, y: p.y, button: "left", ...extra });
  const dragEvent = (type, p) => send("Input.dispatchDragEvent", { type, x: p.x, y: p.y, data: intercepted });
  // grab presses the mouse on a card and moves it: it tells whether Chrome started a drag.
  const grab = async title => {
    const r = await rect(card(title));
    const p = { x: r.left + 20, y: r.top + 10 };
    intercepted = null;
    await mouse("mouseMoved", p, { button: "none" });
    await mouse("mousePressed", p, { buttons: 1, clickCount: 1 });
    await mouse("mouseMoved", { x: p.x + 8, y: p.y + 8 }, { buttons: 1 });
    await mouse("mouseMoved", { x: p.x + 16, y: p.y + 16 }, { buttons: 1 });
    for (let i = 0; i < 10 && !intercepted; i++) await sleep(100);
    if (!intercepted) { await mouse("mouseReleased", { x: p.x + 16, y: p.y + 16 }); return false; }
    await sleep(50);
    return true;
  };
  const over = async p => {
    await dragEvent("dragEnter", p);
    await dragEvent("dragOver", p);
    await dragEvent("dragOver", p);
    await sleep(50);
  };
  const release = async p => {
    await dragEvent("drop", p);
    await mouse("mouseReleased", p);
    await sleep(100);
  };
  // The target is located once the drag has started: clearing an old error message moves the board up.
  const drag = async (title, to) => {
    if (!(await grab(title))) throw new Error("pas de glissement pour " + title);
    await sleep(100);
    const p = await to();
    await over(p);
    await release(p);
  };
  const marks = () => js("[...document.querySelectorAll('.drop-before, .drop-after')].map(c => c.querySelector('.t').lastChild.textContent.trim() + ':' + (c.classList.contains('drop-before') ? 'before' : 'after')).join(' ')");
  const saved = (step, want) => until(`colonne ${step} enregistrée : ${want}`, async () => ((await drive("")).columns[step] || []).join(" ") === want, 8000)
    .then(() => true, () => false);
  const moves = async () => (await drive("")).moves;

  await goto("/projets/1");
  await js("window.__marque = 1");

  // Order: move a card up, then to the bottom, and reload.
  check("la carte glissable a un curseur « main »", (await js(`getComputedStyle(${card("Alpha")}).cursor`)) === "grab");
  await grab("Charlie");
  await over(await top("Alpha"));
  check("pendant le glissement, une ligne montre la place", (await marks()) === "Alpha:before", await marks());
  const line = await js(`(s => s.content + ' ' + s.height)(getComputedStyle(${card("Alpha")}, '::before'))`);
  check("la ligne d'insertion est dessinée", line === '"" 3px', line);
  check("pendant le glissement, la carte d'origine est estompée", (await js(`getComputedStyle(${card("Charlie")}).opacity`)) === "0.4");
  await shot("1-glissement");
  await release(await top("Alpha"));
  check("au dépôt, la carte est à sa nouvelle place", (await column("backlog")) === "Charlie Alpha Bravo Delta", await column("backlog"));
  check("l'ordre est enregistré", await saved("backlog", "Charlie Alpha Bravo Delta"));
  check("aucune marque ne reste", (await marks()) === "" && (await js("document.querySelectorAll('.dragging').length")) === 0);
  check("la page n'a pas été rechargée", (await js("window.__marque")) === 1);
  await sleep(500);

  await grab("Charlie");
  await over(await foot("backlog"));
  check("sous la dernière carte, la ligne est en bas", (await marks()) === "Delta:after", await marks());
  await release(await foot("backlog"));
  check("la carte descend en bas", (await column("backlog")) === "Alpha Bravo Delta Charlie", await column("backlog"));
  check("le bas est enregistré", await saved("backlog", "Alpha Bravo Delta Charlie"));
  await sleep(500);
  await drag("Delta", () => low("Alpha"));
  check("la moitié basse d'une carte dépose après elle", await saved("backlog", "Alpha Delta Bravo Charlie"), await column("backlog"));
  await goto("/projets/1");
  check("après rechargement, le même ordre", (await column("backlog")) === "Alpha Delta Bravo Charlie", await column("backlog"));

  // Refusals: same place, another column, outside the board, done column.
  let before = await moves();
  await grab("Delta");
  await over(await low("Alpha"));
  check("pas de ligne si rien ne changerait", (await marks()) === "", await marks());
  await release(await low("Alpha"));
  await grab("Delta");
  await over(await top("Echo"));
  check("pas de ligne sur une autre colonne", (await marks()) === "", await marks());
  await release(await top("Echo"));
  await grab("Delta");
  await over({ x: 600, y: 20 });
  check("pas de ligne hors du tableau", (await marks()) === "", await marks());
  await release({ x: 600, y: 20 });
  check("dépôt refusé : rien ne bouge", (await column("backlog")) === "Alpha Delta Bravo Charlie" && (await column("specification")) === "Echo" && (await moves()) === before);
  check("la carte n'est plus estompée", (await js("document.querySelectorAll('.dragging').length")) === 0);
  check("une carte de « Terminé » ne se glisse pas", !(await grab("Fini1")) && (await moves()) === before);
  await goto("/projets/1");
  check("elle garde le curseur habituel", (await js(`getComputedStyle(${card("Fini1")}).cursor`)) !== "grab");
  await goto("/projets/1");

  // Proposals.
  await drag("Idee3", () => top("Idee1"));
  check("les propositions se réordonnent", await saved("propositions", "Idee3 Idee1 Idee2"), await column("propositions"));
  await sleep(500);
  const draggable = title => js(`(${card(title)}).draggable`);
  await js(`(${card("Idee1")}).querySelector('summary').click(); 1`);
  await sleep(100);
  check("« Rejeter… » ouvert : la carte n'est plus glissable", !(await draggable("Idee1")) && (await draggable("Idee2")));
  await js(`(${card("Idee1")}).querySelector('summary').click(); 1`);
  await sleep(100);
  check("« Rejeter… » refermé : la carte se glisse de nouveau", await draggable("Idee1"));
  await js(`(${card("Idee1")}).querySelector('.card-actions > form button').click(); 1`);
  await until("proposition validée", async () => (await drive("")).columns.backlog.includes("Idee1") && (await loaded("/projets/1")));
  check("« Valider » marche comme avant", (await column("backlog")).endsWith("Idee1"), await column("backlog"));
  await js(`const c = ${card("Idee2")}; c.querySelector('summary').click(); c.querySelector('textarea').value = 'non'; c.querySelector('button.reject').click(); 1`);
  await until("proposition rejetée", async () => !(await drive("")).columns.propositions.includes("Idee2") && (await loaded("/projets/1")));
  check("« Rejeter… » marche comme avant", (await column("propositions")) === "Idee3", await column("propositions"));

  // Simple click.
  const r = await rect(card("Bravo"));
  const p = { x: r.left + 20, y: r.top + 10 };
  await mouse("mousePressed", p, { buttons: 1, clickCount: 1 });
  await mouse("mouseReleased", p, { clickCount: 1 });
  await until("fiche ouverte", () => loaded("/tickets/2"), 8000).catch(() => {});
  check("un clic simple ouvre la fiche", await loaded("/tickets/2"));
  await goto("/projets/1");

  // Live update: it does not interrupt a drag.
  await js("window.__marque = 1");
  await grab("Bravo");
  await over(await top("Alpha"));
  await drive("do=add&title=Direct1");
  await sleep(5000);
  check("la mise à jour n'interrompt pas le glissement", (await js(`(${card("Bravo")}).classList.contains('dragging')`)) && !(await column("backlog")).includes("Direct1"), await column("backlog"));
  await release(await top("Alpha"));
  await until("contenu à jour après le dépôt", async () => (await column("backlog")).includes("Direct1"), 10000).catch(() => {});
  check("après le dépôt, la page suit de nouveau", (await column("backlog")) === "Bravo Alpha Delta Charlie Idee1 Direct1", await column("backlog"));

  // A slow read started before the drop does not bring the old order back.
  await drive("do=hold");
  await drive("do=add&title=Direct2");
  await until("lecture retenue", async () => (await drive("")).held > 0);
  await drag("Charlie", () => top("Bravo"));
  const want = "Charlie Bravo Alpha Delta Idee1 Direct1";
  await saved("backlog", want + " Direct2");
  await js(`window.__vus = []; new MutationObserver(() => window.__vus.push([...document.querySelectorAll('.col[data-step="backlog"] .card .t')].map(t => t.lastChild.textContent.trim()).join(' '))).observe(document.querySelector('main'), { childList: true, subtree: true }); 1`);
  await drive("do=release");
  await until("contenu à jour", async () => (await column("backlog")).includes("Direct2"), 10000).catch(() => {});
  const seen = await js("window.__vus");
  check("une lecture commencée avant le dépôt ne remet pas l'ancien ordre", seen.length > 0 && seen.every(v => v.startsWith("Charlie Bravo")), JSON.stringify(seen));

  // Forced failure.
  const message = "Le nouvel ordre n'a pas été enregistré. La carte est revenue à sa place.";
  const shown = () => js("(document.querySelector('#ordre-erreur .msg.error') || {}).textContent || ''");
  const order = await column("backlog");
  await drive("do=fail");
  await drag("Delta", () => top("Charlie"));
  await until("message d'échec", async () => (await shown()) !== "", 8000).catch(() => {});
  check("échec : la carte revient à sa place", (await column("backlog")) === order, await column("backlog"));
  check("échec : un message en français", (await shown()) === message, await shown());
  await shot("2-echec");
  await drive("do=add&title=Direct3");
  await until("contenu à jour", async () => (await column("backlog")).includes("Direct3"), 10000).catch(() => {});
  check("le message reste après une mise à jour en direct", (await shown()) === message && (await column("backlog")) === order + " Direct3");
  await drag("Delta", () => top("Charlie"));
  check("le glissement suivant efface le message et marche", (await shown()) === "" && (await column("backlog")).startsWith("Delta Charlie"), await column("backlog"));
  check("il est enregistré", await saved("backlog", "Delta Charlie Bravo Alpha Idee1 Direct1 Direct2 Direct3"));
}

try {
  await run();
} catch (err) {
  failed++;
  console.log("ÉCHEC " + err.message);
}
await stop();
process.exit(failed ? 1 : 0);
