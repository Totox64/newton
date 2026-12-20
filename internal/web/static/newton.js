// Fiche d'un ticket : on interroge son état toutes les 3 secondes et on recharge la page quand il change.
(function () {
  var el = document.getElementById("ticket");
  if (!el) return;
  var url = "/tickets/" + el.getAttribute("data-id") + "/etat";
  var shown = null;

  // On ne recharge pas sous les doigts de l'utilisateur : ni pendant une saisie, ni si un texte est commencé.
  function typing() {
    var fields = el.querySelectorAll("textarea, input[type=text], input:not([type])");
    for (var i = 0; i < fields.length; i++) {
      if (fields[i] === document.activeElement || fields[i].value !== "") return true;
    }
    return false;
  }

  function check() {
    fetch(url)
      .then(function (r) { return r.ok ? r.text() : null; })
      .then(function (state) {
        if (state === null) return;
        if (shown === null) { shown = state; return; }
        if (state !== shown && !typing()) location.reload();
      })
      .catch(function () {});
  }

  check();
  setInterval(check, 3000);
})();
