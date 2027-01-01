// Mesures et gestes dans un vrai Chrome : commandes du bloc « Machine » et largeur du Kanban. Aucune dépendance
// (Node 22 ou plus). Lancé par TestLayoutInBrowser, qui sert Newton et choisit l'état des points.
//   node affichage.mjs <adresse de Newton> <adresse de pilotage> <exécutable Chrome> [dossier des captures]
// Code de sortie : 0 tout est bon, 1 un contrôle échoue, 77 essai impossible ici.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}
const state = async name => { const r = await fetch(`${control}/?cas=${name}`); if (!r.ok) throw new Error(name + " " + r.status); return r.json(); };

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
  // js évalue une expression dans la page.
  const js = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.pathname === '${path}'`));
  };
  const view = (width, theme = "light", height = 900) => Promise.all([
    send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false }),
    send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] }),
  ]);
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { captureBeyondViewport: true });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  // click fait un vrai clic de souris au milieu de l'élément.
  const click = async selector => {
    const at = await js(`(() => { const e = document.querySelector('${selector}'); e.scrollIntoView({ block: 'start' });
      window.scrollBy(0, -200); // sous la barre du haut, même quand l'élément est plus haut que la fenêtre
      const r = e.getBoundingClientRect(); return { x: r.left + Math.min(r.width / 2, 20), y: r.top + 8 }; })()`);
    for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, ...at, button: "left", clickCount: 1 });
  };
  const press = async (key, code, windowsVirtualKeyCode, text) => {
    await send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", key, code, windowsVirtualKeyCode, text });
    await send("Input.dispatchKeyEvent", { type: "keyUp", key, code, windowsVirtualKeyCode });
  };
  return { js, goto, view, shot, send, click, press };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
// Chaque scénario est indépendant : l'échec de l'un n'empêche pas de juger les autres.
async function scenario(title, run) {
  try { await run(); } catch (e) { check(title, false, e.message); }
}

// Hauteur et coupure de chaque commande du bloc « Machine ».
const COMMANDS = `[...document.querySelectorAll('.points .cmdline')].map(b => { const c = b.querySelector('code'); return {
  id: b.id, open: b.getAttribute('aria-expanded') === 'true', height: c.getBoundingClientRect().height,
  cut: c.scrollHeight > c.clientHeight + 1, text: c.textContent }; })`;
// Ce qui entoure les commandes : les éléments qui sortent du bloc, sont rognés ou se chevauchent.
const MISPLACED = `(() => {
  const bad = [], box = document.querySelector('.points').getBoundingClientRect();
  const name = e => (e.id || e.className || e.tagName) + ' « ' + e.textContent.trim().slice(0, 30) + ' »';
  for (const group of document.querySelectorAll('.queue li, .points tbody tr')) {
    const parts = [...group.querySelectorAll('a, .what > span, .muted, .cmdline, .w, .since, .why')];
    parts.forEach((a, i) => {
      const r = a.getBoundingClientRect();
      if (r.left < box.left - 1 || r.right > box.right + 1) bad.push('hors du bloc : ' + name(a));
      if (!a.matches('.cmdline') && a.clientWidth && a.scrollWidth > a.clientWidth + 1) bad.push('rogné : ' + name(a));
      parts.slice(i + 1).forEach(b => {
        const s = b.getBoundingClientRect();
        if (!a.contains(b) && !b.contains(a) && Math.min(r.right, s.right) - Math.max(r.left, s.left) > 1 &&
          Math.min(r.bottom, s.bottom) - Math.max(r.top, s.top) > 1) bad.push('chevauchement : ' + name(a) + ' / ' + name(b));
      });
    });
  }
  return bad;
})()`;
// Inside the board: what sticks out of its card or column, is cut off, or overlaps something else. Overlaps are
// judged on what is drawn (lines of text, controls, marks), not on boxes: the icon of a card sits in the padding of
// its title, and the ::after that stretches a title link over its card is not an element.
const BOARD_MISPLACED = `(() => {
  const bad = [], drawn = [];
  const name = e => (e.id || e.className || e.tagName) + ' « ' + e.textContent.trim().slice(0, 30) + ' »';
  const out = (r, box) => r.left < box.left - 1 || r.right > box.right + 1 || r.top < box.top - 1 || r.bottom > box.bottom + 1;
  const cross = (r, s) => Math.min(r.right, s.right) - Math.max(r.left, s.left) > 1 && Math.min(r.bottom, s.bottom) - Math.max(r.top, s.top) > 1;
  const cols = [...document.querySelectorAll('.board .col')];
  for (const col of cols) {
    for (const e of col.querySelectorAll('*')) {
      if (!e.checkVisibility() || !e.getClientRects().length) continue;
      const frames = [col, e.parentElement.closest('.card')].filter(Boolean);
      for (const r of e.getClientRects()) if (frames.some(f => out(r, f.getBoundingClientRect()))) bad.push('dépasse : ' + name(e));
      if (e.clientWidth && e.scrollWidth > e.clientWidth + 1) bad.push('rogné : ' + name(e));
      if (e.matches('button, summary, textarea, .badge, .ic')) drawn.push([e, e.getBoundingClientRect()]);
      for (const n of e.childNodes) {
        if (n.nodeType !== Node.TEXT_NODE || !n.textContent.trim() || e.matches('textarea')) continue;
        const range = document.createRange();
        range.selectNodeContents(n);
        for (const r of range.getClientRects()) {
          if (frames.some(f => out(r, f.getBoundingClientRect()))) bad.push('texte qui dépasse : ' + name(e));
          drawn.push([e, r]);
        }
      }
    }
  }
  drawn.forEach(([a, r], i) => drawn.slice(i + 1).forEach(([b, s]) => {
    if (!a.contains(b) && !b.contains(a) && cross(r, s)) bad.push('chevauchement : ' + name(a) + ' / ' + name(b));
  }));
  for (const group of [cols, [...document.querySelectorAll('.board .card')]]) {
    group.forEach((a, i) => group.slice(i + 1).forEach(b => {
      if (cross(a.getBoundingClientRect(), b.getBoundingClientRect())) bad.push('chevauchement : ' + name(a) + ' / ' + name(b));
    }));
  }
  return [...new Set(bad)];
})()`;
// Commandes de plusieurs lignes dont la première, puis « … », ne tient pas dans la place laissée au texte.
const CLIPPED = `[...document.querySelectorAll('.points .cmdline code')].filter(c => c.textContent.includes('\\n')).filter(c => {
  const ctx = document.createElement('canvas').getContext('2d'), s = getComputedStyle(c);
  ctx.font = s.fontSize + ' ' + s.fontFamily;
  return c.clientWidth - parseFloat(s.paddingLeft) - parseFloat(s.paddingRight) < ctx.measureText(c.textContent.split('\\n')[0] + '…').width - 0.5;
}).map(c => c.parentElement.id)`;
// Gives the page a 15 px vertical scrollbar, whatever the default of this machine, and checks the room it leaves.
async function scrollbar(page, width) {
  await page.js(`document.head.appendChild(document.createElement('style')).textContent =
    'html { overflow-y: scroll } html::-webkit-scrollbar { width: 15px }'`);
  const room = await page.js("document.documentElement.clientWidth");
  check(`${width} px : la barre de défilement verticale prend 15 px`, room === width - 15, String(room));
}
const TABLE_TOP = "document.querySelector('.overview').getBoundingClientRect().top + window.scrollY";

try {
  const page = await open();

  await scenario("commandes coupées", async () => {
    for (const width of [420, 1280, 2532]) {
      await page.view(width);
      const tops = {};
      for (const size of ["300", "3000"]) {
        await state(size);
        await page.goto("/projets");
        const cmds = await page.js(COMMANDS);
        check(`${width} px, ${size} caractères : chaque commande repliée tient sur une ligne, coupée`,
          cmds.length >= 6 && cmds.every(c => c.height < 30 && c.cut), JSON.stringify(cmds.map(c => [Math.round(c.height), c.cut])));
        const bad = await page.js(MISPLACED);
        check(`${width} px, ${size} caractères : rien de rogné ni de chevauchant`, bad.length === 0, bad.slice(0, 4).join(" ; "));
        tops[size] = await page.js(TABLE_TOP);
      }
      check(`${width} px : le tableau des projets ne descend pas avec la longueur`, Math.abs(tops["300"] - tops["3000"]) <= 5,
        `${Math.round(tops["300"])} px puis ${Math.round(tops["3000"])} px`);
      await state("courtes");
      await page.goto("/projets");
      const short = await page.js(COMMANDS);
      const one = short.filter(c => !c.text.includes("\n")), two = short.filter(c => c.text.includes("\n"));
      check(`${width} px : une commande d'une ligne est entière`, one.length > 0 && one.every(c => !c.cut && c.height < 30), JSON.stringify(one));
      check(`${width} px : une commande de deux lignes est coupée à une`, two.length > 0 && two.every(c => c.cut && c.height < 30), JSON.stringify(two));
      // Une marge interne en bas d'un bloc coupé laisserait voir le haut de la ligne suivante.
      const pads = await page.js("[...document.querySelectorAll('.points .cmdline code')].map(c => getComputedStyle(c).paddingBottom)");
      check(`${width} px : rien de la ligne suivante ne dépasse sous une commande coupée`, pads.every(p => p === "0px"), [...new Set(pads)].join(" "));
      const clipped = await page.js(CLIPPED);
      check(`${width} px : la première ligne d'une commande de deux lignes n'est pas rognée`, clipped.length === 0, clipped.join(" "));
    }
  });

  await scenario("déplier et replier", async () => {
    await page.view(1280);
    const texts = await state("3000");
    await page.goto("/projets");
    const before = await page.js(COMMANDS);
    for (const prefix of ["cmd-bloquee-", "cmd-forcee-", "cmd-cours-", "cmd-attente-"]) {
      const target = before.find(c => c.id.startsWith(prefix));
      const find = async () => (await page.js(COMMANDS)).find(c => c.id === target.id);
      await page.click("#" + target.id);
      let c = await find();
      const expected = prefix === "cmd-attente-" ? texts.attente[0] : texts.cours[0];
      check(`${prefix} : un clic montre la commande entière`, c.open && !c.cut && c.height > 30 && c.text === expected,
        JSON.stringify([c.open, c.cut, c.height, c.text === expected]));
      if (prefix === "cmd-attente-") {
        const [w, room] = await page.js(`(() => { const b = document.getElementById('${target.id}'); return [b.getBoundingClientRect().width, b.parentElement.getBoundingClientRect().width]; })()`);
        check("une commande dépliée dans la file prend toute la largeur de sa ligne", w >= room - 1, `${w} sur ${room}`);
      }
      const others = (await page.js(COMMANDS)).filter(o => o.id !== target.id);
      check(`${prefix} : les autres restent repliées`, others.every(o => !o.open && o.height < 30));
      await page.click("#" + target.id);
      c = await find();
      check(`${prefix} : un second clic la replie`, !c.open && c.cut && c.height < 30);
    }
  });

  await scenario("au clavier", async () => {
    await page.view(1280);
    await state("3000");
    await page.goto("/projets");
    for (let i = 0; i < 30 && !(await page.js("document.activeElement.matches('.cmdline')")); i++) await page.press("Tab", "Tab", 9);
    const focus = await page.js(`(() => { const e = document.activeElement; const s = getComputedStyle(e);
      return { cmd: e.matches('.cmdline'), visible: e.matches(':focus-visible'), outline: s.outlineStyle + ' ' + s.outlineWidth }; })()`);
    check("Tab atteint une commande, au focus visible", focus.cmd && focus.visible && focus.outline === "solid 2px", JSON.stringify(focus));
    const open = () => page.js("document.activeElement.getAttribute('aria-expanded')");
    for (const [name, args] of [["Entrée", ["Enter", "Enter", 13, "\r"]], ["Espace", [" ", "Space", 32, " "]]]) {
      await page.press(...args);
      const first = await open();
      await page.press(...args);
      const second = await open();
      check(`${name} déplie puis replie`, first === "true" && second === "false", first + " puis " + second);
    }
  });

  await scenario("mise à jour automatique", async () => {
    await page.view(1280);
    await state("3000");
    await page.goto("/projets");
    const ids = (await page.js(COMMANDS)).map(c => c.id);
    const running = ids.find(i => i.startsWith("cmd-cours-"));
    const queued = ids.find(i => i.startsWith("cmd-attente-"));
    await page.click("#" + running);
    await page.click("#" + queued);
    const opened = async () => (await page.js(COMMANDS)).filter(c => c.open).map(c => c.id);
    // Chaque changement d'état fait relire la page : le témoin posé sur le contenu disparaît avec lui.
    const update = async name => {
      await page.js("document.querySelector('.points').setAttribute('data-temoin', '1')");
      await state(name);
      await until("mise à jour " + name, () => page.js("!document.querySelector('.points').hasAttribute('data-temoin')"));
    };
    await update("3000");
    check("après une mise à jour, les commandes dépliées le restent, les autres non",
      JSON.stringify(await opened()) === JSON.stringify([running, queued]), JSON.stringify(await opened()));
    await update("passage");
    const moved = queued.replace("cmd-attente-", "cmd-cours-");
    const now = (await page.js(COMMANDS)).find(c => c.id.startsWith(moved.split("-").slice(0, 3).join("-") + "-"));
    check("une commande passée de « En attente » à « En cours » est repliée", !!now && !now.open && now.height < 30, JSON.stringify(now?.open));
    check("la commande restée en cours est toujours dépliée", JSON.stringify(await opened()) === JSON.stringify([running]), JSON.stringify(await opened()));
  });

  await scenario("Kanban en pleine largeur", async () => {
    await state("courtes");
    for (const width of [420, 1280, 1600, 1860, 1891, 1920, 2532]) {
      await page.view(width);
      await page.goto("/projets/1");
      if (width === 1600) await scrollbar(page, width);
      const k = await page.js(`(() => { const b = document.querySelector('.board'), m = document.querySelector('main'), s = getComputedStyle(m);
        const inside = e => { const r = e.getBoundingClientRect(); return r.left >= 0 && r.right <= document.documentElement.clientWidth; };
        return { cols: [...b.children].map(c => c.getBoundingClientRect().width), board: b.getBoundingClientRect().width,
          room: document.documentElement.clientWidth - parseFloat(s.paddingLeft) - parseFloat(s.paddingRight),
          scroll: b.scrollWidth, client: b.clientWidth,
          over: document.documentElement.scrollWidth - document.documentElement.clientWidth,
          first: b.firstElementChild.dataset.step, last: b.lastElementChild.dataset.step,
          inside: inside(b.firstElementChild) && inside(b.lastElementChild) }; })()`);
      const min = Math.min(...k.cols), max = Math.max(...k.cols);
      check(`${width} px : 8 colonnes égales d'au moins 180 px`, k.cols.length === 8 && min >= 179.9 && max - min < 0.5, `${k.cols.length} colonnes, ${min} à ${max}`);
      check(`${width} px : le tableau occupe toute la largeur`, Math.abs(k.board - k.room) <= 1, `${k.board} sur ${k.room}`);
      if (width >= 1600) check(`${width} px : les 8 colonnes sont visibles, sans défilement horizontal`,
        k.scroll <= k.client && k.over <= 0 && k.first === "propositions" && k.last === "termine" && k.inside, JSON.stringify([k.scroll, k.client, k.over, k.first, k.last, k.inside]));
      if (width === 2532) check("2532 px : au moins 280 px par colonne, sans défilement", min >= 280 && k.scroll <= k.client, `${min} px, ${k.scroll}/${k.client}`);
      if (width <= 1280) {
        const end = await page.js(`(() => { const b = document.querySelector('.board'); b.scrollLeft = b.scrollWidth; window.scrollTo(9999, 0);
          return { left: b.scrollLeft, over: b.lastElementChild.getBoundingClientRect().right - b.getBoundingClientRect().right,
            step: b.lastElementChild.dataset.step, page: window.scrollX }; })()`);
        check(`${width} px : le tableau défile jusqu'à « Terminé », pas la page`,
          end.left > 0 && end.step === "termine" && end.over <= 1 && end.page === 0, JSON.stringify(end));
      }
    }
  });

  await scenario("contenu des cartes à 1600 px", async () => {
    await state("courtes");
    for (const theme of ["light", "dark"]) {
      await page.view(1600, theme);
      await page.goto("/projets/1");
      await scrollbar(page, 1600);
      await page.js("document.querySelectorAll('.card-actions details').forEach(d => d.open = true)");
      const seen = await page.js(`(() => { const col = s => document.querySelector('.col[data-step="' + s + '"]');
        const long = e => !!e && e.textContent.includes('InternationalisationDuTableau') && !!e.querySelector('.badge.prio') && !!e.querySelector('.kind.bug');
        const card = s => [...col(s).querySelectorAll('.card')].find(long);
        const prop = card('propositions'), integ = card('integration');
        return { longTitles: !!prop && !!integ && !!card('developpement'),
          proposition: !!prop && [...prop.querySelectorAll('button, summary, textarea')].filter(e => e.checkVisibility()).map(e => e.textContent.trim() || e.tagName).join('|'),
          pr: !!integ && integ.querySelector('.st').textContent.replace(/\\s+/g, ' ').trim(),
          count: col('developpement').querySelector('h2 .count')?.textContent,
          all: col('termine').querySelector('a.all')?.textContent }; })()`);
      check(`1600 px, ${theme} : tous les cas de cartes sont à l'écran`,
        seen.longTitles && seen.proposition === "Valider|Rejeter…|TEXTAREA|Confirmer le rejet" &&
        seen.pr.includes("à fusionner à la main") && seen.pr.includes("PR #1234 ↗") && Number(seen.count) > 0 && /^Voir les \d+ terminés →$/.test(seen.all), JSON.stringify(seen));
      const bad = await page.js(BOARD_MISPLACED);
      check(`1600 px, ${theme} : rien ne dépasse, n'est rogné ni ne se chevauche dans le tableau`, bad.length === 0, bad.slice(0, 4).join(" ; "));
      await page.shot(`tableau-cartes-1600-${theme}`);
    }
  });

  // The ticket number of each card, at the narrowest column width, with four digits. An hourglass is added to the
  // PRIO cards that have none, so that the number is also judged next to both marks.
  await scenario("numéro des cartes", async () => {
    await state("courtes");
    for (const width of [1280, 390]) {
      for (const theme of ["light", "dark"]) {
        const at = `numéro, ${width} px, ${theme}`;
        await page.view(width, theme);
        await page.goto("/projets/1");
        const seen = await page.js(`(() => { const cards = [...document.querySelectorAll('.board .card')];
          document.querySelectorAll('.card .num').forEach(n => n.textContent = '#1234');
          document.querySelectorAll('.card.prio:not(.proposition)').forEach(c => { if (c.querySelector('.ic')) return;
            const i = document.createElement('span'); i.className = 'ic queue'; i.textContent = '⏳'; c.querySelector('.t').after(i); });
          return { hourglass: document.querySelectorAll('.card.prio .ic').length, cards: cards.map(c => {
            const t = c.querySelector('.t'), n = t.querySelector('.num');
            if (!n) return null;
            const r = n.getBoundingClientRect(), s = getComputedStyle(n), title = getComputedStyle(t);
            const height = c.getBoundingClientRect().height;
            n.style.display = 'none';
            const without = c.getBoundingClientRect().height;
            n.style.display = '';
            return { lines: n.getClientRects().length, left: r.left - c.getBoundingClientRect().left - c.clientLeft,
              top: r.top - t.getBoundingClientRect().top, size: parseFloat(s.fontSize), titleSize: parseFloat(title.fontSize),
              line: parseFloat(title.lineHeight), look: [s.fontSize, s.fontWeight, s.color].join(' '), color: s.color,
              titleColor: title.color, grown: height - without }; }) }; })()`);
        const cards = seen.cards.filter(Boolean);
        check(`${at} : chaque carte a un numéro`, cards.length > 0 && cards.length === seen.cards.length, `${cards.length} sur ${seen.cards.length}`);
        check(`${at} : des cartes portent PRIO et le sablier`, seen.hourglass > 0, String(seen.hourglass));
        check(`${at} : le numéro tient sur une ligne`, cards.every(c => c.lines === 1), JSON.stringify(cards.map(c => c.lines)));
        const lefts = cards.map(c => c.left);
        check(`${at} : le numéro est au même endroit, sur la première ligne`,
          Math.max(...lefts) - Math.min(...lefts) <= 3 && cards.every(c => c.top > -1 && c.top < c.line / 2),
          JSON.stringify(cards.map(c => [c.left, c.top])));
        const looks = [...new Set(cards.map(c => c.look))];
        check(`${at} : même apparence partout, plus discrète que le titre`,
          looks.length === 1 && cards.every(c => c.size < c.titleSize && c.color !== c.titleColor), looks.join(" | "));
        check(`${at} : la carte gagne au plus une ligne de titre`, cards.every(c => c.grown >= -0.5 && c.grown <= c.line + 0.5),
          JSON.stringify(cards.map(c => c.grown)));
        const bad = await page.js(BOARD_MISPLACED);
        check(`${at} : rien ne dépasse, n'est rogné ni ne se chevauche dans le tableau`, bad.length === 0, bad.slice(0, 4).join(" ; "));
        await page.shot(`numero-${width}-${theme}`);
      }
    }
  });

  await scenario("Kanban à 7 colonnes", async () => {
    for (const width of [1600, 1920]) {
      await page.view(width);
      await page.goto("/projets/2");
      if (width === 1600) await scrollbar(page, width);
      const k = await page.js(`(() => { const b = document.querySelector('.board'), m = document.querySelector('main'), s = getComputedStyle(m);
        return { cols: [...b.children].map(c => c.getBoundingClientRect().width), board: b.getBoundingClientRect().width,
          room: document.documentElement.clientWidth - parseFloat(s.paddingLeft) - parseFloat(s.paddingRight),
          scroll: b.scrollWidth, client: b.clientWidth, over: document.documentElement.scrollWidth - document.documentElement.clientWidth }; })()`);
      check(`${width} px, sans « Propositions » : 7 colonnes égales, pleine largeur, sans défilement`,
        k.cols.length === 7 && Math.max(...k.cols) - Math.min(...k.cols) < 0.5 && Math.abs(k.board - k.room) <= 1 && k.scroll <= k.client && k.over <= 0, JSON.stringify(k));
    }
  });

  await scenario("les autres pages gardent leur largeur", async () => {
    await page.view(2532);
    for (const path of ["/projets", "/a-traiter", "/mesures", "/tickets/1", "/tickets/1/journal", "/reglages"]) {
      await page.goto(path);
      const width = await page.js("document.querySelector('main').getBoundingClientRect().width");
      check(`${path} : 1376 px de large à 2532 px`, Math.abs(width - 1376) < 1, String(width));
    }
  });

  await scenario("largeurs et thèmes", async () => {
    for (const width of [420, 1280, 2532]) {
      for (const theme of ["light", "dark"]) {
        await page.view(width, theme);
        for (const [name, path, cas] of [["projets", "/projets", "3000"], ["projets-courtes", "/projets", "courtes"], ["kanban", "/projets/1", "courtes"]]) {
          await state(cas);
          await page.goto(path);
          const over = await page.js("document.documentElement.scrollWidth - document.documentElement.clientWidth");
          check(`${width} px, ${theme}, ${name} : rien ne dépasse de la fenêtre`, over <= 0, over + " px");
          if (path === "/projets") {
            const bad = await page.js(MISPLACED);
            check(`${width} px, ${theme}, ${name} : aucun chevauchement`, bad.length === 0, bad.slice(0, 4).join(" ; "));
          }
          await page.shot(`${name}-${width}-${theme}`);
        }
      }
    }
    await state("3000");
    await page.view(1280);
    await page.goto("/projets");
    await page.click("[id^=cmd-attente-]");
    await page.shot("projets-depliee-1280-light");
  });

  // The tab row of a ticket sheet: no vertical scrolling, and nothing clipped (active underline, focus outline).
  await scenario("onglets de la fiche", async () => {
    // Visible area of the row (its padding box) and the given tab, in viewport coordinates.
    const BOXES = tab => `(() => { const n = document.querySelector('.tabs'), e = ${tab}, s = getComputedStyle(e),
      nr = n.getBoundingClientRect(), r = e.getBoundingClientRect(), left = nr.left + n.clientLeft, top = nr.top + n.clientTop;
      const probe = document.body.appendChild(document.createElement('span'));
      probe.style.color = 'var(--accent)';
      const accent = getComputedStyle(probe).color;
      probe.remove();
      return { row: { left, top, right: left + n.clientWidth, bottom: top + n.clientHeight },
        tab: { left: r.left, top: r.top, right: r.right, bottom: r.bottom }, key: e.textContent.trim(),
        border: s.borderBottomWidth + ' ' + s.borderBottomStyle, color: s.borderBottomColor, accent,
        visible: e.matches(':focus-visible'), outline: s.outlineStyle,
        reach: parseFloat(s.outlineOffset) + parseFloat(s.outlineWidth) }; })()`;
    // Whether the tab, grown by reach pixels, fits in the row: 1 px of slack in width, less than 0.5 px in height.
    const fits = (b, reach = 0) => b.tab.left - reach >= b.row.left - 1 && b.tab.right + reach <= b.row.right + 1 &&
      b.tab.top - reach > b.row.top - 0.5 && b.tab.bottom + reach < b.row.bottom + 0.5;
    const boxes = b => JSON.stringify([b.key, b.row, b.tab, b.reach]);
    for (const [width, height] of [[1280, 900], [390, 844]]) {
      for (const theme of ["light", "dark"]) {
        const at = `onglets, ${width} px, ${theme}`;
        await page.view(width, theme, height);
        await page.goto("/tickets/6");
        const count = await page.js("document.querySelectorAll('.tabs a.tab').length");
        check(`${at} : six onglets cliquables`, count === 6, String(count));
        const row = await page.js(`(() => { const n = document.querySelector('.tabs'); n.scrollTop = 99;
          return { bar: n.offsetWidth - n.clientWidth, scroll: n.scrollHeight, client: n.clientHeight, top: n.scrollTop,
            wide: n.scrollWidth, room: n.clientWidth }; })()`);
        check(`${at} : aucune barre verticale`, row.bar === 0, row.bar + " px");
        check(`${at} : aucun défilement vertical`, row.scroll <= row.client && row.top === 0, JSON.stringify(row));
        if (width === 390) {
          check(`${at} : les onglets défilent en largeur`, row.wide > row.room, `${row.wide} sur ${row.room}`);
          await page.js("(n => n.scrollLeft = n.scrollWidth)(document.querySelector('.tabs'))");
          const end = await page.js(BOXES("n.lastElementChild"));
          check(`${at} : le dernier onglet arrive entier à l'écran`, end.tab.left >= end.row.left - 1 && end.tab.right <= end.row.right + 1, boxes(end));
          const over = await page.js("document.documentElement.scrollWidth - document.documentElement.clientWidth");
          check(`${at} : la page ne dépasse pas en largeur`, over <= 0, over + " px");
        }
        await page.js("document.querySelector('.tabs .tab.on').scrollIntoView({ block: 'nearest', inline: 'nearest' })");
        const on = await page.js(BOXES("n.querySelector('.tab.on')"));
        check(`${at} : le trait de l'onglet actif est entier`, on.border === "2px solid" && on.color === on.accent && fits(on),
          JSON.stringify([on.border, on.color, on.accent]) + " " + boxes(on));

        await page.goto("/tickets/6");
        const focused = () => page.js("document.activeElement.matches('.tabs a.tab')");
        for (let i = 0; i < 40 && !(await focused()); i++) await page.press("Tab", "Tab", 9);
        for (const [rank, presses] of [["premier", 0], ["dernier", 5]]) {
          for (let i = 0; i < presses; i++) await page.press("Tab", "Tab", 9);
          const expected = rank === "premier" ? "n.firstElementChild" : "n.lastElementChild";
          const f = await page.js(BOXES("document.activeElement"));
          const reached = await page.js(`document.activeElement === (n => ${expected})(document.querySelector('.tabs'))`);
          check(`${at} : Tab atteint le ${rank} onglet, au focus visible`, reached && f.visible && f.outline === "solid", boxes(f));
          check(`${at} : le contour du ${rank} onglet est entier`, fits(f, f.reach), boxes(f));
          await page.shot(`onglets-${rank}-${width}-${theme}`);
        }

        // Every tab, both ways: a tab that is only partly on screen must be brought in whole when focused.
        await page.goto("/tickets/6");
        for (let i = 0; i < 40 && !(await focused()); i++) await page.press("Tab", "Tab", 9);
        const clipped = [];
        const inspect = async way => {
          const f = await page.js(BOXES("document.activeElement"));
          if (!f.visible || !fits(f, f.reach)) clipped.push(`${way} ${boxes(f)}`);
        };
        await inspect("Tab");
        for (let i = 1; i < 6; i++) {
          await page.press("Tab", "Tab", 9);
          await inspect("Tab");
        }
        for (let i = 1; i < 6; i++) {
          // modifiers: 8 is Shift.
          for (const type of ["rawKeyDown", "keyUp"]) {
            await page.send("Input.dispatchKeyEvent", { type, key: "Tab", code: "Tab", windowsVirtualKeyCode: 9, modifiers: 8 });
          }
          await inspect("Maj+Tab");
        }
        check(`${at} : le contour de chaque onglet est entier, avec Tab et Maj+Tab`, clipped.length === 0, clipped.join(" ; "));
      }
    }
  });
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
