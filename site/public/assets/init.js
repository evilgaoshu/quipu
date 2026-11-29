// Runs before first paint: resolve theme and language to avoid a flash.
(function () {
  var d = document.documentElement, t = null, l = null;
  try { t = localStorage.getItem("quipu-theme"); l = localStorage.getItem("quipu-lang"); } catch (e) {}
  if (t !== "light" && t !== "dark") {
    t = window.matchMedia && matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }
  d.setAttribute("data-theme", t);
  var q = /[?&]lang=(en|zh)/.exec(location.search);
  if (q) l = q[1];
  if (l !== "en" && l !== "zh") l = /^zh\b/i.test(navigator.language || "") ? "zh" : "en";
  d.setAttribute("data-lang", l);
  if (l === "zh") d.setAttribute("lang", "zh-CN");
})();
