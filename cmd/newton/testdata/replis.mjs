// Tries the folded runs of the board in a real Chrome: folded on load, operated from the keyboard, kept open by the
// live update, and laid out without overflow. No dependency (Node 22 or later). Started by TestRunsFoldedInBrowser,
// which serves the pages.
//   node replis.mjs <Chrome executable> <base address> <project number>
// Exit code: 0 all good, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, base, project] = process.argv.slice(2);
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
    const r = await send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
    return r.result?.result?.value;
  };
  const goto = async url => {
    await send("Page.navigate", { url });
    for (const end = Date.now() + 20000; Date.now() < end; await sleep(50))
      if (await js(`document.readyState === 'complete' && location.href === ${JSON.stringify(url)}`)) return;
    throw new Error("attente dépassée : chargement de " + url);
  };
  return { js, goto, send };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}

try {
  const page = await open();
  const url = `${base}/projets/${project}`;
  const scout = "executions-eclaireur", auditor = "executions-auditeur", past = "audits-precedents";
  const state = () => page.js(`['${scout}', '${auditor}', '${past}'].map(id => { const d = document.getElementById(id); return d ? d.open : null; }).join()`);
  const text = selector => page.js(`(document.querySelector(${JSON.stringify(selector)}) || {}).textContent`);
  const visible = selector => page.js(`(() => { const e = document.querySelector(${JSON.stringify(selector)}); return !!e && e.checkVisibility(); })()`);
  const keys = { Enter: { key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, text: "\r" }, Space: { key: " ", code: "Space", windowsVirtualKeyCode: 32, text: " " } };
  // press sends a real key to the summary of a block, which holds the focus.
  const press = async (id, name) => {
    await page.js(`document.querySelector('#${id} > summary').focus(); 1`);
    await page.send("Input.dispatchKeyEvent", { type: "keyDown", ...keys[name] });
    await page.send("Input.dispatchKeyEvent", { type: "keyUp", ...keys[name] });
    await sleep(100);
  };
  const newAudit = async () => {
    const before = await text(`#${auditor} > summary`);
    const status = await page.js(`fetch('/test/audit').then(r => r.status)`);
    if (status !== 200) throw new Error("nouvel audit refusé : " + status);
    for (const end = Date.now() + 20000; Date.now() < end && (await text(`#${auditor} > summary`)) === before; ) await sleep(100);
  };
  // shownAudit and pastAudits give the audits named under the rows, shown at once or behind the second fold.
  const notes = selector => page.js(`[...new Set([...document.querySelectorAll(${JSON.stringify(selector)})].map(n => n.textContent.split(' · ')[0]))].join()`);
  const shownAudit = () => notes(`#${auditor} > .scroll td div.muted`);
  const pastAudits = () => notes(`#${past} td div.muted`);

  await page.goto(url);
  check("tout replié à l'ouverture", (await state()) === "false,false,false", await state());
  check("aucune ligne visible", !(await visible(`#${scout} td`)) && !(await visible(`#${auditor} td`)));

  for (const id of [scout, auditor]) {
    for (const key of ["Enter", "Space"]) {
      await press(id, key);
      check(`${id} déplié au clavier (${key})`, await visible(`#${id} > .scroll td`));
      check(`${id} : résumé toujours visible (${key})`, await visible(`#${id} > summary`));
      await press(id, key);
      check(`${id} replié au clavier (${key})`, !(await visible(`#${id} > .scroll td`)));
    }
  }
  await press(auditor, "Enter");
  await press(past, "Enter");
  check("audits précédents dépliés au clavier", await visible(`#${past} td`));
  await page.send("Page.reload");
  await sleep(200);
  await page.goto(url);
  check("tout replié après rechargement", (await state()) === "false,false,false", await state());

  // Unfolded tables stay unfolded through a live update; the folded Éclaireur stays folded.
  await press(auditor, "Enter");
  await press(past, "Enter");
  check("Audit 2 affiché d'emblée", (await shownAudit()) === "Audit 2", await shownAudit());
  await newAudit();
  check("replis conservés après la mise à jour", (await state()) === "false,true,true", await state());
  check("nouvel audit affiché d'emblée", (await shownAudit()) === "Audit 3", await shownAudit());
  check("ancien audit passé dans les précédents", (await pastAudits()) === "Audit 2,Audit 1", await pastAudits());

  // Folded tables stay folded, and the summary takes the new values.
  await press(past, "Enter");
  await press(auditor, "Enter");
  await press(scout, "Enter");
  await newAudit();
  const summary = await text(`#${auditor} > summary`);
  check("Auditeur resté replié, Éclaireur resté déplié", (await state()) === "true,false,false", await state());
  check("résumé à jour", summary.includes("8 exécutions") && summary.includes("7 min 35 s") && summary.includes("8,75 $"), summary);
  await press(scout, "Enter");
  await newAudit();
  check("Éclaireur resté replié", (await state()) === "false,false,false", await state());

  await press(scout, "Enter");
  await press(auditor, "Enter");
  await press(past, "Enter");
  for (const width of [1280, 500]) {
    await page.send("Emulation.setDeviceMetricsOverride", { width, height: 900, deviceScaleFactor: 1, mobile: false });
    await sleep(200);
    const over = await page.js(`document.documentElement.scrollWidth - document.documentElement.clientWidth`);
    check(`pas de débordement de la page à ${width} px`, over <= 0, `${over} px`);
    const columns = selector => page.js(`(() => { const t = document.querySelector(${JSON.stringify(selector)}), x = t.getBoundingClientRect().x;
      return [...t.querySelectorAll('thead th')].map(c => Math.round(c.getBoundingClientRect().x - x) + ':' + Math.round(c.getBoundingClientRect().width)).join(); })()`);
    const shown = await columns(`#${auditor} > .scroll table`), older = await columns(`#${past} table`);
    check(`colonnes alignées à ${width} px`, shown === older && shown.split(",").length === 8, shown + " / " + older);
  }
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
