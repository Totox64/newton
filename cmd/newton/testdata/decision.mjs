// The link to the action block, tried in a real Chrome driven by its debugging protocol. No dependency (Node 22 or
// later). Started by TestDecisionInBrowser, which serves Newton.
//   node decision.mjs <Newton URL> <Chrome executable> <tickets as JSON: [{kind, id}]> <screenshot directory or "">
//     <control URL> <ticket changed during the visit>
// Exit code: 0 all is well, 1 a check fails, 77 cannot be tried here.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [base, chrome, list, shots, control, live] = process.argv.slice(2);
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

async function open() {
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
  const goto = async path => {
    // A blank page first: going to the same address would otherwise only move to the anchor, without loading.
    await send("Page.navigate", { url: "about:blank" });
    await until("page vide", () => js(`location.href === 'about:blank'`));
    await send("Page.navigate", { url: base + path });
    await until("chargement de " + path, () => js(`document.readyState === 'complete' && location.href === ${JSON.stringify(base + path)}`));
  };
  const shot = async name => {
    if (!shots) return;
    mkdirSync(shots, { recursive: true });
    const r = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(join(shots, name + ".png"), Buffer.from(r.result.data, "base64"));
  };
  const keys = { Tab: { windowsVirtualKeyCode: 9 }, Enter: { windowsVirtualKeyCode: 13, text: "\r" } };
  const press = async key => {
    await send("Input.dispatchKeyEvent", { type: "keyDown", key, code: key, ...keys[key] });
    await send("Input.dispatchKeyEvent", { type: "keyUp", key, code: key, windowsVirtualKeyCode: keys[key].windowsVirtualKeyCode });
    await sleep(10);
  };
  // Tab until the link has the focus.
  const tabToLink = async () => {
    for (let i = 0; i < 40; i++) {
      await press("Tab");
      if (await js("document.activeElement.matches('.goto')")) return true;
    }
    return false;
  };
  return { send, js, size, goto, shot, press, tabToLink };
}

// What the page shows when it opens: the link, its place and the width of the page.
const opening = `(() => {
  const link = document.querySelector('main .goto');
  if (!link) return null;
  const box = e => { const r = e.getBoundingClientRect(); return { left: r.left, right: r.right, top: r.top, bottom: r.bottom }; };
  const inbox = document.querySelector('.inbox');
  return {
    scrollY: window.scrollY,
    link: box(link),
    position: getComputedStyle(link).position,
    id: getComputedStyle(link.querySelector('.goto-id')).display !== 'none',
    wide: document.documentElement.scrollWidth, visible: document.documentElement.clientWidth, height: innerHeight,
    list: inbox && box(inbox.querySelector('.inbox-list')),
    detail: inbox && box(inbox.querySelector('.inbox-detail')),
  };
})()`;

// The last visible text of the page, once scrolled to the bottom: inside the window and covered by nothing.
const lastLine = `(() => {
  window.scrollTo(0, document.documentElement.scrollHeight);
  const walker = document.createTreeWalker(document.querySelector('main'), NodeFilter.SHOW_TEXT);
  let last = null;
  while (walker.nextNode()) {
    const n = walker.currentNode;
    if (!n.textContent.trim()) continue;
    const range = document.createRange();
    range.selectNodeContents(n);
    const r = range.getClientRects()[0];
    if (r && r.width > 0 && n.parentElement.checkVisibility()) last = { n, r };
  }
  const { n, r } = last;
  const hit = document.elementFromPoint(r.left + 2, r.top + r.height / 2);
  return { text: n.textContent.trim(), ok: r.top >= 0 && r.bottom <= innerHeight && !!hit && (hit === n.parentElement || n.parentElement.contains(hit)) };
})()`;

