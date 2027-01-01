// The defects of « À traiter », decided before a validation, tried in a real Chrome driven by its debugging protocol.
// No dependency (Node 22 or later). Started by TestInboxFindingsInBrowser, which serves Newton.
//   node inbox_findings.mjs <Newton URL> <Chrome executable> <screenshot directory or ""> <control URL>
//     <ticket with a recette to validate> <next ticket> <its three defects>
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, chrome, shots, control, recette, spec, one, two, three] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(20)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "--password-store=basic", "about:blank"], { stdio: "ignore" });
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

async function start() {
  const portFile = join(profile, "DevToolsActivePort");
  for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100);
  if (!existsSync(portFile)) { console.log("Chrome n'a pas démarré"); await stop(); process.exit(77); }
  await sleep(200);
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
  const size = s => send("Emulation.setDeviceMetricsOverride", { ...s, deviceScaleFactor: 1, mobile: false });
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  // Loads an address; the page may rewrite it once there.
  const open = async path => {
    await send("Page.navigate", { url: "about:blank" });
    await until("page vide", () => js(`location.href === 'about:blank'`));
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.pathname === ${JSON.stringify(path.split("?")[0])}`));
  };
  const mouse = (x, y) => send("Input.dispatchMouseEvent", { type: "mouseMoved", x, y });
  return { send, js, size, open, shot, mouse };
}

const drive = query => fetch(`${control}/?do=${query}`);
const tickets = async () => (await drive("tickets")).json();

async function main(page) {
  const { js, send } = page;
  const q = JSON.stringify;
  const click = sel => js(`document.querySelector(${q(sel)}).click(); 1`);
  const set = (sel, value) => js(`document.querySelector(${q(sel)}).value = ${q(value)}; 1`);
  const loaded = (what, expr) => until(what, () => js(`document.readyState === 'complete' && !!(${expr})`));
  const escape = async () => {
    for (const type of ["keyDown", "keyUp"]) await send("Input.dispatchKeyEvent", { type, key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  };
  const isOpen = () => js(`!!document.querySelector('dialog#nouveau-ticket[open]')`);
  const item = `/a-traiter?ticket=${recette}`;
  // Where the page is, and where its decision block stands under the top bar.
  const where = () => js(`(() => { const d = document.getElementById('decision');
    return { path: location.pathname + location.search, hash: location.hash, y: scrollY, height: innerHeight,
      top: d ? d.getBoundingClientRect().top : null, bar: document.querySelector('header.bar').getBoundingClientRect().bottom,
      title: document.querySelector('.inbox-detail h1').textContent }; })()`);
  const atDecision = async name => {
    await sleep(200);
    const p = await where();
    check(name + " : même élément, à hauteur de la décision",
      p.path === item && p.hash === "#decision" && p.y > 0 && p.top >= p.bar - 1 && p.top < p.height, JSON.stringify(p));
  };

  for (const width of [1000, 390]) {
    await page.size({ width, height: 800 });
    await page.open(item);
    // Measured with a confirmation open: nothing of it overflows either.
    await js(`document.querySelector('#defaut-${one}-ici').open = true; 1`);
    const m = await js(`(() => { const block = document.querySelector('.found').getBoundingClientRect();
      const out = [...document.querySelectorAll('.found h2, .found .hint, .found li, .found .do, .found .prose, .found summary, .found .confirm, .found button')]
        .filter(e => e.checkVisibility())
        .filter(e => { const r = e.getBoundingClientRect(); return r.left < block.left - 1 || r.right > block.right + 1; })
        .map(e => e.tagName + ' ' + e.textContent.trim().slice(0, 40));
      const below = [...document.querySelectorAll('.found li')].every(li => li.children[1].getBoundingClientRect().top >= li.children[0].getBoundingClientRect().bottom - 1);
      return { out, below, scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth }; })()`);
    check(`${width} px : rien ne déborde, les actions sous la description`, m.scroll <= 0 && m.out.length === 0 && m.below, JSON.stringify(m));
    await js(`document.getElementById('decision').scrollIntoView(); 1`);
    await page.shot("a-traiter-defauts-" + width);
  }

  await page.size({ width: 1000, height: 600 });
  await page.open(item);
  await click(`#defaut-${one} form[action*="/ecarter"] button`);
  await loaded("le défaut écarté", `!document.getElementById('defaut-${one}') && document.getElementById('defaut-${two}')`);
  await atDecision("Écarter");
  await page.shot("a-traiter-apres-ecarter");

  // The window opens filled without leaving the page, and comes back in the inbox when refused.
  const before = await tickets();
  const carried = await js(`({ ...document.getElementById('defaut-${two}-creer').dataset })`);
  const fields = () => js(`(() => { const d = document.getElementById('nouveau-ticket'), f = n => d.querySelector('[name=' + n + ']');
    return { kind: f('kind').value, title: f('title').value, description: f('description').value.replace(/\\r/g, ''),
      part: d.querySelector('[data-defect-part]').textContent, path: location.pathname + location.search }; })()`);
  await click(`#defaut-${two}-creer`);
  let f = await fields();
  check("fenêtre remplie sans quitter la page", (await isOpen()) && f.path === item && f.kind === "bug" &&
    f.title === carried.title && f.description === carried.description && f.part === "Développement", JSON.stringify(f));
  await set("#nouveau-ticket [name=title]", "   ");
  await set("#nouveau-ticket [name=description]", "Ma saisie");
  await click("#nouveau-ticket [type=submit]");
  await loaded("le refus", `document.querySelector('dialog[open] .msg.error') && document.querySelector('.inbox')`);
  f = await fields();
  check("refus : fenêtre rouverte dans « À traiter » avec la saisie", f.description === "Ma saisie" && f.title === "" &&
    (await js(`document.body.dataset.ecran === 'a_traiter'`)), JSON.stringify(f));
  await page.shot("a-traiter-refus");
  await escape();
  await until("fermeture", async () => !(await isOpen()));
  check("refus abandonné : focus rendu au bouton du défaut",
    await until("focus", () => js(`document.activeElement.id === 'defaut-${two}-creer'`), 3000).then(() => true, () => false));

  // The ticket leaves while the window is open: closing it reads the page again, on another item.
  await page.open(item);
  await click(`#defaut-${two}-creer`);
  await set("#nouveau-ticket [name=title]", "   ");
  await drive("leave");
  await click("#nouveau-ticket [type=submit]");
  await loaded("le refus d'un ticket parti", `document.querySelector('dialog[open][data-relire] .msg.error')`);
  await escape();
  await loaded("la page relue", `location.pathname === '/a-traiter' && !document.getElementById('nouveau-ticket') && document.querySelector('.inbox-detail h1')`);
  check("ticket parti : la fenêtre ne sert pas à l'élément suivant", (await where()).path === `/a-traiter?ticket=${spec}`, JSON.stringify(await where()));
  await drive("back");
  check("aucun ticket créé par les refus", (await tickets()) === before);

  await page.open(item);
  await click(`#defaut-${two}-creer`);
  await set("#nouveau-ticket [name=title]", "Ticket créé depuis « À traiter »");
  await click("#nouveau-ticket [type=submit]");
  await loaded("le retour après création", `location.hash === '#decision' && !document.getElementById('defaut-${two}') && document.getElementById('defaut-${three}')`);
  await atDecision("Créer le ticket");
  check("un ticket de plus", (await tickets()) === before + 1);

  // A page which offered a single click, the ticket being paused, sent once it has started again.
  await drive("pause");
  await page.open(item);
  // Held, so that the live update does not refresh the page between the change and the click.
  await js(`document.querySelector('main').setAttribute('data-keep', ''); 1`);
  await drive("resume");
  await click(`#defaut-${three} form[action*="/ici"] button`);
  await loaded("la page périmée", `document.querySelector('details[data-unconfirmed]')`);
  await sleep(200);
  const stale = await js(`(() => { const d = document.querySelector('#defaut-${three}-ici'), r = d.closest('li').getBoundingClientRect(),
    msg = d.querySelector('.msg.warn');
    return { inbox: document.body.dataset.ecran === 'a_traiter', open: d.open, message: !!msg && msg.checkVisibility(),
      focus: document.activeElement === d.querySelector('summary'), top: r.top,
      bar: document.querySelector('header.bar').getBoundingClientRect().bottom, height: innerHeight }; })()`);
  check("page périmée : « À traiter », confirmation ouverte à hauteur du défaut",
    stale.inbox && stale.open && stale.message && stale.focus && stale.top >= stale.bar - 1 && stale.top < stale.height, JSON.stringify(stale));
  await page.shot("a-traiter-page-perimee");

  // Sent back to the Developer, once confirmed: the top of the next item.
  await page.open(item);
  await click(`#defaut-${three}-ici > summary`);
  check("Traiter ici : la confirmation s'ouvre sans rien envoyer",
    await js(`document.querySelector('#defaut-${three}-ici button').checkVisibility() && location.pathname === '/a-traiter'`));
  await page.shot("a-traiter-confirmation");
  await click(`#defaut-${three}-ici button`);
  await loaded("l'élément suivant", `location.search === '' && document.querySelector('.inbox-detail h1')`);
  await sleep(200);
  const p = await where();
  check("Traiter ici avec renvoi : haut de page sur l'élément suivant",
    p.path === "/a-traiter" && p.hash === "" && p.y === 0 && p.title.includes("Le ticket suivant"), JSON.stringify(p));
  await page.shot("a-traiter-renvoi");
}

try {
  await main(await start());
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
