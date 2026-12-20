// Mise à jour en direct. La page lit le compteur de changements du serveur toutes les 2 secondes ;
// s'il a bougé, elle recharge son contenu en place. Une saisie en cours n'est jamais écrasée.
(function () {
  "use strict";

  var PERIOD = 2000;
  var seen = Number(document.body.getAttribute("data-version")); // version affichée
  var stale = false; // un changement attend d'être affiché
  var busy = false;  // un rechargement est en cours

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

  function refresh() {
    busy = true;
    fetch(location.href, { cache: "no-store" })
      .then(function (r) {
        if (r.status === 404) { location.href = "/"; return null; } // la page n'existe plus (ticket annulé)
        return r.ok ? r.text() : null;
      })
      .then(function (html) {
        if (html === null || typing()) return;
        var doc = new DOMParser().parseFromString(html, "text/html");
        var main = doc.querySelector("main");
        var bar = doc.querySelector("header.bar");
        if (!main || !bar) return;

        // Ce que l'utilisateur a déplié ou fait défiler reste en place.
        var open = [];
        document.querySelectorAll("details[open][id]").forEach(function (d) { open.push(d.id); });
        var board = document.querySelector(".board");
        var left = board ? board.scrollLeft : 0;
        var top = window.scrollY;

        document.querySelector("header.bar").innerHTML = bar.innerHTML;
        document.querySelector("main").innerHTML = main.innerHTML;
        document.title = doc.title;

        open.forEach(function (id) {
          var d = document.getElementById(id);
          if (d) d.open = true;
        });
        board = document.querySelector(".board");
        if (board) board.scrollLeft = left;
        window.scrollTo(0, top);

        var version = Number(doc.body.getAttribute("data-version"));
        if (version > seen) seen = version;
        stale = false;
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
        if (data.v !== seen) { seen = data.v; stale = true; }
        if (stale && !typing()) refresh();
      })
      .catch(function () {});
  }

  setInterval(check, PERIOD);
  document.addEventListener("visibilitychange", check);
})();
