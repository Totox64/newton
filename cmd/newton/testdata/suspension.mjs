// Real-Chrome trial of the suspended launches banner. No dependency (Node 22 or later).
// Run by TestSuspensionInBrowser, which drives a fake pilot.
//   node suspension.mjs <Newton address> <drive address> <Chrome executable> <kanban path> <sheet path>
// With NEWTON_CAPTURES=<directory>, screenshots of the board and the settings are saved there.
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, board, sheet] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const drive = async path => { const r = await fetch(control + path, { method: "POST" }); if (!r.ok) throw new Error(path + " " + r.status); };

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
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
  await send("Page.navigate", { url });
  // js évalue une expression dans la page ; undefined si la page est en train de se recharger.
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    return r.result?.result?.value;
  };
  const waitFor = (what, expr) => until(what, () => js(expr));
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await waitFor("chargement de " + path, `document.readyState === 'complete' && location.pathname + location.search === '${path}'`);
  };
  const width = w => send("Emulation.setDeviceMetricsOverride", { width: w, height: 800, deviceScaleFactor: 1, mobile: false });
  const capture = async name => {
    if (!process.env.NEWTON_CAPTURES) return;
    const r = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(process.env.NEWTON_CAPTURES, name), Buffer.from(r.result.data, "base64"));
  };
  return { js, waitFor, goto, width, capture };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
const state = waiting => drive("/etat?attente=" + encodeURIComponent(waiting));
const banner = "(document.querySelector('header.bar .susp p')?.textContent ?? '')";
const all = "2 agents en cours, 1 commande en attente, 1 intégration en cours.";

try {
  await state("");
  const page = await open(base + board);
  await page.width(1280);
  await page.goto(board);

  // Appears, changes and goes away without reloading, even while a ticket is being typed.
  await page.js("window.temoin = 1; document.getElementById('nouveau-ticket-ouvrir').click(); document.querySelector('#nouveau-ticket input[name=title]').value = 'en cours'");
  check("aucun bandeau hors suspension", (await page.js(banner)) === "");
  await state("2 agents en cours.");
  await page.waitFor("bandeau", `${banner}.includes('2 agents en cours.')`);
  check("le bandeau apparaît", true);
  await state("1 agent en cours.");
  await page.waitFor("compteur", `${banner}.includes('1 agent en cours.')`);
  check("le bandeau suit ce qui est attendu", true);
  await state("");
  await page.waitFor("disparition", "!document.querySelector('.susp')");
  check("le bandeau disparaît", true);
  check("sans rechargement, saisie gardée", (await page.js("window.temoin === 1 && document.querySelector('#nouveau-ticket input[name=title]').value")) === "en cours");
  await page.js("document.getElementById('nouveau-ticket').close()");

  await state(all);
  for (const [w, size] of [[1280, "large"], [400, "etroit"]]) {
    await page.width(w);
    for (const [name, path] of [["kanban", board], ["reglages", "/reglages"]]) {
      await page.goto(path);
      if (name === "reglages") await page.js("document.getElementById('version').scrollIntoView(); 1");
      const [content, visible, left, right] = await page.js(`(() => { const r = document.querySelector('.susp button').getBoundingClientRect();
        return [document.documentElement.scrollWidth, document.documentElement.clientWidth, r.left, r.right]; })()`);
      check(`${name} ${size} : pas de défilement horizontal`, content <= visible, `${content} / ${visible}`);
      check(`${name} ${size} : bouton visible`, right > left && left >= 0 && right <= visible, `${left} à ${right}`);
      const [from, to, bar] = await page.js(`(() => { const r = document.querySelector('.susp').getBoundingClientRect();
        return [r.left, r.right, document.querySelector('header.bar').getBoundingClientRect().width]; })()`);
      check(`${name} ${size} : bandeau sur toute la largeur`, Math.abs(from) < 1 && Math.abs(to - bar) < 1, `${from} à ${to} sur ${bar}`);
      await page.capture(`suspension-${name}-${size}.png`);
    }
  }

  // The button brings the user back to the same tab of the sheet.
  await page.width(1280);
  await page.goto(sheet);
  await page.js("window.temoin = 2; document.querySelector('.susp button').click()");
  await page.waitFor("retour sur la fiche", `document.readyState === 'complete' && window.temoin === undefined && location.pathname + location.search === '${sheet}'`);
  check("retour au même onglet, sans bandeau", (await page.js("!document.querySelector('.susp')")) === true);
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
