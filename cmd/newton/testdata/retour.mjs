// The way back to the board after a decision or a ticket creation, tried in a real Chrome driven by its debugging protocol. No dependency
// (Node 22 or later). Started by TestReturnToBoardInBrowser, which serves Newton.
//   node retour.mjs <Newton URL> <Chrome executable> <ticket numbers as JSON> <screenshot directory or "">
//     <control URL>
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, chrome, list, shots, control] = process.argv.slice(2);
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

const sizes = [{ width: 1280, height: 900 }, { width: 390, height: 844 }];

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

const ids = JSON.parse(list);
const drive = query => fetch(`${control}/?do=${query}`);
const usage = async () => (await (await drive("usage")).json()) || [];
const show = r => r ? `${r.Action}/${r.Screen} t${r.TicketID} clics ${r.Clicks} ${r.Result}` : "aucune ligne";

const visible = `(() => { const t = document.querySelector('.toast'); return !!t && getComputedStyle(t).visibility === 'visible'; })()`;
const address = "location.pathname + location.search";

async function main(page) {
  const { js } = page;
  const at = path => until(path, () => js(`document.readyState === 'complete' && ${address} === ${JSON.stringify(path)}`));
  const click = sel => js(`document.querySelector(${JSON.stringify(sel)}).click(); 1`);
  const set = (sel, value) => js(`document.querySelector(${JSON.stringify(sel)}).value = ${JSON.stringify(value)}; 1`);
  const text = sel => js(`document.querySelector(${JSON.stringify(sel)})?.textContent.replace(/\\s+/g, ' ').trim() || ''`);
  const lines = async n => { await until(`${n} lignes d'usage`, async () => (await usage()).length >= n, 10000); return usage(); };
  const openCard = async id => {
    await click(`a.card[href="/tickets/${id}?de=kanban"]`);
    await at(`/tickets/${id}?de=kanban`);
  };
  const validate = id => click(`form[action^="/tickets/${id}/valider"] button`);

  await page.size(sizes[0]);
  await page.open("/projets/1");
  await lines(1);

  // Card, setting, tab, decision.
  await openCard(ids.journey);
  await lines(2);
  await click(`form[action^="/tickets/${ids.journey}/prio"] button`);
  await until("réglage", () => js(`document.readyState === 'complete' && !!document.querySelector('.toggle.prio.on')`));
  check("un réglage laisse sur la fiche", await js(`location.pathname === '/tickets/${ids.journey}' && !document.querySelector('.toast')`));
  await click(`.tabs a[href="/tickets/${ids.journey}?partie=design&de=kanban"]`);
  await at(`/tickets/${ids.journey}?partie=design&de=kanban`);
  const before = (await lines(4)).length;
  await validate(ids.journey);
  await until("retour au Kanban", () => js(`document.readyState === 'complete' && !!document.querySelector('.board')`));
  await until("adresse nettoyée", () => js(`${address} === '/projets/1'`));
  check("décision : Kanban avec confirmation, adresse nettoyée", await js(visible));
  check("confirmation : décision, numéro, titre, lien", (await text(".toast")).includes(`Spécification validée#${ids.journey} · Fiche ouverte`) && (await text(".toast a")) === "Voir la fiche", await text(".toast"));
  await sleep(1000);
  let rows = await usage();
  check("usage : une seule ligne pour la décision, sur la fiche",
    rows.length === before + 1 && rows.at(-1).Action === "valider" && rows.at(-1).Screen === "fiche" && rows.at(-1).TicketID === ids.journey,
    rows.slice(before).map(show).join(", "));
  await page.shot("kanban-1280");
  await page.size(sizes[1]);
  check("fenêtre étroite : confirmation dans la fenêtre", await js(`(() => { const r = document.querySelector('.toast').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth && r.bottom <= innerHeight; })()`));
  await page.shot("kanban-390");
  await page.size(sizes[0]);

  // A card changed elsewhere is updated while the box stays.
  await drive("move");
  await until("la carte mise à jour", () => js(`!!document.querySelector('.col[data-step="revue"] a[data-carte="${ids.other}"]')`), 6000);
  check("mise à jour en direct : carte à jour, confirmation toujours là", await js(visible));

  // A card opens the sheet as a normal opening.
  rows = await usage();
  await openCard(ids.other);
  rows = await lines(rows.length + 1);
  check("usage : carte après le retour, ouverture normale avec 1 clic",
    rows.at(-1).Action === "ouvrir_ecran" && rows.at(-1).Screen === "fiche" && rows.at(-1).Clicks === 1, show(rows.at(-1)));
  await js("history.back(); 1");
  await at("/projets/1");
  check("retour arrière : pas de confirmation", !(await js(visible)));

  // Gone by itself; never again after a reload.
  await page.open(`/projets/1?fait=repondre&ticket=${ids.journey}`);
  await sleep(6500);
  check("toujours là après 6,5 s", await js(visible));
  await sleep(2500);
  check("disparue seule après 9 s", !(await js(visible)));
  await page.open(`/projets/1?fait=repondre&ticket=${ids.journey}`);
  await page.send("Page.reload");
  await sleep(500);
  await until("rechargement", () => js(`document.readyState === 'complete' && !!document.querySelector('.board')`));
  check("rechargement : pas de confirmation", !(await js(`!!document.querySelector('.toast')`)));

  // The mouse holds it, and leaving it starts 8 seconds again, not what was left.
  await page.open(`/projets/1?fait=repondre&ticket=${ids.journey}`);
  await sleep(5000);
  const spot = await js(`(() => { const r = document.querySelector('.toast').getBoundingClientRect(); return { x: r.left + 20, y: r.top + r.height / 2 }; })()`);
  await page.mouse(spot.x, spot.y);
  await sleep(5000);
  check("survol : toujours là", await js(visible));
  await page.mouse(5, 5);
  await sleep(6000);
  check("6 s après le survol : encore là", await js(visible));
  await sleep(3000);
  check("9 s après le survol : disparue", !(await js(visible)));

  // The focus holds it too.
  await page.open(`/projets/1?fait=repondre&ticket=${ids.journey}`);
  // A headless window has no focus of its own, and would send no focus event.
  await page.send("Emulation.setFocusEmulationEnabled", { enabled: true });
  await js(`document.querySelector('.toast a').focus(); 1`);
  await sleep(9500);
  check("focus : toujours là", await js(visible));
  await js(`document.activeElement.blur(); 1`);
  await sleep(9000);
  check("9 s après le focus : disparue", !(await js(visible)));

  // Refused, then sent again and accepted; the link of the box opens the sheet as a normal opening.
  await page.open("/projets/1");
  await openCard(ids.refused);
  await click("#decision details summary");
  await set("#decision select", "architecture");
  await set("#decision textarea", "   ");
  await click(`form[action^="/tickets/${ids.refused}/modifier"] button`);
  await until("le refus", () => js(`document.readyState === 'complete' && !!document.querySelector('.msg.error')`));
  check("refus : sur la fiche, bloc déplié, partie et texte gardés",
    await js(`document.querySelector('#decision details').open && document.querySelector('#decision select').value === 'architecture' && document.querySelector('#decision textarea').value === '   '`));
  await set("#decision textarea", "La confirmation doit citer le titre.\nGarder le design.");
  await page.shot("refus-1280");
  await page.size(sizes[1]);
  await page.shot("refus-390");
  await page.size(sizes[0]);
  await click(`form[action^="/tickets/${ids.refused}/modifier"] button`);
  await until("retour au Kanban", () => js(`document.readyState === 'complete' && !!document.querySelector('.board') && ${address} === '/projets/1'`));
  check("renvoi accepté : Kanban avec confirmation", (await text(".toast")).includes("Modification demandée : Architecture"), await text(".toast"));
  await sleep(1000);
  rows = await usage();
  await click(".toast a");
  await at(`/tickets/${ids.refused}`);
  rows = await lines(rows.length + 1);
  check("usage : lien de la confirmation, ouverture normale avec 1 clic",
    rows.at(-1).Action === "ouvrir_ecran" && rows.at(-1).Screen === "fiche" && rows.at(-1).TicketID === ids.refused && rows.at(-1).Clicks === 1, show(rows.at(-1)));
  check("fiche ouverte par le lien : sans origine", !(await js(`!!document.querySelector('input[name=de]')`)));

  // The form is gone when the action arrives.
  await page.open("/projets/1");
  await openCard(ids.gone);
  await click("#decision details summary");
  await set("#decision textarea", "Un texte à ne pas perdre.\nSur deux lignes.");
  await drive("start");
  await click(`form[action^="/tickets/${ids.gone}/modifier"] button`);
  await until("le refus", () => js(`document.readyState === 'complete' && !!document.querySelector('.msg.error')`));
  check("formulaire disparu : texte lisible sous l'erreur", (await js(`document.querySelector('.unsent')?.innerText`)) === "Un texte à ne pas perdre.\nSur deux lignes.");
  await page.shot("parti-1280");
  await page.size(sizes[1]);
  check("formulaire disparu : pas de défilement horizontal", await js("document.documentElement.scrollWidth <= document.documentElement.clientWidth"));
  await page.shot("parti-390");

  // Creation from the dialog of the board: it stays on the board, which confirms it.
  const open = `document.querySelector('#nouveau-ticket').open`;
  const card = (step, id) => `!!document.querySelector('.col[data-step="${step}"] a[data-carte="${id}"]')`;
  const create = async (title, fill = "") => {
    await click("#nouveau-ticket-ouvrir");
    await set("#nouveau-ticket [name=title]", title);
    if (fill) await js(fill);
    // The mark goes away with the page: what is read next belongs to the one the form leads to.
    await js(`window.sent = true; 1`);
    await click("#nouveau-ticket button[type=submit]");
    await until("page après l'envoi", () => js(`!window.sent && document.readyState === 'complete' && !!document.querySelector('.board')`));
  };
  const created = () => js(`Number(document.querySelector('.toast a').getAttribute('href').split('/').pop())`);
  await page.size(sizes[0]);
  await page.open("/projets/1");
  await create("Premier ticket créé", `(() => {
    const f = document.querySelector('#nouveau-ticket form');
    f.description.value = "Une description";
    f.parent.selectedIndex = 1;
    f.autonome.checked = !f.autonome.checked;
    const files = new DataTransfer();
    files.items.add(new File(["x"], "note.txt", { type: "text/plain" }));
    f.pieces.files = files.files;
    return 1;
  })()`);
  await at("/projets/1");
  const first = await created();
  check("création : Kanban, modale fermée, carte au Backlog", !(await js(open)) && await js(card("backlog", first)));
  check("création : confirmation avec numéro, titre et lien",
    (await text(".toast")).includes(`Ticket créé#${first} · Premier ticket créé`) && (await text(".toast a")) === "Voir la fiche" && await js(visible), await text(".toast"));
  await page.shot("creation-1280");
  await drive(`specify&id=${first}`);
  await until("la nouvelle carte mise à jour", () => js(card("specification", first)), 6000);
  check("création : mise à jour en direct, confirmation toujours là", await js(visible));
  await click("#nouveau-ticket-ouvrir");
  const fields = await js(`(() => { const f = document.querySelector('#nouveau-ticket form'); return JSON.stringify(
    [f.title.value, f.description.value, f.parent.value, f.pieces.files.length, !!f.querySelector('.msg.error'), f.autonome.checked === (f.autonome_defaut.value === '1')]); })()`);
  check("modale rouverte : vide, sans erreur, « Autonome » dans le mode du projet", fields === JSON.stringify(["", "", "", 0, false, true]), fields);
  await click("#nouveau-ticket [data-modal-close]");

  const long = "<b>Filtre</b> " + "titre très long ".repeat(11) + "0123456789";
  await create(long);
  await at("/projets/1");
  const second = await created();
  check("second ticket : un seul encadré, à son numéro et son titre tel quel",
    second !== first && await js(`document.querySelectorAll('.toast').length === 1 && !document.querySelector('.toast b b')`) && (await text(".toast")).includes(`#${second} · ${long}`), await text(".toast"));
  for (const s of [sizes[0], { width: 360, height: 740 }]) {
    await page.size(s);
    const box = await js(`(() => { const r = document.querySelector('.toast').getBoundingClientRect(); return JSON.stringify([r.left, r.top, r.right, r.bottom]); })()`);
    const [left, top, right, bottom] = JSON.parse(box);
    check(`titre de ${long.length} caractères : encadré dans la fenêtre à ${s.width} px`, left >= 0 && top >= 0 && right <= s.width && bottom <= s.height, box);
    await page.shot(`creation-longue-${s.width}`);
  }
  await page.size(sizes[0]);
  await js(`window.sent = true; 1`);
  await page.send("Page.reload");
  await until("rechargement", () => js(`!window.sent && document.readyState === 'complete' && !!document.querySelector('.board')`));
  check("création puis rechargement : pas de confirmation", !(await js(`!!document.querySelector('.toast')`)));
  await create("Troisième ticket");
  await at("/projets/1");
  await js(`window.sent = true; history.back(); 1`);
  await sleep(1000);
  await until("retour arrière", () => js(`document.readyState === 'complete' && !!document.querySelector('.board')`));
  check("création puis retour arrière : pas de confirmation", !(await js(visible)));
  console.log(`info  après le retour arrière : modale ${await js(open) ? "ouverte" : "fermée"}, titre ${JSON.stringify(await js(`document.querySelector('#nouveau-ticket [name=title]').value`))}`);

  // Refused: the dialog comes back with what was typed.
  await page.open("/projets/1");
  await create("   ", `document.querySelector('#nouveau-ticket [name=description]').value = "Gardée"; 1`);
  check("création refusée : modale rouverte, saisie et motif, pas de confirmation",
    await js(`${open} && document.querySelector('#nouveau-ticket [name=description]').value === "Gardée" && !document.querySelector('.toast')`) && (await text("#nouveau-ticket-erreur")).includes("obligatoire"), await text("#nouveau-ticket-erreur"));
}

try {
  await main(await start());
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