async function layout(page, tickets) {
  for (const s of sizes) {
    await page.size(s);
    for (const { kind, id } of tickets) {
      for (const [screen, path] of [["fiche", `/tickets/${id}`], ["a-traiter", `/a-traiter?ticket=${id}`]]) {
        const name = `${screen} ${kind} ${s.width}`;
        await page.goto(path);
        if (screen === "a-traiter") {
          const items = await page.js("document.querySelectorAll('.inbox-list li').length");
          check(name + ", au moins cinq éléments", items >= 5, String(items));
        }
        const o = await page.js(opening);
        if (!o) { check(name, false, "lien absent"); continue; }
        check(name + ", lien visible sans défiler",
          o.scrollY === 0 && o.link.top >= 0 && o.link.left >= 0 && o.link.bottom <= o.height && o.link.right <= o.visible,
          JSON.stringify(o.link));
        check(name + ", pas de défilement horizontal", o.wide <= o.visible, `${o.wide} / ${o.visible}`);
        check(name + ", lien dans le flux", o.position === "static", o.position);
        check(name + ", numéro du ticket", o.id === (screen === "a-traiter" && s.width === 390), String(o.id));
        if (screen === "a-traiter" && s.width === 1280) {
          check(name + ", liste à gauche, lien au-dessus du détail",
            o.list.right <= o.detail.left && o.link.left >= o.detail.left - 1 && o.link.bottom <= o.detail.top &&
            Math.abs(o.list.top - o.link.top) <= 1, JSON.stringify(o));
        }
        if (screen === "a-traiter" && s.width === 390) {
          check(name + ", lien au-dessus de la liste", o.link.bottom <= o.list.top && o.list.bottom <= o.detail.top, JSON.stringify(o));
        }
        if (kind === "spec") await page.shot(`${screen}-${s.width}`);
        const last = await page.js(lastLine);
        check(name + ", dernière ligne lisible", last.ok, last.text);
      }
    }
  }
}

const inBlock = `!!document.activeElement.closest('#decision') && document.activeElement.id !== 'decision'`;

// Tab reaches the link, Enter leads to the block, the next Tab goes into it.
async function keyboard(page, tickets, state = "") {
  for (const s of sizes) {
    await page.size(s);
    for (const { kind, id } of tickets) {
      for (const [screen, path] of [["fiche", `/tickets/${id}`], ["a-traiter", `/a-traiter?ticket=${id}`]]) {
        const name = `${screen} ${kind} ${s.width}, clavier${state}`;
        await page.goto(path);
        if (!(await page.tabToLink())) { check(name, false, "Tab n'atteint pas le lien"); continue; }
        const outline = await page.js("[getComputedStyle(document.activeElement).outlineStyle, parseFloat(getComputedStyle(document.activeElement).outlineWidth)]");
        check(name + ", focus visible", outline[0] !== "none" && outline[1] >= 2, JSON.stringify(outline));
        await page.press("Enter");
        const at = await page.js(`(() => {
          const block = document.getElementById('decision').firstElementChild.getBoundingClientRect();
          const button = document.querySelector('#decision button').getBoundingClientRect();
          return { bar: document.querySelector('header.bar').getBoundingClientRect().bottom, top: block.top, button: button.bottom, height: innerHeight };
        })()`);
        check(name + ", Entrée amène le bloc sous la barre, bouton visible",
          at.top >= at.bar && at.button > at.bar && at.button <= at.height, JSON.stringify(at));
        if (kind === "spec") await page.shot(`${screen}-${s.width}-apres-entree${state ? "-suspendu" : ""}`);
        await page.press("Tab");
        check(name + ", Tab suivant dans le bloc", await page.js(inBlock), await page.js("document.activeElement.outerHTML.slice(0, 80)"));
      }
    }
  }
}

// The banner of suspended launches makes the sticky top bar taller: the block must still land under it.
async function suspended(page, tickets) {
  await fetch(`${control}/?do=suspend`);
  await page.goto(`/tickets/${tickets[0].id}`);
  check("lancements suspendus, bandeau affiché", await page.js("!!document.querySelector('header.bar .susp')"));
  await keyboard(page, tickets, ", lancements suspendus");
  await fetch(`${control}/?do=resume`);
}

// Contrast of the link's text on its background, in both themes and for its three colours.
async function themes(page, tickets) {
  const contrast = `(() => {
    const style = getComputedStyle(document.querySelector('main .goto'));
    const light = c => {
      const [r, g, b] = c.match(/[\\d.]+/g).slice(0, 3).map(v => v / 255).map(v => v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const [a, b] = [light(style.color), light(style.backgroundColor)].sort((x, y) => y - x);
    return { ratio: (a + 0.05) / (b + 0.05), background: style.backgroundColor };
  })()`;
  const backgrounds = {};
  for (const theme of ["light", "dark"]) {
    await page.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] });
    for (const s of sizes) {
      await page.size(s);
      for (const kind of ["spec", "proposition", "arrete"]) {
        const { id } = tickets.find(t => t.kind === kind);
        for (const [screen, path] of [["fiche", `/tickets/${id}`], ["a-traiter", `/a-traiter?ticket=${id}`]]) {
          await page.goto(path);
          const c = await page.js(contrast);
          check(`${screen} ${kind} ${s.width}, thème ${theme}, contraste`, c.ratio >= 4.5, c.ratio.toFixed(2) + " sur " + c.background);
          backgrounds[theme + " " + kind] = c.background;
          if (kind === "spec") await page.shot(`${screen}-${s.width}-${theme}`);
        }
      }
    }
  }
  check("fonds distincts selon le thème et la décision", new Set(Object.values(backgrounds)).size === 6, JSON.stringify(backgrounds));
  await page.send("Emulation.setEmulatedMedia", { features: [] });
}

