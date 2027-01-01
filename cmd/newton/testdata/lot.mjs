// The creation of several tickets in one go from a sheet, tried in a real Chrome driven by its debugging protocol. No
// dependency (Node 22 or later). Started by TestBatchInBrowser, which serves Newton.
//   node lot.mjs <Newton URL> <Chrome executable> <screenshot directory or ""> <control URL>
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, chrome, shots, control] = process.argv.slice(2);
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
  const loaded = (what, expr) => until(what, () => js(`document.readyState === 'complete' && !!(${expr})`));
  const key = async (name, code, windowsVirtualKeyCode, text) => {
    await send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", key: name, code, windowsVirtualKeyCode, text });
    await send("Input.dispatchKeyEvent", { type: "keyUp", key: name, code, windowsVirtualKeyCode });
  };
  const tab = () => key("Tab", "Tab", 9);
  const space = () => key(" ", "Space", 32, " ");
  const state = () => js(`(() => { const all = document.getElementById('defauts-tout'), b = document.getElementById('defauts-creer');
    return { checked: [...document.querySelectorAll('input[name=defaut]:checked')].map(i => Number(i.value)),
      boxes: document.querySelectorAll('input[name=defaut]').length, all: all && all.checked, some: all && all.indeterminate,
      count: document.querySelector('.send .count')?.textContent, button: b?.textContent, disabled: b?.disabled }; })()`);
  const is = async (name, want) => {
    const got = await state();
    check(name, Object.entries(want).every(([k, v]) => q(got[k]) === q(v)), q(got));
  };
  const partText = () => js(`document.querySelector('.part').textContent`);
  const accessibleName = async sel => {
    const o = await send("Runtime.evaluate", { expression: `document.querySelector(${q(sel)})` });
    const tree = await send("Accessibility.getPartialAXTree", { objectId: o.result.result.objectId, fetchRelatives: false });
    return tree.result.nodes[0].name?.value;
  };
  const resultVisible = () => js(`(() => { const r = document.querySelector('.found .result');
    if (!r) return null;
    return { top: r.getBoundingClientRect().top, bar: document.querySelector('header.bar').getBoundingClientRect().bottom, height: innerHeight,
      ok: [...r.querySelectorAll('.ok li')].map(li => li.textContent), warn: [...r.querySelectorAll('.warn li')].map(li => li.textContent) }; })()`);
  const layout = async name => {
    for (const scheme of ["light", "dark"]) {
      await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: scheme }] });
      for (const width of [1280, 390]) {
        await page.size({ width, height: 900 });
        await sleep(100);
        const m = await js(`(() => {
          const block = document.querySelector('.found').getBoundingClientRect();
          const out = [...document.querySelectorAll('.found h2, .found .hint, .found li, .found .do, .found button, .found .send, .found .send label, .found .result .msg')]
            .filter(e => e.getClientRects().length && e.checkVisibility())
            .filter(e => { const r = e.getBoundingClientRect(); return r.left < block.left - 1 || r.right > block.right + 1 || e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).display !== 'inline'; })
            .map(e => e.tagName + ' ' + e.textContent.trim().slice(0, 40));
          const send = document.querySelector('.found .send');
          return { out, scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            send: send ? send.getBoundingClientRect().height : 0, dark: matchMedia('(prefers-color-scheme: dark)').matches };
        })()`);
        check(`${name}, ${width} px, ${scheme} : rien ne déborde`, m.scroll <= 0 && m.out.length === 0 && m.dark === (scheme === "dark"), q(m));
        check(`${name}, ${width} px, ${scheme} : barre d'envoi sur une ligne`, m.send < 70, q(m.send));
        await js(`document.querySelector('.found').scrollIntoView(); window.scrollBy(0, -(document.querySelector('header.bar').offsetHeight + 8)); 1`);
        await page.shot(`lot-${name}-${width}-${scheme}`);
      }
    }
    await send("Emulation.setEmulatedMedia", { features: [] });
    await page.size({ width: 1280, height: 900 });
  };

  await send("Accessibility.enable");
  await page.size({ width: 1280, height: 900 });
  await page.open("/tickets/1?partie=developpement");
  const before = await tickets();

  await is("départ : rien de choisi, envoi inactif",
    { boxes: 4, checked: [], all: false, some: false, count: "Aucun défaut choisi", button: "Créer les tickets", disabled: true });
  await click("#defaut-1-choisir");
  await is("un choisi", { checked: [1], some: true, all: false, count: "1 choisi sur 4", button: "Créer 1 ticket", disabled: false });
  await click("label[for=defaut-3-choisir]");
  await is("deux choisis, par le titre aussi", { checked: [1, 3], count: "2 choisis sur 4", button: "Créer 2 tickets" });
  await layout("deux");
  // « Traiter ici » to be confirmed, unfolded in the middle of a choice.
  await click("#defaut-2-ici summary");
  check("confirmation dépliée", await js(`document.querySelector('#defaut-2-ici button').checkVisibility()`));
  await is("confirmation dépliée : les choix restent", { checked: [1, 3], button: "Créer 2 tickets" });
  await layout("confirmation");
  await click("#defaut-2-ici summary");
  await click("#defauts-tout");
  await is("Tout choisir", { checked: [1, 2, 3, 4], all: true, some: false, count: "4 choisis sur 4", button: "Créer 4 tickets" });
  await click("#defauts-tout");
  await is("second clic : tout est retiré", { checked: [], all: false, button: "Créer les tickets", disabled: true });

  // The choices survive a change made elsewhere: the content waits for them.
  await click("#defaut-2-choisir");
  await drive("rewrite&text=" + encodeURIComponent("Partie réécrite"));
  await sleep(4500);
  await is("mise à jour en direct : le choix reste", { checked: [2], button: "Créer 1 ticket" });
  await click("#defaut-2-choisir");
  await js(`document.activeElement.blur(); 1`); // a focused box holds the content back, like any field
  check("plus rien de choisi : le contenu se met à jour",
    await until("mise à jour en direct", async () => (await partText()).includes("Partie réécrite"), 8000).then(() => true, () => false));

  // Keyboard: each box, then the row which sends; each box is named by its defect.
  await page.open("/tickets/1?partie=developpement");
  await js(`document.querySelector('details.request summary').focus(); 1`);
  const reached = [];
  for (let i = 0; i < 40 && reached.at(-1) !== "defauts-creer"; i++) {
    await tab();
    const id = await js(`document.activeElement.id`);
    if (/choisir$|^defauts-/.test(id)) {
      reached.push(id);
      if (id === "defaut-1-choisir" || id === "defaut-4-choisir") await space();
    }
    // The button is reached only once a defect is chosen.
  }
  check("clavier : les cases, « Tout choisir » puis l'envoi", q(reached) === q(["defaut-1-choisir", "defaut-2-choisir", "defaut-3-choisir", "defaut-4-choisir", "defauts-tout", "defauts-creer"]), q(reached));
  await is("clavier : Espace choisit", { checked: [1, 4], button: "Créer 2 tickets" });
  const named = await accessibleName("#defaut-1-choisir");
  check("nom accessible d'une case : le titre du défaut", named === "Journal : la durée d'une exécution coupée reste vide", q(named));
  check("nom accessible de « Tout choisir »", (await accessibleName("#defauts-tout")) === "Tout choisir");

  // The send row stays at the bottom of a short window while the list is on screen.
  await page.size({ width: 1280, height: 500 });
  await page.open("/tickets/1?partie=developpement");
  await js(`document.querySelector('.found').scrollIntoView(); 1`);
  const stuck = await js(`(() => { const r = document.querySelector('.found .send').getBoundingClientRect(); return { bottom: r.bottom, top: r.top, height: innerHeight }; })()`);
  check("barre d'envoi collée au bas de la fenêtre", Math.abs(stuck.bottom - stuck.height) < 2, q(stuck));

  // A defect is set aside elsewhere between the choice and the sending.
  await page.size({ width: 1280, height: 700 });
  await page.open("/tickets/1?partie=developpement");
  await click("#defauts-tout");
  await drive("dismiss");
  await click("#defauts-creer");
  await loaded("le résultat", `location.hash === '#defauts' && document.querySelector('.found .result')`);
  await sleep(200);
  let r = await resultVisible();
  check("résultat : visible sous la barre du haut", r.top >= r.bar - 1 && r.top < r.height, q(r));
  check("résultat : trois créés, un écarté nommé", r.ok.length === 3 && r.warn.length === 1 && r.warn[0].includes("sort de son cadre") && r.warn[0].includes("écarté entre-temps"), q(r));
  check("trois tickets de plus", (await tickets()) === before + 3);
  await layout("partiel");
  await drive("rewrite&text=" + encodeURIComponent("Encore un autre texte"));
  await until("mise à jour en direct", async () => (await partText()).includes("Encore un autre texte"), 8000);
  r = await resultVisible();
  check("le résultat survit à la mise à jour en direct", !!r && r.ok.length === 3, q(r));

  await click('.tabs a[href$="partie=spec"]');
  await loaded("l'autre onglet", `location.search === '?partie=spec' && document.querySelector('.found')`);
  check("changement d'onglet : plus de résultat", !(await resultVisible()));

  // Back, then the same batch again.
  await page.open("/tickets/1?partie=developpement");
  check("plus rien à décider : ni case ni envoi", (await state()).boxes === 0 && !(await js(`!!document.getElementById('defauts-lot')`)));

  // The window of one defect, then back after a batch and the same batch again.
  await drive("more");
  await page.open("/tickets/1?partie=developpement");
  const title = await js(`document.querySelector('.found button[data-send]').dataset.title`);
  await click(".found button[data-send]");
  check("« Créer un ticket » : fenêtre préremplie", await js(`!!document.querySelector('dialog#nouveau-ticket[open]') &&
    document.querySelector('#nouveau-ticket [name=title]').value === ${q(title)}`));
  await click("#nouveau-ticket .actions [data-modal-close]");
  const count = await tickets();
  await click("#defauts-tout");
  await click("#defauts-creer");
  await loaded("le lot de deux", `location.search.includes('lot=') && document.querySelector('.found .result')`);
  check("deux tickets de plus", (await tickets()) === count + 2);
  await js("history.back(); 1");
  await loaded("le retour arrière", `!location.search.includes('lot=') && document.querySelector('.found')`);
  await sleep(300);
  const back = await state();
  let how = "page relue sans les cases";
  if (back.boxes) {
    const want = back.checked.length ? `Créer ${back.checked.length} tickets` : "Créer les tickets";
    check("retour arrière : le compte suit les cases rendues", back.button === want && back.disabled === !back.checked.length, q(back));
    if (!back.checked.length) await click("#defauts-tout");
    await click("#defauts-creer");
    how = "formulaire renvoyé";
  } else {
    // The browser read the sheet again: the same batch is sent as a resubmission would.
    await js(`(() => { const f = document.createElement('form'); f.method = 'post'; f.action = '/tickets/1/defauts/tickets';
      for (const id of [6, 7]) { const i = document.createElement('input'); i.name = 'defaut'; i.value = id; f.append(i); }
      document.body.append(f); f.submit(); return 1; })()`);
  }
  await loaded("le second envoi", `location.search.includes('lot=') && document.querySelector('.found .result .warn')`);
  r = await resultVisible();
  check("second envoi : aucun doublon, « a déjà un ticket » (" + how + ")",
    (await tickets()) === count + 2 && r.ok.length === 0 && r.warn.length === 2 && r.warn.every(w => w.includes("a déjà un ticket")), q(r));
  await layout("aucun");
}
try {
  await main(await start());
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
