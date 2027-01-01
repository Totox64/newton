// Mise à jour en direct. La page lit le compteur de changements du serveur toutes les 2 secondes ;
// s'il a bougé, elle recharge la barre du haut et son contenu en place. Une saisie en cours n'est jamais
// écrasée : tant qu'elle dure, seule la barre suit. Essayé dans Chrome par TestLiveUpdateInBrowser.
(function () {
  "use strict";

  var PERIOD = 2000;
  var IDLE = 30 * 60 * 1000;   // sans geste pendant ce temps, un nouveau parcours commence
  var SENT_TTL = 10 * 60 * 1000; // validité du drapeau « la page qui vient suit une action »
  var NAV_TTL = 30 * 1000;       // validité du drapeau « ce chargement suit un clic sur un lien »
  var seen = Number(document.body.getAttribute("data-version")); // version connue du serveur
  var staleBar = false;  // la barre du haut n'est plus à jour
  var staleMain = false; // le contenu n'est plus à jour
  var busy = false;      // un rechargement est en cours
  var drag = null;       // the Kanban card being dragged and its insertion point
  var saving = false;    // a new order is being saved
  var moves = 0;         // bumped when a drag starts and when a save ends: a page read before is out of date

  // Publishes the height of the sticky top bar, which varies with the width and with what it shows: the stylesheet
  // keeps that much room above a section reached through a link. Nothing is scrolled here.
  var bar = document.querySelector("header.bar");
  if (bar) {
    var publishBarHeight = function () {
      document.documentElement.style.setProperty("--bar-height", bar.offsetHeight + "px");
    };
    publishBarHeight();
    new ResizeObserver(publishBarHeight).observe(bar, { box: "border-box" });
  }

  // Vrai si l'utilisateur est en train d'écrire ou de choisir : on ne touche alors à rien.
  function typing() {
    var active = document.activeElement;
    if (active && active.matches && active.matches("input:not([type=hidden]), textarea, select")) return true;
    var fields = document.querySelectorAll("main input:not([type=hidden]), main textarea");
    for (var i = 0; i < fields.length; i++) {
      var f = fields[i];
      if (f.type === "checkbox" ? f.checked !== f.defaultChecked : f.value !== f.defaultValue) return true;
    }
    // Une liste est modifiée si son choix n'est plus celui d'origine (le premier, sauf indication contraire).
    var selects = document.querySelectorAll("main select");
    for (var j = 0; j < selects.length; j++) {
      var original = 0;
      for (var k = 0; k < selects[j].options.length; k++) {
        if (selects[j].options[k].defaultSelected) original = k;
      }
      if (selects[j].selectedIndex !== original) return true;
    }
    return false;
  }

  // True if the content must not be replaced now: something is being typed, a card is being dragged or its order
  // saved, or the page holds a message or a refused form to keep (data-keep).
  function blocked() {
    return !!drag || saving || document.querySelector("main").hasAttribute("data-keep") || !!document.querySelector("dialog[open]") || typing();
  }

  // Replaces the content of <main> with that of the page just read. An <iframe> taken out of the document reloads: a
  // frame whose address is already shown is moved into the new content with moveBefore, which keeps its document, its
  // scroll and its chosen height. Without moveBefore the frames are simply reloaded.
  function replaceMain(fresh) {
    var main = document.querySelector("main");
    var shown = {};
    if (main.moveBefore) main.querySelectorAll("iframe[src]").forEach(function (f) { shown[f.getAttribute("src")] = f; });
    if (!Object.keys(shown).length) {
      main.innerHTML = fresh.innerHTML;
      return;
    }
    var content = document.createDocumentFragment();
    fresh.childNodes.forEach(function (node) { content.appendChild(document.importNode(node, true)); });
    var kept = [];
    content.querySelectorAll("iframe[src]").forEach(function (f) {
      var old = shown[f.getAttribute("src")];
      if (!old) return;
      var mark = document.createComment("frame");
      f.replaceWith(mark);
      kept.push({ frame: old, mark: mark });
    });
    var stale = Array.prototype.slice.call(main.childNodes);
    main.appendChild(content);
    kept.forEach(function (k) {
      k.mark.parentNode.moveBefore(k.frame, k.mark);
      k.mark.remove();
    });
    stale.forEach(function (node) { node.remove(); });
  }

  // The bar is rebuilt around what the user holds in it: the open subscription detail, its scroll and the keyboard
  // focus. Tried in Chrome by TestUsageBarInBrowser.
  function replaceBar(fresh) {
    var bar = document.querySelector("header.bar");
    var focused = bar.contains(document.activeElement) ? document.activeElement.id : "";
    var usage = document.getElementById("consommation");
    var open = !!usage && usage.open;
    var scrolled = open ? document.getElementById("consommation-detail").scrollTop : 0;
    bar.innerHTML = fresh.innerHTML;
    usage = document.getElementById("consommation");
    if (open && usage) {
      usage.open = true;
      fitUsage();
      document.getElementById("consommation-detail").scrollTop = scrolled;
    }
    var target = focused && document.getElementById(focused);
    if (target) target.focus({ preventScroll: true });
  }

  // Subscription detail of the top bar. Its height is what is left below it: the bar stays stuck at the top, so
  // whatever went past the window could never be reached.
  function fitUsage() {
    var detail = document.getElementById("consommation-detail");
    if (!detail || !detail.parentElement.open) return;
    var room = window.innerHeight - detail.getBoundingClientRect().top - 8;
    detail.style.maxHeight = Math.max(120, Math.floor(room)) + "px";
  }
  // "toggle" does not bubble: captured.
  document.addEventListener("toggle", function (e) { if (e.target.id === "consommation") fitUsage(); }, true);
  window.addEventListener("resize", fitUsage);
  // It closes on Escape, and on a click or a focus elsewhere. Not on "focusout", which rebuilding the bar fires.
  function closeUsage(e) {
    var usage = document.getElementById("consommation");
    if (usage && usage.open && !usage.contains(e.target)) usage.open = false;
  }
  document.addEventListener("click", closeUsage);
  document.addEventListener("focusin", closeUsage);
  document.addEventListener("keydown", function (e) {
    var usage = document.getElementById("consommation");
    if (e.key !== "Escape" || !usage || !usage.open || document.querySelector("dialog[open]")) return;
    usage.open = false;
    document.getElementById("consommation-resume").focus({ preventScroll: true });
  });

  function refresh() {
    if (busy) return;
    busy = true;
    var movesAtStart = moves;
    // L'adresse à relire est donnée par la page : celle du navigateur peut être celle d'une action
    // (après un formulaire refusé), et « À traiter » y épingle le ticket affiché.
    var path = document.body.getAttribute("data-path") || location.href;
    // L'en-tête dit au serveur que ce script sait se protéger d'un changement de version : sans lui, la réponse
    // ne contient qu'une demande de rechargement, pour les onglets d'une version antérieure.
    fetch(path, { cache: "no-store", headers: { "X-Newton-Direct": "1" } })
      .then(function (r) {
        if (r.status === 404) { usageAuto(); location.href = "/"; return null; } // la page n'existe plus (ticket annulé)
        return r.ok ? r.text() : null;
      })
      .then(function (html) {
        if (html === null) return;
        var doc = new DOMParser().parseFromString(html, "text/html");
        var main = doc.querySelector("main");
        var bar = doc.querySelector("header.bar");
        if (!main || !bar) return;
        // Une autre version a répondu depuis la lecture de /version : rien d'elle n'entre dans la page, que le
        // prochain passage de check() recharge.
        if (doc.body.getAttribute("data-commit") !== commit) return;
        var version = Number(doc.body.getAttribute("data-version"));
        if (version > seen) seen = version;

        // La barre du haut ne porte aucune saisie : elle suit toujours.
        replaceBar(bar);
        staleBar = false;
        // The content waits: retried when the input is over, or with a read more recent than the last drag.
        if (blocked() || moves !== movesAtStart) return;

        // Ce que l'utilisateur a déplié ou fait défiler reste en place.
        var open = [];
        document.querySelectorAll("details[open][id]").forEach(function (d) { open.push(d.id); });
        var unfolded = [];
        document.querySelectorAll(".cmdline[aria-expanded=true]").forEach(function (b) { unfolded.push(b.id); });
        // Les parties à lire d'« À traiter » peuvent arriver ouvertes : une partie refermée doit le rester.
        // Same for a sheet's original request, which arrives unfolded when there is no part to read.
        var closed = [];
        document.querySelectorAll("details.lire[id]:not([open]), details.request[id]:not([open])").forEach(function (d) { closed.push(d.id); });
        var board = document.querySelector(".board");
        var left = board ? board.scrollLeft : 0;
        var top = window.scrollY;
        var orderError = document.getElementById("ordre-erreur");
        var message = orderError ? orderError.innerHTML : "";
        // The action block reached through its link keeps the focus: Tab would otherwise restart from the top.
        var onDecision = !!document.activeElement && document.activeElement.id === "decision";

        replaceMain(main);
        document.title = doc.title;
        document.body.setAttribute("data-path", doc.body.getAttribute("data-path") || "");

        open.forEach(function (id) {
          var d = document.getElementById(id);
          if (d) d.open = true;
        });
        unfolded.forEach(function (id) {
          var b = document.getElementById(id);
          if (b) b.setAttribute("aria-expanded", "true");
        });
        closed.forEach(function (id) {
          var d = document.getElementById(id);
          if (d) d.open = false;
        });
        board = document.querySelector(".board");
        if (board) board.scrollLeft = left;
        orderError = document.getElementById("ordre-erreur");
        if (orderError) orderError.innerHTML = message;
        var decision = onDecision && document.getElementById("decision");
        if (decision) decision.focus({ preventScroll: true });
        window.scrollTo(0, top);
        staleMain = false;
      })
      .catch(function () {})
      .then(function () { busy = false; });
  }

  // Mise à jour de Newton : pendant le redémarrage la page le dit, puis se remet à jour seule.
  var commit = document.body.getAttribute("data-commit"); // version qui a servi la page
  var updating = document.body.hasAttribute("data-maj") || !!document.querySelector("#maj-bandeau .maint");
  var down = false; // Newton ne répond plus, pendant une mise à jour annoncée

  function banner(text) {
    var box = document.getElementById("maj-bandeau");
    if (!box || box.textContent.trim() === text) return;
    box.textContent = "";
    if (!text) return;
    var p = document.createElement("p");
    p.className = "maint"; p.setAttribute("role", "status"); p.textContent = text;
    box.appendChild(p);
  }

  function check() {
    if (document.hidden || busy) return;
    fetch("/version", { cache: "no-store" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (data) {
        if (!data) return;
        updating = data.maj || data.controle;
        banner(data.controle ? "Contrôle en cours : actions suspendues." : "");
        // Une autre version répond : la page entière est à relire, script et styles compris. Une saisie en cours
        // la retient, sans rien changer à la page ; le prochain passage réessaie.
        if (data.commit !== commit) {
          if (!drag && !saving && !typing() && !document.querySelector("dialog[open]")) {
            usageAuto();
            location.reload();
          }
          return;
        }
        // De retour après une coupure (retour arrière compris) : le compteur a pu retomber sur la même valeur.
        if (down) { down = false; staleBar = true; staleMain = true; }
        if (data.v !== seen) { seen = data.v; staleBar = true; staleMain = true; }
        if (staleBar || (staleMain && !blocked())) refresh();
      })
      .catch(function () {
        if (!updating) return;
        down = true;
        banner("Newton redémarre…");
      });
  }

  // Une commande du bloc « Machine » se déplie et se replie au clic (Entrée et Espace compris : c'est un bouton).
  document.addEventListener("click", function (e) {
    var b = e.target && e.target.closest ? e.target.closest(".cmdline") : null;
    if (b) b.setAttribute("aria-expanded", b.getAttribute("aria-expanded") === "true" ? "false" : "true");
  });

  // Sheet tabs: Chrome does not scroll the row to a focused tab that is already partly visible, so it would stay
  // clipped. Keyboard focus only: moving the row under the mouse on press could lose the click.
  document.addEventListener("focusin", function (e) {
    var tab = e.target;
    if (tab.matches(".tabs .tab:focus-visible")) tab.scrollIntoView({ block: "nearest", inline: "nearest" });
  });

  // Part de machine : la valeur concrète (cœurs, Go) se recalcule à la frappe. Délégué au document : le contenu
  // de la page est remplacé à chaque mise à jour en direct.
  function fmt(n) { return n.toFixed(1).replace(".", ",").replace(/,0$/, ""); }
  document.addEventListener("input", function (e) {
    var i = e.target;
    if (!i.matches || !i.matches("#part-machine input[data-unit]")) return;
    var out = document.querySelector('[data-conc="' + i.dataset.unit + '"]');
    var total = parseFloat(i.dataset.total);
    if (!out || isNaN(total)) return;
    var v = /^[0-9]+$/.test(i.value.trim()) ? parseInt(i.value, 10) : NaN;
    if (isNaN(v) || v < 10 || v > 90) { out.textContent = "valeur entière de 10 à 90 attendue"; return; }
    var x = total * v / 100;
    out.textContent = i.dataset.unit === "cpu"
      ? "= " + fmt(x) + (x <= 1 ? " cœur" : " cœurs") + " sur " + fmt(total)
      : "= " + fmt(x) + " Go sur " + fmt(total) + " Go";
  });

  // Données d'usage (voir la section 13 du design). Le parcours de l'onglet (identifiant, rang, clics) vit dans
  // sessionStorage, propre à chaque onglet. La page signale ses ouvertures par une balise, et joint le parcours à
  // chaque formulaire par le paramètre _u. Rien de ce qui est saisi n'y entre. Sans stockage, rien n'est envoyé.
  var KEY = "newton-usage";

  function hex(n) {
    var a = new Uint8Array(n), out = "";
    crypto.getRandomValues(a);
    for (var i = 0; i < a.length; i++) out += ("0" + a[i].toString(16)).slice(-2);
    return out;
  }

  // Renvoie l'état du parcours de cet onglet, ou null si le stockage est inutilisable. Un état qui n'est pas celui
  // de l'onglet (copié par sessionStorage à l'ouverture d'un nouvel onglet : window.name ne le suit pas) ou resté
  // trop longtemps sans geste est remplacé par un parcours neuf.
  function usageState(now) {
    try {
      var s = JSON.parse(sessionStorage.getItem(KEY) || "null");
      if (!s || !window.name || s.tab !== window.name || now - s.last > IDLE) {
        var tab = s && window.name && s.tab === window.name ? s.tab : "n" + hex(6);
        window.name = tab;
        s = { tab: tab, id: hex(8), rank: 0, clicks: 0, last: now, sent: 0, nav: 0 };
      }
      return s;
    } catch (e) { return null; }
  }
  function usageSave(s) {
    try { sessionStorage.setItem(KEY, JSON.stringify(s)); } catch (e) {}
  }
  function screen() { return document.body.getAttribute("data-ecran") || ""; }
  function journey(s) { return s.id + "." + s.rank + "." + s.clicks + "." + screen(); }

  // Une ouverture (écran, pièce, PR) : le rang monte, les clics ne repartent pas de zéro.
  function usageOpen(action, s) {
    if (!screen()) return;
    s.rank++;
    var f = new URLSearchParams();
    f.set("a", action);
    f.set("u", journey(s));
    ["partie:part", "projet:project", "ticket:ticket"].forEach(function (p) {
      var v = document.body.getAttribute("data-" + p.split(":")[0]);
      if (v) f.set(p.split(":")[1], v);
    });
    try { navigator.sendBeacon("/usage", f); } catch (e) {}
  }

  // Arrivée sur une page (chargement, ou retour depuis le cache du navigateur).
  function usageArrive() {
    var now = Date.now();
    var s = usageState(now);
    if (!s) return;
    if (s.sent && now - s.sent < SENT_TTL) {
      // La page qui suit une action : ni clic ni ouverture, l'action seule est comptée.
      s.sent = 0; s.nav = 0;
    } else {
      // Un chargement qui ne suit pas un clic sur un lien de cet onglet (retour, rechargement, adresse saisie,
      // première arrivée) compte pour un clic.
      if (!(s.nav && now - s.nav < NAV_TTL)) s.clicks++;
      s.sent = 0; s.nav = 0;
      usageOpen("ouvrir_ecran", s);
    }
    s.last = now;
    usageSave(s);
  }

  // Un changement de page fait par la mise à jour en direct n'est pas un geste de l'utilisateur.
  function usageAuto() {
    var s = usageState(Date.now());
    if (!s) return;
    s.sent = Date.now();
    usageSave(s);
  }

  // Modales « Nouveau ticket » et « Modifier la demande » : <dialog> natif, ouvert par showModal() (le reste de la page
  // devient inerte, Échap ferme). On y ajoute le retour du focus, la liste des fichiers choisis et la vérification avant
  // envoi. Délégué au document : le contenu de la page est remplacé par la mise à jour en direct. Essayé dans Chrome.
  var MODALS = ["nouveau-ticket", "modifier-demande"]; // each is opened by the button "<id>-ouvrir"
  // On a sheet, the « Nouveau ticket » form names the button of the defect it was opened from.
  function opener(dialog) {
    var form = dialog.querySelector("form");
    return document.getElementById((form && form.getAttribute("data-ouvreur")) || dialog.id + "-ouvrir");
  }

  // A defect's « Créer un ticket » button empties the window of its sheet and fills it with what the button carries.
  // Tried in Chrome by TestFindingsInBrowser.
  document.addEventListener("click", function (e) {
    var b = e.target && e.target.closest ? e.target.closest("button[data-send]") : null;
    var d = b && document.getElementById("nouveau-ticket");
    if (!d || d.open) return;
    emptyModal(d);
    var form = d.querySelector("form");
    form.setAttribute("action", b.getAttribute("data-send"));
    form.setAttribute("data-ouvreur", b.id);
    form.querySelector("select[name=kind]").value = "bug";
    var title = form.querySelector("input[name=title]");
    title.value = b.getAttribute("data-title");
    form.querySelector("textarea[name=description]").value = b.getAttribute("data-description");
    form.querySelector("[data-defect-part]").textContent = b.getAttribute("data-part");
    d.showModal();
    title.setSelectionRange(title.value.length, title.value.length);
  });

  // Batch of tickets from the defects of a sheet: « Tout choisir », the count and the button which sends follow the
  // boxes. Delegated to the document: the content is replaced by the live update. Tried in Chrome by TestBatchInBrowser.
  function batchBoxes() { return Array.prototype.slice.call(document.querySelectorAll("input[name=defaut]")); }
  function countBatch() {
    var all = document.getElementById("defauts-tout");
    if (!all) return;
    var boxes = batchBoxes();
    var n = boxes.filter(function (b) { return b.checked; }).length;
    all.checked = n === boxes.length;
    all.indeterminate = n > 0 && n < boxes.length;
    document.querySelector("#defauts-lot .count").textContent =
      n ? n + (n > 1 ? " choisis" : " choisi") + " sur " + boxes.length : "Aucun défaut choisi";
    var send = document.getElementById("defauts-creer");
    send.disabled = !n;
    send.textContent = n ? "Créer " + n + (n > 1 ? " tickets" : " ticket") : "Créer les tickets";
  }
  document.addEventListener("change", function (e) {
    var t = e.target;
    if (!t || !t.matches || !t.matches("#defauts-tout, input[name=defaut]")) return;
    if (t.id === "defauts-tout") batchBoxes().forEach(function (b) { b.checked = t.checked; });
    countBatch();
  });
  // Coming back to a page, the browser may give the boxes their state back.
  window.addEventListener("pageshow", countBatch);

  document.addEventListener("click", function (e) {
    var t = e.target && e.target.closest ? e.target.closest("#nouveau-ticket-ouvrir, #modifier-demande-ouvrir, [data-modal-close], [data-retirer]") : null;
    if (!t) return;
    if (t.hasAttribute("data-modal-close")) {
      var dlg = t.closest("dialog");
      if (dlg) dlg.close();
    } else if (t.hasAttribute("data-retirer")) {
      var input = t.closest("dialog").querySelector("input[type=file]");
      if (input) { input._chosen.splice(Number(t.getAttribute("data-retirer")), 1); applyChosen(input); }
    } else {
      var d = document.getElementById(t.id.replace(/-ouvrir$/, ""));
      if (d && !d.open) d.showModal();
    }
  });

  // Fermer, c'est abandonner la saisie : la modale est vidée, sinon typing() figerait le kanban sans que rien
  // ne le montre. form.reset() ne suffit pas : après un refus, les valeurs d'origine sont celles du refus.
  function emptyModal(d) {
    d.querySelectorAll("input[name=title], textarea").forEach(function (f) { f.value = f.defaultValue = ""; });
    d.querySelectorAll("input[type=checkbox]").forEach(function (f) { f.checked = f.defaultChecked = false; });
    d.querySelectorAll("select").forEach(function (s) {
      Array.prototype.forEach.call(s.options, function (o) { o.defaultSelected = false; });
      s.selectedIndex = 0;
    });
    // The box goes back to the project's mode, carried by the hidden field.
    var auto = d.querySelector("input[name=autonome]"), shown = d.querySelector("input[name=autonome_defaut]");
    if (auto && shown) auto.checked = auto.defaultChecked = shown.value === "1";
    var input = d.querySelector("input[type=file]");
    if (input) { input._chosen = []; applyChosen(input); }
    d.querySelectorAll(".msg.error").forEach(function (m) { m.remove(); });
    // The title pointed to the refusal message, now gone.
    d.querySelectorAll("[aria-describedby=nouveau-ticket-erreur]").forEach(function (f) { f.removeAttribute("aria-describedby"); });
    // Le refus abandonné ne retient plus la page (data-keep venait de lui).
    if (d.hasAttribute("data-open")) {
      d.removeAttribute("data-open");
      document.querySelector("main").removeAttribute("data-keep");
    }
  }

  // Closing « Modifier la demande » gives the input up: the window goes back to the current values of the ticket. After a
  // refusal of the server, those of the page are the refused ones: the sheet is read again.
  function resetModal(d) {
    if (d.hasAttribute("data-open")) {
      usageAuto();
      location.replace(document.body.getAttribute("data-path") || location.href);
      return;
    }
    d.querySelector("form").reset();
    var input = d.querySelector("input[type=file]");
    if (input) { input._chosen = []; applyChosen(input); }
    d.querySelectorAll(".msg.error").forEach(function (m) { m.remove(); });
  }

  // À la fermeture : la modale est vidée et le focus revient sur le bouton d'ouverture
  // (l'événement close ne remonte pas : écoute en capture).
  document.addEventListener("close", function (e) {
    var d = e.target;
    // L'événement arrive en différé : une modale déjà rouverte garde ce qu'on y saisit.
    if (!d || MODALS.indexOf(d.id) < 0 || d.open) return;
    // « data-relire »: the refused window is about a ticket the page does not show. Emptied, it would serve the one shown.
    if (d.id === "nouveau-ticket" && !d.hasAttribute("data-relire")) emptyModal(d);
    else resetModal(d);
    if (opener(d)) opener(d).focus();
  }, true);

  function size(n) {
    if (n < 1024) return n + " o";
    if (n < 1024 * 1024) return (n / 1024).toFixed(1).replace(".", ",") + " Ko";
    return (n / 1024 / 1024).toFixed(1).replace(".", ",") + " Mo";
  }

  // Remet dans le champ les fichiers gardés, et redessine la liste.
  function applyChosen(input) {
    var dt = new DataTransfer();
    input._chosen.forEach(function (f) { dt.items.add(f); });
    input.files = dt.files;
    var dialog = input.closest("dialog");
    var ul = dialog && dialog.querySelector("ul[aria-live]");
    if (!ul) return;
    ul.textContent = "";
    input._chosen.forEach(function (f, i) {
      var li = document.createElement("li");
      var n = document.createElement("span"); n.className = "n"; n.textContent = f.name;
      var z = document.createElement("span"); z.className = "sz"; z.textContent = size(f.size);
      var b = document.createElement("button");
      b.type = "button"; b.className = "quiet"; b.textContent = "Retirer";
      b.setAttribute("data-retirer", String(i)); b.setAttribute("aria-label", "Retirer " + f.name);
      li.appendChild(n); li.appendChild(z); li.appendChild(b);
      ul.appendChild(li);
    });
    clearClientError(input.form);
  }

  // Les choix successifs s'ajoutent : le navigateur remplace la sélection, on garde la somme.
  document.addEventListener("change", function (e) {
    var input = e.target;
    if (!input || !input.matches || !input.matches("dialog input[type=file]")) return;
    input._chosen = (input._chosen || []).concat(Array.prototype.slice.call(input.files));
    applyChosen(input);
  });

  function clearClientError(form) {
    var old = form && form.querySelector("[data-client-error]");
    if (old) old.remove();
  }

  // Refus avant envoi : mêmes bornes que le serveur (données par data-*), qui reste seul juge.
  // Enregistré avant l'écouteur d'usage : un envoi refusé ici ne compte aucune action.
  document.addEventListener("submit", function (e) {
    var form = e.target;
    var input = form && form.querySelector ? form.querySelector("input[type=file][data-max-files]") : null;
    if (!input) return;
    var files = Array.prototype.slice.call(input.files);
    var max = Number(input.dataset.maxFiles), maxSize = Number(input.dataset.maxSize);
    var exts = input.dataset.ext.split(",");
    var seen = {}, msg = "";
    // The pieces the ticket keeps count in the limit and in the duplicates.
    var kept = Array.prototype.slice.call(form.querySelectorAll("input[name=retirer]:not(:checked)"));
    kept.forEach(function (k) { seen[k.value.toLowerCase()] = true; });
    var total = files.length + kept.length;
    if (files.length && total > max) msg = total + " fichiers joints : la limite est de " + max + " fichiers par ticket.";
    files.forEach(function (f) {
      if (msg) return;
      var dot = f.name.lastIndexOf(".");
      var ext = dot > 0 ? f.name.slice(dot + 1).toLowerCase() : "";
      if (exts.indexOf(ext) < 0) msg = "Le fichier « " + f.name + " » n'est pas d'un type accepté. Types acceptés : " + exts.join(", ") + ".";
      else if (f.size > maxSize) msg = "Le fichier « " + f.name + " » dépasse " + Math.floor(maxSize / 1024 / 1024) + " Mo, la limite par fichier.";
      else if (seen[f.name.toLowerCase()]) msg = "Deux fichiers portent le nom « " + f.name + " ». Retire-en un avant de les joindre.";
      seen[f.name.toLowerCase()] = true;
    });
    clearClientError(form);
    if (!msg) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    var p = document.createElement("p");
    p.className = "msg error"; p.setAttribute("role", "alert"); p.setAttribute("data-client-error", "");
    p.textContent = msg;
    form.insertBefore(p, form.firstChild);
    p.scrollIntoView({ block: "nearest" });
  }, true);

  // Images of a ticket seen full window: a native modal <dialog>, created at the first click and kept outside <main>.
  // While it is open, the live update waits (dialog[open]). Each block of thumbnails is browsed on its own.
  var lightbox = null;
  var gallery = []; // thumbnail links of the block that was clicked, or the single link clicked in a text
  var current = 0;
  var thumbnail = null; // the link that opened the view, where the focus returns

  function show(i) {
    current = (i + gallery.length) % gallery.length;
    var url = gallery[current].getAttribute("href");
    var name = decodeURIComponent(url.slice(url.lastIndexOf("/") + 1));
    var img = lightbox.querySelector("img");
    img.src = url;
    img.alt = name;
    lightbox.querySelector(".lb-name").textContent = name;
    // An image named in a text is shown alone, without a position.
    lightbox.querySelector(".lb-pos").textContent = thumbnail.matches("a.piece") ? "" : (current + 1) + " / " + gallery.length;
  }

  function createLightbox() {
    var d = document.createElement("dialog");
    d.className = "lightbox";
    d.setAttribute("aria-labelledby", "lightbox-title");
    d.innerHTML = '<div class="lb-h"><p id="lightbox-title" aria-live="polite"><span class="lb-name"></span> <span class="lb-pos"></span></p>' +
      '<button type="button" data-modal-close aria-label="Fermer">✕ Fermer</button></div>' +
      '<div class="lb-view"><img alt=""></div>' +
      '<div class="lb-nav"><button type="button" class="lb-prev" aria-label="Image précédente">‹ Précédente</button>' +
      '<button type="button" class="lb-next" aria-label="Image suivante">Suivante ›</button></div>';
    d.querySelector(".lb-prev").addEventListener("click", function () { show(current - 1); });
    d.querySelector(".lb-next").addEventListener("click", function () { show(current + 1); });
    d.addEventListener("keydown", function (e) {
      var step = e.key === "ArrowLeft" ? -1 : e.key === "ArrowRight" ? 1 : 0;
      if (!step || gallery.length < 2 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      e.preventDefault();
      show(current + step);
    });
    // A click that is neither on the image nor on a button closes the view.
    d.addEventListener("click", function (e) {
      if (!e.target.closest("img, button")) d.close();
    });
    d.addEventListener("close", function () {
      // The event is delayed: a view already opened again keeps the focus.
      if (!d.open) thumbnail.focus({ preventScroll: true });
    });
    document.body.appendChild(d);
    return d;
  }

  // A plain click on a thumbnail, or on the name of an image in a text, opens the view; with Ctrl, Cmd, Shift or Alt the link opens as usual.
  document.addEventListener("click", function (e) {
    var a = e.target && e.target.closest ? e.target.closest(".shots a, .proof a, .prose a.piece[data-image]") : null;
    if (!a || e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    if (!lightbox) lightbox = createLightbox();
    var block = a.closest(".shots, .proof");
    gallery = block ? Array.prototype.slice.call(block.querySelectorAll("a")) : [a];
    thumbnail = a;
    lightbox.querySelectorAll(".lb-nav button").forEach(function (b) { b.hidden = gallery.length < 2; });
    show(gallery.indexOf(a));
    lightbox.showModal();
  });

  // Après un envoi refusé par le serveur, la page arrive avec la modale à rouvrir.
  (function () {
    var d = document.querySelector("dialog[data-open]");
    if (!d || d.open) return;
    d.showModal();
    // The kept title is completed, not prefixed: the cursor goes to its end.
    var title = d.querySelector("input[name=title]");
    if (title) title.setSelectionRange(title.value.length, title.value.length);
  })();

  // A « Traiter ici » refused for lack of a confirmation comes back with that confirmation open: the page goes to its
  // defect. The focus goes to « Traiter ici », never to the button which sends the ticket back: Enter must not.
  (function () {
    var d = document.querySelector("details[data-unconfirmed]");
    if (!d) return;
    d.closest("li").scrollIntoView();
    d.querySelector("summary").focus({ preventScroll: true });
  })();

  document.addEventListener("click", function (e) {
    var el = e.target && e.target.closest ? e.target.closest("a[href], button, summary, [type=submit]") : null;
    // The link to the action block only moves within the page: it is left out of the measures.
    if (!el || el.disabled || el.matches(".goto")) return;
    var now = Date.now();
    var s = usageState(now);
    if (!s) return;
    s.clicks++;
    s.last = now;
    if (el.matches("a[href]")) {
      var sameTab = e.button === 0 && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.altKey && (!el.target || el.target === "_self");
      var onlyHash = el.pathname === location.pathname && el.search === location.search && el.hash;
      if (sameTab && !onlyHash) s.nav = now;
      var action = el.getAttribute("data-usage");
      if (action === "ouvrir_piece" || action === "ouvrir_pr") usageOpen(action, s);
    }
    usageSave(s);
  }, true);

  document.addEventListener("submit", function (e) {
    var form = e.target;
    if (!form || form.tagName !== "FORM" || String(form.method).toLowerCase() !== "post" || !screen()) return;
    var now = Date.now();
    var s = usageState(now);
    if (!s) return;
    s.rank++;
    var u = journey(s);
    s.clicks = 0; // après une action, les clics repartent de zéro
    s.sent = now;
    s.last = now;
    usageSave(s);
    var url = new URL(form.getAttribute("action") || location.pathname, location.href);
    url.searchParams.set("_u", u);
    form.setAttribute("action", url.pathname + url.search);
  }, true);

  // Kanban order: a card is dragged with the mouse within its column (native drag and drop). Delegated to the
  // document: the page content is replaced by the live update. Tried in Chrome by TestDragInBrowser.
  var SAVE_TIMEOUT = 10000; // the page is never frozen longer than this by a save

  function clearMarks() {
    document.querySelectorAll(".drop-before, .drop-after").forEach(function (c) { c.classList.remove("drop-before", "drop-after"); });
    if (drag) drag.before = undefined; // undefined: no drop, null: at the bottom
  }

  function endDrag() {
    if (!drag) return;
    drag.card.classList.remove("dragging");
    clearMarks();
    drag = null;
  }

  function orderMessage(text) {
    var box = document.getElementById("ordre-erreur");
    if (!box) return;
    box.textContent = "";
    if (!text) return;
    var p = document.createElement("p");
    p.className = "msg error"; p.setAttribute("role", "alert"); p.textContent = text;
    box.appendChild(p);
  }

  // A drag counts as one click and one action, joined to the request like a form submission. No page follows, so
  // the "sent" flag is not set.
  function usageDrag() {
    var now = Date.now();
    var s = screen() && usageState(now);
    if (!s) return "";
    s.clicks++;
    s.rank++;
    var u = journey(s);
    s.clicks = 0;
    s.last = now;
    usageSave(s);
    return "?_u=" + encodeURIComponent(u);
  }

  function saveOrder(card, before) {
    var col = card.parentNode, old = card.nextElementSibling;
    var body = new URLSearchParams();
    body.set("avant", before ? before.getAttribute("data-carte") : "0");
    body.set("etape", col.getAttribute("data-step"));
    col.insertBefore(card, before);
    saving = true;
    fetch("/tickets/" + card.getAttribute("data-carte") + "/deplacer" + usageDrag(),
      { method: "POST", headers: { "X-Newton-Direct": "1" }, body: body, signal: AbortSignal.timeout(SAVE_TIMEOUT) })
      .then(function (r) { if (r.status !== 204) throw new Error(String(r.status)); })
      .catch(function () {
        col.insertBefore(card, old);
        orderMessage("Le nouvel ordre n'a pas été enregistré. La carte est revenue à sa place.");
      })
      .then(function () {
        saving = false;
        moves++;
        staleMain = true;
      });
  }

  document.addEventListener("dragstart", function (e) {
    var card = e.target && e.target.closest ? e.target.closest(".card[data-carte]") : null;
    if (!card || card !== e.target) return;
    if (saving) { e.preventDefault(); return; }
    drag = { card: card, before: undefined };
    moves++;
    e.dataTransfer.clearData(); // a link would otherwise carry its address
    e.dataTransfer.setData("text/plain", "");
    e.dataTransfer.effectAllowed = "move";
    // Changing the page during dragstart would cancel the drag in Chrome.
    setTimeout(function () {
      if (!drag || drag.card !== card) return;
      card.classList.add("dragging");
      orderMessage("");
    });
  });

  document.addEventListener("dragover", function (e) {
    if (!drag) return;
    clearMarks();
    var card = drag.card;
    var col = e.target && e.target.closest ? e.target.closest(".col") : null;
    if (col !== card.parentNode) return; // another column or outside the board: the drop is refused
    e.preventDefault();
    var cards = Array.prototype.slice.call(col.querySelectorAll(".card"));
    var next = cards.find(function (c) {
      var r = c.getBoundingClientRect();
      return e.clientY < r.top + r.height / 2;
    }) || null;
    if (next === card || next === card.nextElementSibling) return; // same place: nothing to show nor to save
    drag.before = next;
    if (next) next.classList.add("drop-before");
    else cards[cards.length - 1].classList.add("drop-after");
  });

  // Leaving the window.
  document.addEventListener("dragleave", function (e) { if (!e.relatedTarget) clearMarks(); });

  document.addEventListener("drop", function (e) {
    if (!drag) return;
    e.preventDefault();
    var card = drag.card, before = drag.before;
    endDrag();
    if (before !== undefined) saveOrder(card, before);
  });

  document.addEventListener("dragend", endDrag);

  // With "Rejeter…" open, the mouse selects the text of the reason: the card is not draggable ("toggle" does not
  // bubble: captured).
  document.addEventListener("toggle", function (e) {
    var card = e.target && e.target.closest ? e.target.closest(".card.proposition") : null;
    if (card) card.draggable = !card.querySelector("details[open]");
  }, true);

  // Confirmation of a decision or creation, on the board it sent back to. It goes away by itself; the mouse or the focus on it
  // holds it, and leaving starts the whole delay again. Tried in Chrome by TestReturnToBoardInBrowser.
  var TOAST = 8000;
  (function () {
    var toast = document.querySelector(".toast");
    if (!toast) return;
    // The address asked for it: reloading or coming back must not show it again.
    history.replaceState(history.state, "", document.body.getAttribute("data-path") + location.hash);
    var timer, hovered = false, focused = false;
    function arm() {
      clearTimeout(timer);
      if (!hovered && !focused) timer = setTimeout(function () { toast.classList.add("gone"); }, TOAST);
    }
    toast.addEventListener("mouseenter", function () { hovered = true; arm(); });
    toast.addEventListener("mouseleave", function () { hovered = false; arm(); });
    toast.addEventListener("focusin", function () { focused = true; arm(); });
    toast.addEventListener("focusout", function (e) { focused = toast.contains(e.relatedTarget); arm(); });
    // A page brought back from the browser cache still holds it.
    window.addEventListener("pageshow", function (e) { if (e.persisted) toast.remove(); });
    arm();
  })();

  window.addEventListener("pageshow", function (e) { if (e.persisted) usageArrive(); });
  usageArrive();

  setInterval(check, PERIOD);
  document.addEventListener("visibilitychange", check);
})();
