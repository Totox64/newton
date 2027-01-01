// The card holding the link of a pull request, in a real Chrome driven by its debugging protocol. No dependency (Node 22
// or later). Started by TestPullRequestCardInBrowser, which serves Newton.
//   node pull.mjs <Newton URL> <Chrome executable> [screenshot directory]
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, chrome, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
// No name is resolved: following the link of a PR never leaves the machine.
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile,
  "--no-first-run", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1", "about:blank"], { stdio: "ignore" });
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
  let id = 0, intercepted = null, asked = [];
  const pending = new Map();
  ws.onmessage = m => {
    const d = JSON.parse(m.data);
    if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); }
    if (d.method === "Input.dragIntercepted") intercepted = d.params.data;
    if (d.method === "Page.frameRequestedNavigation") asked.push(d.params.url);
  };
  const send = (method, params = {}) => new Promise(r => { pending.set(++id, r); ws.send(JSON.stringify({ id, method, params })); });
  await send("Runtime.enable");
  await send("Page.enable");
  const size = (width, height) => send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
  await size(1500, 900);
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
  const card = title => `[...document.querySelectorAll('.card')].find(c => c.querySelector('.t').lastChild.textContent.trim() === '${title}')`;
  const column = () => js(`[...document.querySelectorAll('.col[data-step="integration"] .card .t')].map(t => t.lastChild.textContent.trim()).join(' ')`);
  const rect = expr => js(`(() => { const r = (${expr}).getBoundingClientRect(); return { left: r.left, top: r.top, width: r.width, height: r.height, bottom: r.bottom }; })()`);
  const center = async expr => { const r = await rect(expr); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; };
  const mouse = (type, p, extra = {}) => send("Input.dispatchMouseEvent", { type, x: p.x, y: p.y, button: "left", ...extra });
  const click = async p => {
    await mouse("mouseMoved", p, { button: "none" });
    await mouse("mousePressed", p, { buttons: 1, clickCount: 1 });
    await mouse("mouseReleased", p, { clickCount: 1 });
  };
  // What is under a point: the address of the link, or nothing.
  const under = p => js(`(document.elementFromPoint(${p.x}, ${p.y}).closest('a') || {}).getAttribute?.('href') || ''`);

  await goto("/projets/1");
  const pr = `(${card("Bravo")}).querySelector('.pr')`;
  const prAt = await center(pr);
  const state = await center(`(${card("Bravo")}).querySelector('.st .s')`);
  check("le lien de la PR est au-dessus de la carte", (await under(prAt)) === "https://github.invalid/a/b/pull/1", await under(prAt));
  check("le lien de la PR est haut d'au moins 24 px", (await rect(pr)).height >= 24, String((await rect(pr)).height));
  check("le reste de la carte mène à la fiche", (await under(state)) === "/tickets/2?de=kanban", await under(state));
  await shot("1-kanban-clair");

  // The number of the ticket is part of the title link, which screen readers announce with it.
  const numAt = await center(`(${card("Bravo")}).querySelector('.num')`);
  check("le numéro mène à la fiche", (await under(numAt)) === "/tickets/2?de=kanban", await under(numAt));
  const links = (await send("Accessibility.getFullAXTree")).result.nodes
    .filter(n => n.role?.value === "link").map(n => n.name?.value || "");
  check("le nom lu de la carte contient le numéro et le titre", links.some(n => n.startsWith("#2 ") && n.includes("Bravo")), links.join(" | "));
  check("le lien de la PR est annoncé sans le numéro du ticket", links.includes("PR #211 sur GitHub"), links.join(" | "));

  // Drag: Charlie goes above Alpha, grabbed by its number.
  const from = await center(`(${card("Charlie")}).querySelector('.num')`);
  await mouse("mouseMoved", from, { button: "none" });
  await mouse("mousePressed", from, { buttons: 1, clickCount: 1 });
  await mouse("mouseMoved", { x: from.x + 8, y: from.y - 8 }, { buttons: 1 });
  await mouse("mouseMoved", { x: from.x + 16, y: from.y - 16 }, { buttons: 1 });
  for (let i = 0; i < 20 && !intercepted; i++) await sleep(100);
  check("la carte se glisse", !!intercepted);
  if (intercepted) {
    const a = await rect(card("Alpha"));
    const to = { x: a.left + a.width / 2, y: a.top + 5 };
    for (const type of ["dragEnter", "dragOver", "dragOver", "drop"]) await send("Input.dispatchDragEvent", { type, x: to.x, y: to.y, data: intercepted });
    await mouse("mouseReleased", to);
    await sleep(800);
    await goto("/projets/1");
    check("au dépôt, l'ordre est enregistré", (await column()) === "Charlie Alpha Bravo", await column());
  } else {
    await mouse("mouseReleased", from);
  }

  await click(await center(`(${card("Bravo")}).querySelector('.st .s')`));
  await until("fiche ouverte", () => loaded("/tickets/2"), 8000).catch(() => {});
  check("un clic sur l'état ouvre la fiche", await loaded("/tickets/2"));
  await shot("2-fiche-fusion-github");
  await goto("/tickets/3");
  await shot("3-fiche-a-la-main");

  await goto("/projets/1");
  await click(await center(`(${card("Bravo")}).querySelector('.num')`));
  await until("fiche ouverte", () => loaded("/tickets/2"), 8000).catch(() => {});
  check("un clic sur le numéro ouvre la fiche", await loaded("/tickets/2"));

  await goto("/projets/1");
  asked = [];
  await click(await center(pr));
  await until("lien suivi", async () => asked.length > 0, 8000).catch(() => {});
  check("le lien ouvre la PR", asked[0] === "https://github.invalid/a/b/pull/1", asked.join(" "));

  const fits = () => js("document.documentElement.scrollWidth <= window.innerWidth");
  for (const [scheme, width, height] of [["dark", 1500, 900], ["light", 390, 1400], ["dark", 390, 1400]]) {
    await size(width, height);
    await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: scheme }] });
    for (const [n, path] of [["kanban", "/projets/1"], ["fiche-fusion", "/tickets/2"], ["fiche-main", "/tickets/3"]]) {
      await goto(path);
      check(`${path} en ${scheme}, ${width} px : la page ne déborde pas`, await fits());
      if (n === "kanban" && width === 390) await js(`document.querySelector('.col[data-step="integration"]').scrollIntoView({ inline: 'start' })`);
      await shot(`4-${n}-${scheme}-${width}`);
    }
  }
  ws.close();
}

try {
  await run();
} catch (e) {
  failed++;
  console.log("ÉCHEC " + e.message);
}
await stop();
process.exit(failed ? 1 : 0);
