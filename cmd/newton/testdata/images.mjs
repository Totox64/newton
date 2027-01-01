// The full-window view of a ticket's images in a real Chrome: opening, closing, carousel, keyboard, live update and
// usage beacons. No dependency (Node 22 or later). Run by TestImagesInBrowser, which serves Newton and the images.
//   node images.mjs <Newton URL> <driver URL> <Chrome> <ticket with three blocks> <proposal> <ticket with folded captures> [screenshots dir]
// Exit code: 0 all good, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, control, chrome, full, proposal, grouped, shots] = process.argv.slice(2);
if (typeof WebSocket === "undefined") { console.log("Node sans WebSocket intégré"); process.exit(77); }
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function until(what, test, ms = 20000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(150)) if (await test()) return;
  throw new Error("attente dépassée : " + what);
}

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
    const r = await send("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
    if (r.result?.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || expr);
    return r.result?.result?.value;
  };
  const goto = async path => {
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.pathname + location.search === '${path}'`));
    await js(`Promise.all([...document.images].map(i => { i.loading = 'eager'; return i.decode().catch(() => {}); }))`);
  };
  const view = (width, theme = "light", height = 700) => Promise.all([
    send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false }),
    send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] }),
  ]);
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", {});
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  // A real mouse click at a point of the window. modifiers: 2 is Ctrl.
  const clickAt = async (x, y, modifiers = 0) => {
    for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, x, y, modifiers, button: "left", clickCount: 1 });
  };
  // Clicks in the middle of an element, scrolled into the window first if needed. element is a JS expression.
  const click = async (element, modifiers) => {
    const at = await js(`(() => { const e = ${element}; const b = e.getBoundingClientRect();
      if (b.top < 80 || b.bottom > innerHeight) e.scrollIntoView({ block: 'center' });
      const r = e.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`);
    await clickAt(at.x, at.y, modifiers);
  };
  const KEYS = { Escape: ["Escape", 27], Tab: ["Tab", 9], Enter: ["Enter", 13, "\r"], ArrowLeft: ["ArrowLeft", 37], ArrowRight: ["ArrowRight", 39] };
  const press = async key => {
    const [code, windowsVirtualKeyCode, text] = KEYS[key];
    await send("Input.dispatchKeyEvent", { type: text ? "keyDown" : "rawKeyDown", key, code, windowsVirtualKeyCode, text });
    await send("Input.dispatchKeyEvent", { type: "keyUp", key, code, windowsVirtualKeyCode });
  };
  const pages = async () => (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).filter(t => t.type === "page").map(t => t.id);
  const tabs = async () => (await pages()).length;
  // Closes the tabs opened since pages() gave kept, and brings this one back to the front.
  const closeNew = async kept => {
    for (const id of await pages()) if (!kept.includes(id)) await fetch(`http://127.0.0.1:${port}/json/close/${id}`);
    await until("fermeture des nouveaux onglets", async () => (await tabs()) === kept.length, 3000);
    await send("Page.bringToFront");
  };
  return { js, goto, view, shot, send, click, clickAt, press, tabs, pages, closeNew };
}

let failed = 0;
function check(name, pass, detail = "") {
  if (!pass) failed++;
  console.log((pass ? "ok    " : "ÉCHEC ") + name + (detail ? " — " + detail : ""));
}
async function scenario(title, run) {
  try { await run(); } catch (e) { check(title, false, e.message); }
}
const same = (name, got, want) => check(name, JSON.stringify(got) === JSON.stringify(want), JSON.stringify(got));
const openings = async (path = "") => Number(await (await fetch(control + "/" + path)).text());

// The thumbnails of the three blocks, as JS expressions.
const USER = i => `document.querySelectorAll('.pj .shots a')[${i}]`;
const AGENT = i => `document.querySelectorAll('h2 + .shots a')[${i}]`;
const AUDITOR = `document.querySelector('.proof a')`;
const userNames = ["a-haute.png", "b-large.png", "bug #12.png"];
const long = "03-une-capture-au-nom-" + "vraiment-".repeat(14) + "long.png";
const agentNames = ["01-haute.png", "02-large.png", long, "04-petite.png", "05-ecran.png", "bug #12.png"];

// A link written in the text of the recette, by the name of its piece.
const LINK = name => `[...document.querySelectorAll('.prose a.piece')].find(a => a.textContent === '${name}')`;

// What the full-window view shows, or null when it is closed.
const VIEW = `(() => { const d = document.querySelector('dialog.lightbox'); if (!d || !d.open) return null;
  const buttons = [...d.querySelectorAll('.lb-nav button')].filter(b => b.offsetParent);
  return { name: d.querySelector('.lb-name').textContent, pos: d.querySelector('.lb-pos').textContent,
    file: decodeURIComponent(d.querySelector('img').getAttribute('src').split('/').pop()), nav: buttons.map(b => b.getAttribute('aria-label')) }; })()`;
// Geometry of the open view: the whole image in the window, its proportions kept, nothing wider than the window.
const FIT = `(async () => { const d = document.querySelector('dialog.lightbox'), i = d.querySelector('img'); await i.decode();
  const r = i.getBoundingClientRect(), bad = [];
  const head = d.querySelector('.lb-h').getBoundingClientRect(), nav = d.querySelector('.lb-nav').getBoundingClientRect();
  if (r.left < -0.5 || r.top < -0.5 || r.right > innerWidth + 0.5 || r.bottom > innerHeight + 0.5) bad.push('image hors de la fenêtre');
  if (!(r.width > 0 && r.height > 0)) bad.push('image vide');
  if (Math.abs(r.width / r.height - i.naturalWidth / i.naturalHeight) > 0.02 * i.naturalWidth / i.naturalHeight) bad.push('déformée');
  if (r.width > i.naturalWidth + 0.5) bad.push('agrandie');
  if (r.top < head.bottom - 0.5 || (nav.height && r.bottom > nav.top + 0.5)) bad.push('recouverte');
  if (getComputedStyle(i).objectFit !== 'fill') bad.push('object-fit');
  if (document.documentElement.scrollWidth > innerWidth || d.scrollWidth > d.clientWidth || d.scrollHeight > d.clientHeight) bad.push('défilement');
  for (const b of d.querySelectorAll('button')) { if (!b.offsetParent) continue; const s = b.getBoundingClientRect();
    if (s.left < 0 || s.right > innerWidth || s.top < 0 || s.bottom > innerHeight) bad.push('bouton hors de la fenêtre : ' + b.textContent); }
  const full = d.getBoundingClientRect();
  if (full.width < innerWidth - 0.5 || full.height < innerHeight - 0.5) bad.push('pas sur toute la fenêtre');
  return bad; })()`;
// What must be unchanged after closing: scrolling, unfolded parts, focus on the clicked thumbnail.
const PAGE = `({ y: Math.round(scrollY), url: location.href, open: [...document.querySelectorAll('main details')].map(d => d.open) })`;
const UNFOLD = `document.querySelectorAll('main details.request, main details.lire').forEach(d => d.open = true)`;

let page;
try {
  page = await open();
  const view = () => page.js(VIEW);
  const close = async () => { await page.press("Escape"); await until("fermeture", async () => (await view()) === null, 3000); };
  const fiche = `/tickets/${full}?partie=recette`;
  const inbox = `/a-traiter?ticket=${full}`;

  await scenario("ouvrir et fermer", async () => {
    for (const width of [1200, 420]) {
      await page.view(width);
      for (const [screen, path, blocks] of [["fiche", fiche, [[USER, userNames], [AGENT, agentNames]]], ["à traiter", inbox, [[AGENT, agentNames]]]]) {
        await page.goto(path);
        await page.js(UNFOLD);
        const tabsBefore = await page.tabs();
        const all = blocks.flatMap(([thumb, names]) => names.map((n, i) => [thumb(i), n]));
        if (screen === "fiche") all.push([AUDITOR, "capture.png"]);
        for (const [thumb, name] of all) {
          const what = `${width} px, ${screen}, ${name.slice(0, 20)}`;
          await page.click(thumb);
          const v = await view();
          check(`${what} : un clic ouvre l'image dans la page`, !!v && v.name === name && v.file === name, JSON.stringify(v));
          same(`${what} : entière, sans déformation ni défilement`, await page.js(FIT), []);
          await close();
        }
        check(`${width} px, ${screen} : aucun nouvel onglet, même adresse`,
          (await page.tabs()) === tabsBefore && (await page.js("location.pathname + location.search")) === path);
        const ways = {
          "le bouton Fermer": () => page.click("document.querySelector('.lightbox [data-modal-close]')"),
          "Échap": () => page.press("Escape"),
          "un clic sur le fond": () => page.clickAt(4, 350),
          "un clic à côté de l'image": async () => {
            const at = await page.js(`(() => { const r = document.querySelector('.lightbox img').getBoundingClientRect(); return { x: r.right + 6, y: r.top + r.height / 2 }; })()`);
            await page.clickAt(at.x, at.y);
          },
        };
        for (const [way, act] of Object.entries(ways)) {
          const thumb = AGENT(0); // the tall image leaves room on its sides
          await page.js(`${thumb}.scrollIntoView({ block: 'center' })`);
          const before = await page.js(PAGE);
          await page.click(thumb);
          await page.click("document.querySelector('.lightbox img')");
          check(`${width} px, ${screen} : un clic sur l'image ne ferme pas`, !!(await view()));
          await act();
          await until("fermeture par " + way, async () => (await view()) === null, 3000);
          await sleep(100);
          same(`${width} px, ${screen}, ${way} : page dans le même état`, await page.js(PAGE), before);
          check(`${width} px, ${screen}, ${way} : focus sur la vignette`, await page.js(`document.activeElement === ${thumb}`));
        }
      }
      await page.goto(`/a-traiter?ticket=${proposal}`);
      await page.click(AUDITOR);
      const v = await view();
      check(`${width} px, à traiter : la capture de l'Auditeur s'ouvre, sans Précédente ni Suivante`,
        !!v && v.pos === "1 / 1" && v.nav.length === 0, JSON.stringify(v));
      same(`${width} px, à traiter, Auditeur : entière dans la fenêtre`, await page.js(FIT), []);
      await page.press("ArrowRight");
      same(`${width} px : les flèches sont sans effet sur une image seule`, await view(), v);
      await close();
    }
    await page.view(1200);
    await page.goto(fiche);
    await page.js(UNFOLD);
    await page.click(AGENT(0), 2);
    await sleep(500);
    check("Ctrl + clic n'ouvre pas la vue en grand", (await view()) === null);
  });

  await scenario("carrousel et clavier", async () => {
    await page.view(1200);
    await page.goto(fiche);
    await page.js(UNFOLD);
    const prev = "document.querySelector('.lightbox .lb-prev')", next = "document.querySelector('.lightbox .lb-next')";
    const tabTo = async label => {
      for (let i = 0; i < 6 && (await page.js("document.activeElement.getAttribute('aria-label')")) !== label; i++) await page.press("Tab");
      same("Tab atteint « " + label + " »", await page.js("document.activeElement.getAttribute('aria-label')"), label);
    };
    const ways = {
      "boutons": [() => page.click(next), () => page.click(prev)],
      "flèches": [() => page.press("ArrowRight"), () => page.press("ArrowLeft")],
      "Tab puis Entrée": [async () => { await tabTo("Image suivante"); await page.press("Enter"); }, async () => { await tabTo("Image précédente"); await page.press("Enter"); }],
    };
    for (const [block, thumb, names] of [["pièces jointes", USER, userNames], ["captures", AGENT, agentNames]]) {
      for (const [way, [forward, back]] of Object.entries(ways)) {
        await page.click(thumb(0));
        const n = names.length;
        const step = i => ({ name: names[i], pos: `${i + 1} / ${n}`, file: names[i], nav: ["Image précédente", "Image suivante"] });
        const seen = [await view()], want = [step(0)];
        for (let k = 1; k <= n; k++) { await forward(); seen.push(await view()); want.push(step(k % n)); }
        for (let k = 1; k <= n; k++) { await back(); seen.push(await view()); want.push(step((n - k) % n)); }
        same(`${block}, ${way} : tout le bloc dans les deux sens, en bouclant, sans image d'un autre bloc`, seen, want);
        await close();
      }
    }
    check("la vue et sa position ont un nom pour le lecteur d'écran", await page.js(
      `(() => { const d = document.querySelector('.lightbox'); const t = document.getElementById(d.getAttribute('aria-labelledby'));
        return t.getAttribute('aria-live') === 'polite' && t.contains(d.querySelector('.lb-pos')) && d.querySelector('[data-modal-close]').getAttribute('aria-label') === 'Fermer'; })()`));
  });

  // Before the live update, which replaces the text of the recette.
  await scenario("liens du texte", async () => {
    await page.view(1200);
    for (const [screen, path, code] of [["fiche", fiche, "fiche"], ["à traiter", inbox, "a_traiter"]]) {
      await page.goto(path);
      await page.js(UNFOLD);
      await sleep(300);
      const kept = await page.pages(), tabsBefore = kept.length;
      const screens = async () => (await (await fetch(control + "/screens")).text()).split(" ").filter(Boolean);
      const counted = async (what, act) => {
        const before = (await screens()).length;
        await act();
        await until("balise d'ouverture", async () => (await screens()).length > before, 3000);
        await sleep(300);
        same(`${screen}, ${what} : une ouverture comptée, sur cet écran`, (await screens()).slice(before), [code]);
      };
      same(`${screen} : les noms de pièces sont des liens`, await page.js(`[...document.querySelectorAll('.prose a.piece')].map(a => a.textContent)`),
        ["04-petite.png", "bug #12.png", "cahier.txt"]);
      for (const name of ["04-petite.png", "bug #12.png"]) {
        const link = LINK(name);
        await counted(name, () => page.click(link));
        const v = await view();
        same(`${screen}, ${name} : l'image citée seule, sans compteur ni boutons`, v, { name, pos: "", file: name, nav: [] });
        for (const key of ["ArrowRight", "ArrowLeft"]) await page.press(key);
        same(`${screen}, ${name} : les flèches sont sans effet`, await view(), v);
        await close();
      }
      const link = LINK("04-petite.png");
      const ways = {
        "le bouton Fermer": () => page.click("document.querySelector('.lightbox [data-modal-close]')"),
        "Échap": () => page.press("Escape"),
        "un clic hors de l'image": () => page.clickAt(4, 350),
      };
      for (const [way, act] of Object.entries(ways)) {
        await page.js(`${link}.scrollIntoView({ block: 'center' })`);
        const before = await page.js(PAGE);
        await page.click(link);
        check(`${screen}, ${way} : la vue est ouverte`, !!(await view()));
        await act();
        await until("fermeture par " + way, async () => (await view()) === null, 3000);
        await sleep(100);
        same(`${screen}, ${way} : page dans le même état`, await page.js(PAGE), before);
        check(`${screen}, ${way} : focus sur le lien`, await page.js(`document.activeElement === ${link}`));
      }
      await page.press("Tab");
      check(`${screen} : Tab passe au lien suivant`, await page.js(`document.activeElement === ${LINK("bug #12.png")}`));
      await counted("Entrée", () => page.press("Enter"));
      check(`${screen} : Entrée ouvre la vue`, (await view())?.file === "bug #12.png");
      await close();
      check(`${screen} : aucun nouvel onglet, même adresse`,
        (await page.tabs()) === tabsBefore && (await page.js("location.pathname + location.search")) === path);

      for (const [what, element, modifiers] of [["Ctrl + clic sur une image", link, 2], ["un fichier non image", LINK("cahier.txt"), 0]]) {
        await counted(what, () => page.click(element, modifiers));
        await until("nouvel onglet : " + screen + ", " + what, async () => (await page.tabs()) === tabsBefore + 1, 3000);
        check(`${screen}, ${what} : nouvel onglet, sans vue en grand, même adresse`,
          (await view()) === null && (await page.js("location.pathname + location.search")) === path);
        await page.closeNew(kept);
      }
    }
    for (const width of [1200, 420]) {
      for (const theme of ["light", "dark"]) {
        await page.view(width, theme);
        await page.goto(fiche);
        await page.js(`${LINK("04-petite.png")}.scrollIntoView({ block: 'center' })`);
        await page.shot(`liens-${width}-${theme}`);
        await page.click(LINK("04-petite.png"));
        await page.js("document.querySelector('.lightbox img').decode()");
        await page.shot(`vue-lien-${width}-${theme}`);
        await close();
      }
    }
  });

  await scenario("mise à jour en direct et mesures d'usage", async () => {
    await page.view(1200);
    await page.goto(fiche);
    await page.js(UNFOLD);
    await sleep(300);
    const before = await openings();
    await page.click(AGENT(1));
    await until("balise d'ouverture", async () => (await openings()) > before, 3000);
    await page.press("ArrowRight");
    await page.press("ArrowLeft");
    await page.click("document.querySelector('.lightbox .lb-next')");
    await sleep(300);
    same("une seule ouverture comptée, aucune de plus en naviguant", (await openings()) - before, 1);
    const shown = await view();
    await openings("change");
    await sleep(4600);
    same("après une modification du ticket, la vue reste ouverte sur la même image", await view(), shown);
    check("le contenu attend la fermeture", await page.js("!document.querySelector('main').textContent.includes('Recette modifiée')"));
    await close();
    await until("la page montre la modification", () => page.js("document.querySelector('main').textContent.includes('Recette modifiée')"), 8000);
    check("après fermeture, la page montre la modification", true);
    await page.js(UNFOLD);
    await page.click(AGENT(0));
    check("la vue s'ouvre encore après une mise à jour en direct", !!(await view()));
    await close();
  });

  await scenario("captures", async () => {
    for (const width of [1200, 420]) {
      for (const theme of ["light", "dark"]) {
        await page.view(width, theme);
        await page.goto(fiche);
        await page.js(UNFOLD);
        await page.shot(`fiche-${width}-${theme}`);
        for (const [name, thumb] of [["haute", AGENT(0)], ["nom-long", AGENT(2)], ["large", USER(1)], ["seule", AUDITOR]]) {
          await page.click(thumb);
          await page.js("document.querySelector('.lightbox img').decode()");
          await page.shot(`vue-${name}-${width}-${theme}`);
          await close();
        }
      }
    }
  });

  await scenario("captures citées et autres captures", async () => {
    const CITED = i => `document.querySelectorAll('h2 + .shots a')[${i}]`;
    const OTHER = i => `document.querySelectorAll('.more-shots .shots a')[${i}]`;
    const SUMMARY = "document.querySelector('.more-shots summary')";
    const citedNames = ["01-preuve.png", "critere-2-a.png", "critere-2-b.png"];
    const otherNames = ["etape-1.png", "etape-2.png", "etape-3.png", "etape-4-" + long.slice(3)];
    const fold = () => page.js(`(() => { const d = document.querySelector('.more-shots'); return { open: d.open, label: d.querySelector('summary').textContent,
      visible: [...d.querySelectorAll('img')].filter(i => i.checkVisibility()).length }; })()`);
    const closed = { open: false, label: "4 autres captures", visible: 0 }, opened = { open: true, label: "4 autres captures", visible: 4 };
    const fiche = `/tickets/${grouped}?partie=recette`;
    const screens = [["fiche", fiche], ["à traiter", `/a-traiter?ticket=${grouped}`]];
    const prev = "document.querySelector('.lightbox .lb-prev')", next = "document.querySelector('.lightbox .lb-next')";
    const ways = {
      "boutons": [() => page.click(next), () => page.click(prev)],
      "flèches": [() => page.press("ArrowRight"), () => page.press("ArrowLeft")],
    };
    for (const [screen, path] of screens) {
      await page.view(1200);
      await page.goto(path);
      same(`${screen} : le bloc arrive replié`, await fold(), closed);
      same(`${screen} : les captures citées sont visibles`, await page.js(
        `[...document.querySelectorAll('h2 + .shots img')].filter(i => i.checkVisibility()).map(i => i.alt)`), citedNames.map(n => "Capture " + n));
      await page.click(SUMMARY);
      same(`${screen} : un clic déplie`, await fold(), opened);
      same(`${screen} : les vignettes dépliées ont leur nom`, await page.js(
        `[...document.querySelectorAll('.more-shots figcaption')].map(c => c.textContent)`), otherNames);
      await page.click(SUMMARY);
      same(`${screen} : un clic replie`, await fold(), closed);
      await page.js(`${SUMMARY}.focus()`);
      await page.press("Enter");
      same(`${screen} : Entrée déplie`, await fold(), opened);
      await page.press("Enter");
      same(`${screen} : Entrée replie`, await fold(), closed);
      await page.click(SUMMARY);
      await page.js(`Promise.all([...document.images].map(i => { i.loading = 'eager'; return i.decode().catch(() => {}); }))`);
      for (const [group, thumb, names] of [["citées", CITED, citedNames], ["autres", OTHER, otherNames]]) {
        for (const [way, [forward, back]] of Object.entries(ways)) {
          await page.click(thumb(0));
          const n = names.length;
          const step = i => ({ name: names[i], pos: `${i + 1} / ${n}`, file: names[i], nav: ["Image précédente", "Image suivante"] });
          const seen = [await view()], want = [step(0)];
          for (let k = 1; k <= n; k++) { await forward(); seen.push(await view()); want.push(step(k % n)); }
          for (let k = 1; k <= n; k++) { await back(); seen.push(await view()); want.push(step((n - k) % n)); }
          same(`${screen}, ${group}, ${way} : le seul groupe, dans les deux sens, en bouclant`, seen, want);
          await close();
        }
      }
      await page.click(LINK("01-preuve.png"));
      same(`${screen} : le nom écrit dans le texte ouvre l'image seule`, await view(),
        { name: "01-preuve.png", pos: "", file: "01-preuve.png", nav: [] });
      await close();
    }
    for (const width of [1200, 390]) {
      for (const theme of ["light", "dark"]) {
        for (const [screen, path, code] of [["fiche", fiche, "fiche"], ["à traiter", screens[1][1], "a-traiter"]]) {
          await page.view(width, theme, 900);
          await page.goto(path);
          await page.js(`${SUMMARY}.scrollIntoView({ block: 'center' })`);
          await page.shot(`groupes-replie-${code}-${width}-${theme}`);
          await page.click(SUMMARY);
          await page.js(`Promise.all([...document.images].map(i => { i.loading = 'eager'; return i.decode().catch(() => {}); }))`);
          await page.shot(`groupes-deplie-${code}-${width}-${theme}`);
          if (width === 390) {
            same(`390 px, ${screen}, ${theme} : ni défilement horizontal ni débordement`, await page.js(
              `({ scroll: document.documentElement.scrollWidth <= innerWidth, out: [${SUMMARY}, ...document.querySelectorAll('.more-shots figure')]
                 .filter(e => { const r = e.getBoundingClientRect(); return !r.width || r.left < 0 || r.right > innerWidth; }).length })`), { scroll: true, out: 0 });
          }
        }
      }
    }
    // Last: the recette is rewritten.
    await page.view(1200);
    await page.goto(fiche);
    await page.click(SUMMARY);
    await openings("trim");
    await until("la page montre la passe suivante", () => page.js(`${SUMMARY}.textContent !== '4 autres captures'`), 12000);
    await page.js(`Promise.all([...document.images].map(i => { i.loading = 'eager'; return i.decode().catch(() => {}); }))`);
    same("après la mise à jour en direct, le bloc reste déplié", await fold(), { open: true, label: "1 autre capture", visible: 1 });
    await page.click(OTHER(0));
    same("une capture seule dans son groupe : ni Précédente ni Suivante", await view(),
      { name: "01-preuve.png", pos: "1 / 1", file: "01-preuve.png", nav: [] });
    await close();
    await page.click("document.querySelector('.passes-old summary')");
    await page.click(LINK("01-preuve.png"));
    same("le nom écrit dans une ancienne passe ouvre l'image seule", await view(),
      { name: "01-preuve.png", pos: "", file: "01-preuve.png", nav: [] });
    await close();
  });
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
