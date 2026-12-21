// Mise à jour en direct. La page lit le compteur de changements du serveur toutes les 2 secondes ;
// s'il a bougé, elle recharge la barre du haut et son contenu en place. Une saisie en cours n'est jamais
// écrasée : tant qu'elle dure, seule la barre suit. Essayé dans Chrome par TestLiveUpdateInBrowser.
(function () {
  "use strict";

  var PERIOD = 2000;
  var seen = Number(document.body.getAttribute("data-version")); // version connue du serveur
  var staleBar = false;  // la barre du haut n'est plus à jour
  var staleMain = false; // le contenu n'est plus à jour
  var busy = false;      // un rechargement est en cours

  // Vrai si l'utilisateur est en train d'écrire ou de choisir : on ne touche alors à rien.
  function typing() {
    var active = document.activeElement;
    if (active && active.matches && active.matches("input:not([type=hidden]), textarea, select")) return true;
    var fields = document.querySelectorAll("main input:not([type=hidden]), main textarea");
    for (var i = 0; i < fields.length; i++) {
      if (fields[i].value !== fields[i].defaultValue) return true;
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

  // Vrai si le contenu ne doit pas être remplacé maintenant : une saisie est en cours,
  // ou la page porte un message ou un formulaire refusé à garder (data-keep).
  function blocked() {
    return document.querySelector("main").hasAttribute("data-keep") || typing();
  }

  function refresh() {
    if (busy) return;
    busy = true;
    // L'adresse à relire est donnée par la page : celle du navigateur peut être celle d'une action
    // (après un formulaire refusé), et « À traiter » y épingle le ticket affiché.
    var path = document.body.getAttribute("data-path") || location.href;
    fetch(path, { cache: "no-store" })
      .then(function (r) {
        if (r.status === 404) { location.href = "/"; return null; } // la page n'existe plus (ticket annulé)
        return r.ok ? r.text() : null;
      })
      .then(function (html) {
        if (html === null) return;
        var doc = new DOMParser().parseFromString(html, "text/html");
        var main = doc.querySelector("main");
        var bar = doc.querySelector("header.bar");
        if (!main || !bar) return;
        var version = Number(doc.body.getAttribute("data-version"));
        if (version > seen) seen = version;

        // La barre du haut ne porte aucune saisie : elle suit toujours.
        document.querySelector("header.bar").innerHTML = bar.innerHTML;
        staleBar = false;
        if (blocked()) return; // le contenu attendra : nouvel essai quand la saisie sera finie

        // Ce que l'utilisateur a déplié ou fait défiler reste en place.
        var open = [];
        document.querySelectorAll("details[open][id]").forEach(function (d) { open.push(d.id); });
        var board = document.querySelector(".board");
        var left = board ? board.scrollLeft : 0;
        var top = window.scrollY;

        document.querySelector("main").innerHTML = main.innerHTML;
        document.title = doc.title;
        document.body.setAttribute("data-path", doc.body.getAttribute("data-path") || "");

        open.forEach(function (id) {
          var d = document.getElementById(id);
          if (d) d.open = true;
        });
        board = document.querySelector(".board");
        if (board) board.scrollLeft = left;
        window.scrollTo(0, top);
        staleMain = false;
      })
      .catch(function () {})
      .then(function () { busy = false; });
  }

  function check() {
    if (document.hidden || busy) return;
    fetch("/version", { cache: "no-store" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (data) {
        if (!data) return;
        if (data.v !== seen) { seen = data.v; staleBar = true; staleMain = true; }
        if (staleBar || (staleMain && !blocked())) refresh();
      })
      .catch(function () {});
  }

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

  setInterval(check, PERIOD);
  document.addEventListener("visibilitychange", check);
})();
