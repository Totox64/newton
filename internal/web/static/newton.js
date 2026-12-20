// Fiche d'un ticket : tant qu'une exécution est attendue ou en cours, on interroge l'état
// toutes les 2 secondes et on recharge la page quand il change.
(function () {
  var el = document.getElementById("ticket");
  if (!el || !el.hasAttribute("data-poll")) return;
  var shown = el.getAttribute("data-state");
  var settled = ["question", "failed", "done"];
  // État final déjà affiché : on retire le suivi de l'adresse et on s'arrête.
  if (settled.indexOf(shown) >= 0) {
    history.replaceState(null, "", location.pathname);
    return;
  }
  var tries = 0;
  var timer = setInterval(function () {
    tries += 1;
    // Un ticket resté « en attente » après 30 secondes n'a pas démarré : inutile d'insister.
    if (shown === "idle" && tries > 15) { clearInterval(timer); return; }
    fetch("/tickets/" + el.getAttribute("data-id") + "/etat")
      .then(function (r) { return r.json(); })
      .then(function (s) { if (s.state !== shown) location.reload(); })
      .catch(function () {});
  }, 2000);
})();
