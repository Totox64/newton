// Trial in a real Chrome of what a sheet shows: the live update moves neither the displayed part nor the request.
// Aucune dépendance (Node 22 ou plus). Run by TestSheetOpeningInBrowser, which serves the pages.
//   node ouverture.mjs <Chrome> <base address> <developed ticket> <Backlog ticket> <ticket with nothing written>
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, base, dev, backlog, empty] = process.argv.slice(2);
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
  const until = async expr => {
    for (const end = Date.now() + 20000; Date.now() < end; await sleep(100)) if (await page.js(expr)) return true;
    return false;
  };
  const change = url => page.js(`fetch(${JSON.stringify(url)}).then(r => r.status)`);
  const shown = () => page.js(`document.querySelector('.tabs .tab.on').firstChild.textContent`);
  const step = () => page.js(`document.querySelector('.tabs .tab.step')?.firstChild.textContent`);
  const line = () => page.js(`document.querySelector('.step-line')?.textContent.trim() ?? ''`);

  await page.goto(`${base}/tickets/${dev}`);
  check("ouverture sur Architecture", (await shown()) === "Architecture");
  check("ligne du Développeur", (await line()).includes("Le Développeur travaille"));
  await change(`/test/ecrire?ticket=${dev}`);
  check("Développement devient un lien écrit", await until(`!!document.querySelector('.tabs a.tab.done.step')`));
  check("la partie affichée ne change pas quand la partie en cours est écrite", (await shown()) === "Architecture");
  check("la ligne d'état disparaît", (await line()) === "");
  await change(`/test/revue?ticket=${dev}`);
  check("la ligne suit le changement d'étape", await until(`document.querySelector('.step-line')?.textContent.includes('Revue')`), await line());
  check("le repère suit", (await step()) === "Revue");
  check("la partie affichée ne change pas quand l'étape change", (await shown()) === "Architecture");

  await page.js(`document.querySelector('.tabs a[href$="partie=spec"]').click(); 1`);
  check("onglet choisi au clic", await until(`location.search === '?partie=spec' && document.readyState === 'complete'`));
  // Toggling the pause shows or removes the pause box: the sign that the update has reached the page.
  const update = async id => {
    const paused = () => page.js(`!!document.getElementById('pause')`);
    const before = await paused();
    await change(`/test/pause?ticket=${id}`);
    check("mise à jour reçue", await until(`!!document.getElementById('pause') !== ${before}`));
  };
  await update(dev);
  check("l'onglet choisi reste affiché", (await shown()) === "Spec");

  const requestOpen = () => page.js(`document.querySelector('details.request').open`);
  const click = () => page.js(`document.querySelector('details.request > summary').click(); 1`);
  for (const [name, id] of [["au Backlog", backlog], ["sans partie écrite", empty]]) {
    await page.goto(`${base}/tickets/${id}`);
    check(`demande dépliée ${name}`, (await requestOpen()) === true);
    await update(id);
    check(`demande dépliée ${name} : le reste`, (await requestOpen()) === true);
    await click();
    await update(id);
    check(`demande repliée ${name} : le reste`, (await requestOpen()) === false);
  }
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
