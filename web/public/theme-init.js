// Runs before first paint: resolve theme and language (same storage keys as the site).
(function () {
  var d = document.documentElement, t = null, l = null;
  try { t = localStorage.getItem("quipu-theme"); l = localStorage.getItem("quipu-lang"); } catch (e) {}
  if (t === "light" || t === "dark") d.setAttribute("data-theme", t);
  if (l !== "en" && l !== "zh") l = /^zh\b/i.test(navigator.language || "") ? "zh" : "en";
  d.setAttribute("lang", l === "zh" ? "zh-CN" : "en");
})();
