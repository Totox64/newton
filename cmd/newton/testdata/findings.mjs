// The defects reported outside a ticket, tried in a real Chrome driven by its debugging protocol. No dependency
// (Node 22 or later). Started by TestFindingsInBrowser, which serves Newton.
//   node findings.mjs <Newton URL> <Chrome executable> <screenshot directory or ""> <control URL>
//     <second ticket> <its defect to treat here> <its defect with an existing ticket>
//     <third ticket> <its two defects, whose « Traiter ici » is to be confirmed>
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, chrome, shots, control, second, treated, matched, late, confirmed, stale] = process.argv.slice(2);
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
  const focused = id => until("focus sur " + id, () => js(`document.activeElement.id === ${q(id)}`), 3000).then(() => true, () => false);
  const fields = () => js(`(() => { const d = document.getElementById('nouveau-ticket'), f = n => d.querySelector('[name=' + n + ']');
    return { kind: f('kind').value, title: f('title').value, description: f('description').value, rows: f('description').rows,
      part: d.querySelector('[data-defect-part]').textContent, action: d.querySelector('form').getAttribute('action'),
      focus: document.activeElement.name || '' }; })()`);
  const data = n => js(`(() => { const b = document.getElementById('defaut-${n}-creer'); return { ...b.dataset }; })()`);
  // The page follows a change made elsewhere.
  const live = async text => {
    await drive("rewrite&text=" + encodeURIComponent(text));
    return until("mise à jour en direct", () => js(`document.querySelector('.part').textContent.includes(${q(text)})`), 8000).then(() => true, () => false);
  };

  await page.size({ width: 1280, height: 900 });
  await page.open("/tickets/1");
  const before = await tickets();
  const one = await data(1), two = await data(2);

  await click("#defaut-1-creer");
  let f = await fields();
  check("modale préremplie", (await isOpen()) && f.kind === "bug" && f.title === one.title && f.description === one.description && f.description.includes("\n\n"), JSON.stringify(f));
  check("partie d'origine, adresse d'envoi, 8 lignes, curseur dans le titre",
    f.part === "Développement" && f.action === one.send && f.rows === 8 && f.focus === "title", JSON.stringify(f));
  await set("#nouveau-ticket [name=title]", "Titre modifié");
  await set("#nouveau-ticket [name=description]", "Description modifiée");
  await set("#nouveau-ticket [name=kind]", "feature");
  await click("#nouveau-ticket [name=prio]");
  await escape();
  await until("fermeture", async () => !(await isOpen()));
  check("Échap : focus rendu au bouton du défaut", await focused("defaut-1-creer"));
  check("Échap : aucun ticket créé", (await tickets()) === before);

  await click("#defaut-2-creer");
  f = await fields();
  check("autre défaut : ses valeurs et non les précédentes",
    f.title === two.title && f.description === two.description && f.kind === "bug" && f.action === two.send &&
    !(await js(`document.querySelector('#nouveau-ticket [name=prio]').checked`)), JSON.stringify(f));
  await set("#nouveau-ticket [name=title]", "Abandonné");
  await click("#nouveau-ticket .actions [data-modal-close]");
  check("Annuler : focus rendu au bouton du défaut", await focused("defaut-2-creer"));
  check("Annuler : aucun ticket créé", (await tickets()) === before);
  check("après la fermeture, la mise à jour en direct reprend", await live("Partie suivie en direct"));

  // Refused by the server, then accepted.
  await click("#defaut-1-creer");
  await set("#nouveau-ticket [name=title]", "   ");
  await set("#nouveau-ticket [name=description]", "Ma saisie\nsur deux lignes");
  await click("#nouveau-ticket [type=submit]");
  await loaded("le refus", `document.querySelector('dialog[open] .msg.error')`);
  f = await fields();
  check("refus : modale rouverte avec la saisie", f.title === "" && f.description.replace(/\r/g, "") === "Ma saisie\nsur deux lignes" && f.action === one.send, JSON.stringify(f));
  await escape();
  check("refus abandonné : focus rendu au bouton du défaut", await focused("defaut-1-creer"));
  await click("#defaut-1-creer");
  f = await fields();
  check("réouverture : le défaut, sans la saisie refusée", f.title === one.title && f.description === one.description &&
    !(await js(`!!document.querySelector('#nouveau-ticket .msg.error')`)), JSON.stringify(f));
  await set("#nouveau-ticket [name=title]", "Ticket créé depuis la fiche");
  await click("#nouveau-ticket [type=submit]");
  await loaded("la fiche après création", `location.hash === '#defaut-1' && document.querySelector('#defaut-1 .do a')`);
  check("après création : la fiche montre le ticket",
    await js(`location.pathname === '/tickets/1' && document.querySelector('#defaut-1 .do').textContent.includes('Ticket créé depuis la fiche') && !document.getElementById('defaut-1-creer')`));
  check("après création : un ticket de plus", (await tickets()) === before + 1);

  // Set aside, read, restored.
  await page.size({ width: 1280, height: 400 });
  await page.open("/tickets/1");
  await click('#defaut-2 form[action$="/ecarter"] button');
  await loaded("le défaut écarté", `location.hash === '#defaut-2' && document.querySelector('#defaut-2.dismissed')`);
  await sleep(200);
  const place = await js(`(() => { const r = document.getElementById('defaut-2').getBoundingClientRect(), b = document.querySelector('header.bar').getBoundingClientRect();
    return { top: r.top, bottom: r.bottom, bar: b.bottom, height: innerHeight, closed: !document.querySelector('#defaut-2 details').open }; })()`);
  check("Écarter : replié, visible sous la barre du haut", place.closed && place.top >= place.bar - 1 && place.bottom <= place.height + 1, JSON.stringify(place));
  await click("#defaut-2 summary");
  check("description dépliée après une mise à jour en direct",
    (await live("Encore un autre texte")) && (await js(`document.querySelector('#defaut-2 details').open`)));
  await click("#defaut-2-retablir");
  await loaded("le défaut rétabli", `document.querySelector('#defaut-2:not(.dismissed) .acts')`);
  check("Rétablir : les trois boutons", await js(`!!document.getElementById('defaut-2-creer') && document.querySelectorAll('#defaut-2 .acts > form > button, #defaut-2 .acts summary').length === 2`));
  await click('#defaut-2 form[action$="/ecarter"] button');
  await loaded("écarté de nouveau", `document.querySelector('#defaut-2.dismissed')`);

  // Layout: with a defect without ticket, one with a long ticket title, one with a cancelled ticket and one set aside.
  // Defect 1 got its ticket above: it is measured as such.
  for (const width of [1280, 900, 780, 400]) {
    await page.size({ width, height: 900 });
    await page.open("/tickets/1");
    const m = await js(`(() => {
      const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
      const rows = [...document.querySelectorAll('.found li:not(.dismissed)')].map(li => {
        const text = li.children[0].getBoundingClientRect(), act = li.querySelector('.do').getBoundingClientRect();
        // The summary of « Traiter ici » is a button of the row; the one of its closed confirmation is not shown.
        const buttons = [...li.querySelectorAll('.acts > button, .acts > form > button, .acts summary')].map(b => b.getBoundingClientRect());
        return { id: li.id, columns: getComputedStyle(li).gridTemplateColumns.split(' ').map(parseFloat),
          beside: act.left >= text.right - 1 && act.top < text.bottom, below: act.top >= text.bottom - 1,
          oneLine: buttons.every(r => r.height < 2.6 * rem && Math.abs(r.top - buttons[0].top) < 4), buttons: buttons.length };
      });
      return { rem, rows, scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth };
    })()`);
    const at = `${width} px : `;
    if (width === 400) {
      check(at + "l'action passe sous le texte", m.rows.every(r => r.below), JSON.stringify(m.rows));
    } else {
      check(at + "texte et action côte à côte", m.rows.every(r => r.beside), JSON.stringify(m.rows));
      check(at + "colonnes d'au moins 16rem et 12rem", m.rows.every(r => r.columns[0] >= 16 * m.rem - 1 && r.columns[1] >= 12 * m.rem - 1), JSON.stringify(m.rows.map(r => r.columns)));
      check(at + "boutons sur une ligne", m.rows.some(r => r.buttons === 3) && m.rows.every(r => r.oneLine), JSON.stringify(m.rows));
    }
    check(at + "pas de défilement horizontal", m.scroll <= 0, String(m.scroll));
    await js(`document.querySelector('.found').scrollIntoView(); window.scrollBy(0, -(document.querySelector('header.bar').offsetHeight + 8)); 1`);
    if (width !== 900) await page.shot("defauts-bloc-" + width);
    await click(".found .acts button[data-send]");
    const d = await js(`(() => { const r = document.getElementById('nouveau-ticket').getBoundingClientRect();
      return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, w: innerWidth, h: innerHeight, sideways: document.getElementById('nouveau-ticket').scrollWidth - document.getElementById('nouveau-ticket').clientWidth }; })()`);
    check(at + "la modale tient dans la fenêtre", d.left >= 0 && d.right <= d.w && d.top >= 0 && d.bottom <= d.h && d.sideways <= 0, JSON.stringify(d));
    if (width !== 900) await page.shot("defauts-modale-" + width);
  }

  // « Traiter ici » and « Pas le même sujet »: same tab, page at the defect, and nothing overflows in either theme.
  const layout = async (state, ticket = second, prepare = "1") => {
    for (const scheme of ["light", "dark"]) {
      await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: scheme }] });
      for (const width of [1300, 900, 375]) {
        await page.size({ width, height: 900 });
        await page.open(`/tickets/${ticket}`);
        await js(prepare);
        const m = await js(`(() => {
          const block = document.querySelector('.found').getBoundingClientRect();
          const out = [...document.querySelectorAll('.found h2, .found h2 span, .found .hint, .found li, .found .do, .found .do p, .found summary, .found .confirm, .found button, .found .badge')]
            .filter(e => e.getClientRects().length && e.checkVisibility())
            .filter(e => { const r = e.getBoundingClientRect(); return r.left < block.left - 1 || r.right > block.right + 1 || e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).display !== 'inline'; })
            .map(e => e.tagName + ' ' + e.textContent.trim().slice(0, 40));
          return { out, scroll: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            dark: matchMedia('(prefers-color-scheme: dark)').matches };
        })()`);
        check(`${state}, ${width} px, ${scheme} : rien ne déborde`, m.scroll <= 0 && m.out.length === 0 && m.dark === (scheme === "dark"), JSON.stringify(m));
        await js(`document.querySelector('.found').scrollIntoView(); window.scrollBy(0, -(document.querySelector('header.bar').offsetHeight + 8)); 1`);
        await page.shot(`ici-${state}-${width}-${scheme}`);
      }
    }
    await send("Emulation.setEmulatedMedia", { features: [] });
  };
  const atDefect = async (name, id, done) => {
    await loaded(name, `location.hash === '#defaut-${id}' && (${done})`);
    await sleep(200);
    const p = await js(`(() => { const r = document.getElementById('defaut-${id}').getBoundingClientRect();
      return { path: location.pathname + location.search, top: r.top, bar: document.querySelector('header.bar').getBoundingClientRect().bottom, height: innerHeight }; })()`);
    check(name + " : même onglet, page au niveau du défaut",
      p.path === `/tickets/${second}?partie=spec` && p.top >= p.bar - 1 && p.top < p.height, JSON.stringify(p));
  };

  await layout("avant");
  await page.size({ width: 1300, height: 400 });
  await page.open(`/tickets/${second}?partie=spec`);
  await click(`#defaut-${treated} form[action$="/ici"] button`);
  await atDefect("Traiter ici", treated, `document.querySelector('#defaut-${treated} .badge.here')`);
  check("Traiter ici : plus de bouton, le Développeur est annoncé", await js(`(() => { const li = document.getElementById('defaut-${treated}');
    return !li.querySelector('button') && li.textContent.includes("dès que l'exécution en cours sera finie"); })()`));
  await click(`#defaut-${matched} form[action$="/rapprochement"] button`);
  await atDefect("Pas le même sujet", matched, `document.querySelector('#defaut-${matched} form[action$="/ici"]')`);
  check("Pas le même sujet : trois boutons et plus de ticket existant", await js(`(() => { const li = document.getElementById('defaut-${matched}');
    return li.querySelectorAll('.acts button').length === 3 && !li.textContent.includes('Ticket existant'); })()`));
  await layout("après");

  // « Traiter ici » to be confirmed, at the validation of the recette.
  const stands = async () => (await drive("late")).json();
  const row = id => js(`[...document.querySelectorAll('#defaut-${id} .acts > button, #defaut-${id} .acts > form > button, #defaut-${id} .acts summary')]
    .map(e => { const r = e.getBoundingClientRect(); return [e.textContent.trim(), r.x, r.y + scrollY, r.width, r.height].join(); }).join(';')`);
  const details = id => `#defaut-${id}-ici`;
  const isUnfolded = id => js(`document.querySelector('${details(id)}').open`);
  await layout("confirmation", late, `document.querySelector('${details(confirmed)}').open = true; 1`);
  await page.size({ width: 1300, height: 400 });
  await page.open(`/tickets/${late}?partie=spec`);
  const closed = await row(confirmed);
  await click(`${details(confirmed)} > summary`);
  await sleep(300);
  check("confirmation ouverte : aucun des trois boutons ne bouge",
    (await isUnfolded(confirmed)) && (await row(confirmed)) === closed && closed.split(";").length === 3, closed + " / " + (await row(confirmed)));
  check("confirmation ouverte : rien n'est envoyé, l'autre reste fermée",
    (await stands()) === "recette validation false false" && !(await isUnfolded(stale)) &&
    (await js(`location.pathname === '/tickets/${late}' && document.querySelector('${details(confirmed)} button').checkVisibility()`)), await stands());
  await click(`${details(confirmed)} > summary`);
  check("second clic : la confirmation se referme",
    !(await isUnfolded(confirmed)) && !(await js(`document.querySelector('${details(confirmed)} button').checkVisibility()`)));
  await click(`${details(confirmed)} > summary`);
  await drive("spec&text=" + encodeURIComponent("Partie mise à jour en direct"));
  const updated = await until("mise à jour en direct",
    () => js(`document.querySelector('.part').textContent.includes("Partie mise à jour en direct")`), 8000).then(() => true, () => false);
  check("la confirmation reste ouverte après une mise à jour en direct", updated && (await isUnfolded(confirmed)));
  await click(`${details(confirmed)} button`);
  await loaded("la fiche après confirmation", `location.hash === '#defaut-${confirmed}' && document.querySelector('#defaut-${confirmed} .badge.here')`);
  check("confirmer : le ticket retourne au développement, l'autre défaut en un clic",
    (await stands()) === "developpement idle true false" &&
    (await js(`location.search === '?partie=spec' && !!document.querySelector('#defaut-${stale} .acts form[action$="/ici"] > button') && !document.querySelector('.treat')`)), await stands());

  // Stale sheet: it offers a single click while the recette has just come to be validated.
  await drive("place&step=recette&state=running");
  await page.open(`/tickets/${late}?partie=spec`);
  // Held, so that the live update does not refresh the page between the change and the click.
  await js(`document.querySelector('main').setAttribute('data-keep', ''); 1`);
  await drive("place&step=recette&state=validation");
  await click(`#defaut-${stale} form[action$="/ici"] button`);
  await loaded("la fiche périmée", `document.querySelector('details[data-unconfirmed]')`);
  await sleep(200);
  const back = () => js(`(() => { const li = document.getElementById('defaut-${stale}'), d = document.querySelector('${details(stale)}'), r = li.getBoundingClientRect(),
    msg = d.querySelector('.msg.warn');
    return { open: d.open, message: !!msg && msg.checkVisibility() && msg.textContent.includes('une confirmation est maintenant nécessaire'),
      focus: document.activeElement === d.querySelector('summary'), top: r.top,
      bar: document.querySelector('header.bar').getBoundingClientRect().bottom, height: innerHeight }; })()`);
  let b = await back();
  check("fiche périmée : confirmation ouverte avec le message, rien n'est envoyé",
    b.open && b.message && (await stands()) === "recette validation true false", JSON.stringify(b));
  check("fiche périmée : page au niveau du défaut, focus sur « Traiter ici »",
    b.focus && b.top >= b.bar - 1 && b.top < b.height, JSON.stringify(b));
  await page.shot("ici-fiche-perimee");
  await drive("spec&text=" + encodeURIComponent("Encore une mise à jour"));
  await sleep(4000);
  b = await back();
  check("fiche périmée : le message reste malgré la mise à jour en direct", b.open && b.message, JSON.stringify(b));
  for (const type of ["keyDown", "keyUp"])
    await send("Input.dispatchKeyEvent", { type, key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, ...(type === "keyDown" && { text: "\r" }) });
  await sleep(300);
  check("fiche périmée : Entrée referme la confirmation sans rien envoyer",
    !(await isUnfolded(stale)) && (await stands()) === "recette validation true false", await stands());
}

try {
  await main(await start());
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
