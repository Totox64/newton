// The mockups read inside a ticket, in a real Chrome: displayed in their frame, running their scripts but unable to act on
// Newton, kept by the live update and not wider than a narrow screen. No dependency (Node 22 or later). Run by TestMockupsInBrowser, which serves Newton.
//   node maquette.mjs <Newton URL> <driver URL> <Chrome> <ticket> [screenshots dir]
// Exit code: 0 all good, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, ticket, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "--disable-features=IsolateSandboxedIframes", "about:blank"], { stdio: "ignore" });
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
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.pathname + location.search === '${path}'`));
  };
  const view = (width, height = 800) => send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", {});
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  // Evaluates in the document of the frame that shows the named file; null while it is not there. The protocol runs
  // this in a world of its own, apart from the scripts of the document.
  const inFrame = async (file, expr) => {
    const tree = (await send("Page.getFrameTree")).result.frameTree;
    const child = (tree.childFrames || []).find(c => c.frame.url.includes("/pieces/" + file + "?"));
    if (!child) return null;
    const world = await send("Page.createIsolatedWorld", { frameId: child.frame.id });
    if (!world.result) return null;
    const r = await send("Runtime.evaluate", { expression: expr, contextId: world.result.executionContextId, returnByValue: true });
    return r.result?.result?.value ?? null;
  };
  return { js, goto, view, shot, inFrame };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
// Changes the ticket behind the page's back and returns the number of the change, written in the text of the design.
const change = async (path = "change") => (await fetch(control + "/" + path)).text();

const FILE = "maquette.html";
const FRAME = `document.querySelector('iframe[title="Maquette maquette.html"]')`;
const TEXT = `document.getElementById('v') && document.getElementById('v').textContent`;

// The setting the mockup tries to change, and the status of every attempt received by Newton.
const setting = async () => (await fetch(control + "/reglage")).json();
let seen = 0; // attempts already checked
const TRIES = `document.body && document.body.getAttribute('data-tries')`;
// Waits for the attempts of the mockup, then checks that it ran and got nothing.
async function isolated(screen, read, parent, before) {
  await until(screen + " : tentatives du script", async () => !!(await read(TRIES)), 8000);
  check(`${screen} : le script de la maquette s'exécute`, (await read(`document.body.getAttribute('data-ran')`)) === "1");
  const tries = JSON.parse(await read(TRIES));
  check(`${screen} : la page de Newton qui l'entoure est illisible`, tries.parent === parent, tries.parent);
  check(`${screen} : une autre page de Newton est illisible`, tries.page === "TypeError", tries.page);
  const now = await setting();
  const posts = now.posts || [];
  check(`${screen} : l'action est reçue et refusée`, posts.length > seen && posts.every(s => s === 403), JSON.stringify(posts));
  seen = posts.length;
  check(`${screen} : le réglage est inchangé`, now.agents === before, `${before} puis ${now.agents}`);
}

let page;
try {
  page = await open();
  const before = (await setting()).agents;
  for (const [screen, path] of [["fiche", `/tickets/${ticket}?partie=design`], ["à traiter", `/a-traiter?ticket=${ticket}`]]) {
    await page.view(1200);
    await page.goto(path);
    if (screen === "à traiter") await page.js(`document.querySelector('[id^=lire-design-] summary').click()`);
    const first = await page.inFrame(FILE, TEXT);
    await until(screen + " : maquette affichée", async () => (await page.inFrame(FILE, TEXT))?.startsWith("version "));
    const height = await page.js(`${FRAME}.getBoundingClientRect().height`);
    check(`${screen} : la maquette est affichée dans son cadre`, height > 250, `hauteur ${height}, ${first}`);
    await isolated(screen, expr => page.inFrame(FILE, expr), "SecurityError", before);

    // What the user does: scrolls inside the mockup and resizes the frame (the resize handle sets an inline height).
    await page.js(`(() => { window.__frame = ${FRAME}; window.__frame.style.height = '333px'; })()`);
    await page.inFrame(FILE, `(document.body.setAttribute('data-kept', '1'), window.scrollTo(0, 700), true)`);
    await until(screen + " : défilement intérieur", async () => (await page.inFrame(FILE, `scrollY`)) === 700);
    const n = await change();
    await until(screen + " : texte à jour", () => page.js(`document.querySelector('main').textContent.includes('Design modifié ${n}.')`), 8000);
    await sleep(500);
    check(`${screen} : après une mise à jour, le même cadre est là`, await page.js(`window.__frame === ${FRAME} && window.__frame.isConnected`));
    const kept = await page.inFrame(FILE, `[scrollY, document.body.getAttribute('data-kept') === '1']`);
    check(`${screen} : la maquette n'est pas rechargée et garde son défilement`, JSON.stringify(kept) === "[700,true]", JSON.stringify(kept));
    const after = await page.js(`${FRAME}.getBoundingClientRect().height`);
    check(`${screen} : la hauteur choisie est gardée`, after === 333, String(after));
    check(`${screen} : une seule fois chaque cadre`, (await page.js(`document.querySelectorAll('iframe').length`)) === 2);

    for (const width of [1200, 390]) {
      await page.view(width);
      await sleep(200);
      const over = await page.js(`document.documentElement.scrollWidth - innerWidth`);
      check(`${screen}, ${width} px : la page ne déborde pas en largeur`, over <= 0, `dépassement ${over}`);
      await page.js(`${FRAME}.closest('figure').scrollIntoView()`);
      await page.shot(`${screen === "fiche" ? "fiche" : "a-traiter"}-${width}`);
    }
  }
  // The last screen is still open: the file is rewritten.
  await page.view(1200);
  await change("rewrite");
  await until("nouvelle version de la maquette", async () => (await page.inFrame(FILE, TEXT)) === "version 2", 8000);
  check("un fichier réécrit est rechargé dans son cadre", true);

  // Opened alone, as « Ouvrir dans sa propre page » does: there is no page around it.
  await page.goto(`/tickets/${ticket}/pieces/${FILE}`);
  await isolated("sa propre page", page.js, "aucun", before);

  // Witness: the same request sent from a page of Newton does change the setting.
  await page.goto("/reglages");
  await page.js(`fetch("/reglages/agents", {method: "POST", body: new URLSearchParams({agents: "7"})}).then(r => r.status)`);
  const witness = await setting();
  check("témoin : la même action depuis une page de Newton change le réglage",
    before !== 7 && witness.agents === 7, `${before} puis ${witness.agents}, ${JSON.stringify(witness.posts.slice(-1))}`);
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