// The sheet stays open while the ticket starts and stops waiting, then the decision is taken after following the link.
async function liveUpdate(page, tickets) {
  const drive = query => fetch(`${control}/?${query}`);
  const has = selector => page.js(`!!document.querySelector('${selector}')`);
  const scrolled = () => page.js("window.scrollY");
  const link = () => has("main .goto");
  await page.size(sizes[0]);
  await page.goto(`/tickets/${live}?partie=spec`);
  check("en direct, sans décision", !(await link()) && !(await has("#decision")));
  await page.js("window.scrollTo(0, 300)");
  await drive("do=wait");
  await until("le lien apparaît", link);
  check("en direct, le lien apparaît sans rechargement", (await scrolled()) === 300, String(await scrolled()));
  await drive("do=done");
  await until("le lien disparaît", async () => !(await link()));
  check("en direct, le lien disparaît", (await scrolled()) === 300 && !(await has("#decision")), String(await scrolled()));

  await drive("do=wait");
  await until("le lien revient", link);
  await page.js(`(() => { document.querySelector('#decision details').open = true; const t = document.querySelector('#decision textarea'); t.value = 'en cours de saisie'; })()`);
  await drive("do=write&text=Ailleurs");
  await sleep(5000);
  check("en direct, saisie conservée", (await page.js("document.querySelector('#decision textarea').value")) === "en cours de saisie" && (await link()));

  await page.goto(`/tickets/${live}`);
  const clicks = () => page.js("JSON.parse(sessionStorage.getItem('newton-usage')).clicks");
  const before = await clicks();
  const at = await page.js("(() => { const r = document.querySelector('.goto').getBoundingClientRect(); return { x: r.left + 10, y: r.top + r.height / 2 }; })()");
  for (const type of ["mousePressed", "mouseReleased"])
    await page.send("Input.dispatchMouseEvent", { type, ...at, button: "left", clickCount: 1 });
  await until("le saut", () => page.js("location.hash === '#decision'"));
  check("clic sur le lien, hors mesures", (await clicks()) === before, `${before} puis ${await clicks()}`);

  await page.goto(`/tickets/${live}`);
  await page.tabToLink();
  await page.press("Enter");
  const top = await scrolled();
  await drive("do=write&text=Retouche");
  await until("la mise à jour", () => page.js("document.querySelector('.part').textContent.includes('Retouche')"));
  check("saut puis mise à jour, défilement inchangé", (await scrolled()) === top, `${top} puis ${await scrolled()}`);
  await page.press("Tab");
  check("saut puis mise à jour, Tab dans le bloc", await page.js(inBlock), await page.js("document.activeElement.outerHTML.slice(0, 80)"));

  // Focus is on the first button of the block: Enter validates.
  await page.goto(`/tickets/${live}`);
  await page.tabToLink();
  await page.press("Enter");
  await page.press("Tab");
  await page.press("Enter");
  await until("validation depuis la fiche", () => page.js("document.readyState === 'complete' && !!document.querySelector('#ticket') && !document.querySelector('.goto')"));
  const spec = tickets.find(t => t.kind === "spec").id;
  await page.goto(`/a-traiter?ticket=${spec}`);
  await page.tabToLink();
  await page.press("Enter");
  await page.press("Tab");
  await page.press("Enter");
  await until("validation depuis « À traiter »", () => page.js(`document.readyState === 'complete' && location.pathname === '/a-traiter' && !document.querySelector('.item[href="/a-traiter?ticket=${spec}"]')`));
  check("validations après le saut", true);
}

const started = Date.now();
const timed = async (name, part) => { const t = Date.now(); await part; console.log(`durée ${name} : ${Date.now() - t} ms`); };
try {
  const page = await open();
  const tickets = JSON.parse(list);
  await timed('layout', layout(page, tickets));
  await timed('keyboard', keyboard(page, tickets));
  await timed('suspended', suspended(page, tickets));
  await timed('themes', themes(page, tickets));
  await timed('liveUpdate', liveUpdate(page, tickets));
} catch (e) {
  check("déroulement", false, e.message);
} finally {
  await stop();
}
process.exit(failed ? 1 : 0);
