// Checks the header of a ticket sheet in a real Chrome, for titles of many lengths. No dependency (Node 22 or later).
// Run by TestSheetHeaderInBrowser, which serves the pages.
//   node entete.mjs <Chrome executable> <sheets as JSON: [{nom, url, prio, titre, genre}]>
// With NEWTON_CAPTURES=<dir>, screenshots of the sheet with the #57 title and the menu open are saved there.
// Exit code: 0 all good, 1 a check fails, 77 the test cannot run here.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, list] = process.argv.slice(2);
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
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description ?? "erreur dans la page");
    return r.result?.result?.value;
  };
  const goto = async url => {
    await send("Page.navigate", { url });
    for (const end = Date.now() + 20000; Date.now() < end; await sleep(20))
      if (await js(`document.readyState === 'complete' && location.href === ${JSON.stringify(url)}`)) return;
    throw new Error("attente dépassée : chargement de " + url);
  };
  return { send, js, goto };
}

// One line per control: the failing cases are gathered under it.
const controls = new Map();
function check(control, pass, detail) {
  if (!controls.has(control)) controls.set(control, { total: 0, failures: [] });
  const c = controls.get(control);
  c.total++;
  if (!pass) c.failures.push(detail);
}

// Boxes of the header, the commands and the menu. The selectors do not depend on how the commands are grouped.
const measure = `(() => {
  const box = e => { const r = e.getBoundingClientRect(); return { left: r.left, right: r.right, top: r.top, bottom: r.bottom }; };
  const head = document.querySelector('#ticket > .head');
  // A done ticket has no « ⋯ » menu.
  const optional = selector => { const e = head.querySelector(selector); return e && box(e); };
  return {
    commands: [...head.querySelectorAll('form.switch, a[href$="/journal"], details.menu > summary')].map(box),
    summary: optional('details.menu > summary'),
    title: box(head.firstElementChild),
    head: box(head),
    menu: optional('.menu-body'),
    text: head.querySelector('h1').textContent,
    scroll: document.documentElement.scrollWidth,
    width: document.documentElement.clientWidth,
    height: document.documentElement.clientHeight,
    scrollY: window.scrollY,
  };
})()`;
const sameLine = (a, b) => a.top < b.bottom && b.top < a.bottom;
const round = b => `[${Math.round(b.left)}, ${Math.round(b.right)}]`;

try {
  const page = await open();
  for (const [width, height] of [[1920, 900], [1280, 900], [1000, 900], [390, 844]]) {
    await page.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
    for (const { nom, url, prio, titre, genre } of JSON.parse(list)) {
      await page.goto(url);
      const at = what => `${width} px · ${what}`;
      const closed = await page.js(measure);
      // Without PRIO the ticket is done: only « Journal » is left.
      const count = prio ? 4 : 1;
      check(at("page attendue : titre et commandes"), closed.text.includes(titre) && closed.commands.length === count,
        `${nom} : ${closed.commands.length} commandes`);
      const summary = closed.summary;
      if (width >= 1280)
        check(at("critère 1, commandes sur une même ligne"), closed.commands.every(c => sameLine(c, closed.commands[0])), `${nom}, « ⋯ » à ${summary ? round(summary) : "aucun"}`);
      else if (prio)
        check(at("critères 2 et 4, « ⋯ » jamais seul sur sa ligne"), closed.commands.filter(c => sameLine(c, summary)).length >= 2, `${nom}, « ⋯ » à ${round(summary)}`);
      if (genre === "court" && width === 1280) {
        check(at("critère 8, titre court : commandes à droite du titre, sur la première ligne"),
          closed.commands.every(c => c.left >= closed.title.right && c.top < closed.title.bottom) && Math.abs(Math.max(...closed.commands.map(c => c.right)) - closed.head.right) <= 1,
          `${nom} : ${JSON.stringify(closed.commands.map(round))}`);
      }
      check(at("critère 7, pas de défilement horizontal, menu fermé"), closed.scroll <= closed.width, `${nom} : ${closed.scroll} / ${closed.width}`);

      if (!prio) {
        check(at("ticket terminé : pas de menu « ⋯ »"), closed.summary === null && closed.menu === null, nom);
        check(at("ticket terminé : « Journal » dans la fenêtre"), closed.commands.every(c => c.left >= 0 && c.right <= closed.width),
          `${nom} : ${JSON.stringify(closed.commands.map(round))} dans ${closed.width}`);
        continue;
      }
      await page.js("document.querySelector('#ticket details.menu').open = true; 1");
      for (const unfolded of [false, true]) {
        if (unfolded) await page.js("document.querySelector('#ticket details.menu details').open = true; 1");
        const m = await page.js(measure);
        const state = unfolded ? "« Annuler » déplié" : "« Annuler » replié";
        check(at("critères 3 et 4, menu ouvert dans la fenêtre à gauche et à droite"), m.menu.right > m.menu.left && m.menu.left >= 0 && m.menu.right <= m.width,
          `${nom}, ${state} : ${round(m.menu)} dans ${m.width}`);
        check(at("critère 7, pas de défilement horizontal, menu ouvert"), m.scroll <= m.width, `${nom}, ${state} : ${m.scroll} / ${m.width}`);
        if (!unfolded && genre === "200" && (width === 1280 || width === 390))
          check(at("critère 5, menu entier visible sans défiler"), m.scrollY === 0 && m.menu.top >= 0 && m.menu.bottom <= m.height,
            `${nom} : de ${Math.round(m.menu.top)} à ${Math.round(m.menu.bottom)} sur ${m.height}`);
        if (genre === "sans-espace") {
          await page.js("document.querySelector('#ticket .menu-body').scrollIntoView({ block: 'end' }); 1");
          const s = await page.js(measure);
          check(at("critère 6, bas du menu atteignable en défilant"), s.menu.bottom > 0 && s.menu.bottom <= s.height + 1,
            `${nom}, ${state} : bas à ${Math.round(s.menu.bottom)} sur ${s.height}`);
          await page.js("window.scrollTo(0, 0); 1");
        }
      }
      if (process.env.NEWTON_CAPTURES && genre === "57" && prio && (width === 1280 || width === 390)) {
        await page.js("document.querySelector('#ticket details.menu details').open = false; 1");
        const shot = await page.send("Page.captureScreenshot", { format: "png" });
        writeFileSync(join(process.env.NEWTON_CAPTURES, `fiche-menu-${width}.png`), Buffer.from(shot.result.data, "base64"));
      }
    }
  }
} catch (e) {
  check("essai mené à son terme", false, e.message);
} finally {
  await stop();
}

let failed = 0;
for (const [control, { total, failures }] of controls) {
  if (failures.length) failed++;
  console.log((failures.length ? "ÉCHEC " : "ok    ") + control + ` — ${total - failures.length}/${total}`);
  for (const f of failures.slice(0, 4)) console.log("        " + f);
  if (failures.length > 4) console.log(`        … et ${failures.length - 4} autres`);
}
process.exit(failed ? 1 : 0);
