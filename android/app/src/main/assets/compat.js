// Sintassi volutamente vecchia: deve girare anche dove il resto dell'app non puo'.
(function () {
  var m = /Chrome\/(\d+)/.exec(navigator.userAgent);
  if (m && +m[1] < 80) {
    document.getElementById('home').textContent = 'Per usare Ponte Remoto aggiorna "Android System WebView" (o Chrome) dal Play Store, poi riapri l\'app.';
  }
  if (!Element.prototype.replaceChildren) {
    Element.prototype.replaceChildren = function () {
      while (this.firstChild) this.removeChild(this.firstChild);
      this.append.apply(this, arguments);
    };
  }
  if (!String.prototype.replaceAll) {
    String.prototype.replaceAll = function (a, b) { return this.split(a).join(b); };
  }
})();
