// Quipu docs: sidebar menu, code copy buttons, heading anchors, the
// on-this-page highlight and search over a prebuilt index. No requests
// beyond /docs/search-index.json on this site.
(function () {
  var root = document.documentElement;
  root.classList.add("docs-js");
  function zh() { return root.getAttribute("data-lang") === "zh"; }

  // ---------------------------------------------------------------- menu
  var sidebar = document.getElementById("docs-sidebar");
  var menuBtn = sidebar && sidebar.querySelector(".docs-menu-btn");
  if (menuBtn) {
    menuBtn.addEventListener("click", function () {
      var open = sidebar.classList.toggle("open");
      menuBtn.setAttribute("aria-expanded", open ? "true" : "false");
    });
  }

  // ---------------------------------------------------------- copy code
  document.querySelectorAll(".docs-content pre").forEach(function (pre) {
    var wrap = document.createElement("div");
    wrap.className = "code-wrap";
    pre.parentNode.insertBefore(wrap, pre);
    wrap.appendChild(pre);
    pre.setAttribute("tabindex", "0");
    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "code-copy";
    btn.textContent = zh() ? "复制" : "Copy";
    btn.setAttribute("aria-label", zh() ? "复制代码" : "Copy code");
    btn.addEventListener("click", function () {
      var text = pre.innerText.replace(/\n$/, "");
      var done = function () {
        btn.textContent = zh() ? "已复制" : "Copied";
        setTimeout(function () { btn.textContent = zh() ? "复制" : "Copy"; }, 1600);
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done, function () {});
      }
    });
    wrap.appendChild(btn);
  });

  // ----------------------------------------------------- heading anchors
  document.querySelectorAll(".docs-content h2[id], .docs-content h3[id]").forEach(function (h) {
    var a = document.createElement("a");
    a.className = "heading-anchor";
    a.href = "#" + h.id;
    a.setAttribute("aria-label", "Link to this section");
    a.textContent = "#";
    h.appendChild(a);
  });

  // ---------------------------------------------------- on this page
  var tocLinks = Array.prototype.slice.call(document.querySelectorAll(".docs-toc a"));
  if (tocLinks.length && "IntersectionObserver" in window) {
    var byId = {};
    tocLinks.forEach(function (a) { byId[decodeURIComponent(a.getAttribute("href").slice(1))] = a; });
    var visible = {};
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) { visible[e.target.id] = e.isIntersecting; });
      var first = null;
      document.querySelectorAll(".docs-content h2[id], .docs-content h3[id]").forEach(function (h) {
        if (!first && visible[h.id] && byId[h.id]) first = h.id;
      });
      if (first) {
        tocLinks.forEach(function (a) { a.classList.remove("is-active"); });
        byId[first].classList.add("is-active");
      }
    }, { rootMargin: "-70px 0px -60% 0px" });
    Object.keys(byId).forEach(function (id) {
      var h = document.getElementById(id);
      if (h) io.observe(h);
    });
  }

  // -------------------------------------------------------------- search
  var input = document.getElementById("docs-q");
  var results = document.getElementById("docs-results");
  if (!input || !results) return;
  var form = input.form;
  if (form) form.addEventListener("submit", function (e) {
    e.preventDefault();
    var first = results.querySelector("a");
    if (first) location.href = first.href;
  });
  var index = null, loading = null;
  function load() {
    if (index || loading) return loading;
    loading = fetch("/docs/search-index.json").then(function (r) { return r.json(); }).then(function (d) {
      index = d.map(function (e) {
        return { e: e, hay: (e.t + " " + (e.s || "") + " " + e.x).toLowerCase(), head: ((e.s || e.t)).toLowerCase() };
      });
    }).catch(function () { index = []; });
    return loading;
  }
  function esc(s) {
    return String(s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }
  function snippet(text, term) {
    var i = text.toLowerCase().indexOf(term);
    var start = Math.max(0, i - 40);
    var s = (start > 0 ? "…" : "") + text.slice(start, start + 150) + (text.length > start + 150 ? "…" : "");
    if (i < 0) return esc(s);
    var j = s.toLowerCase().indexOf(term);
    return esc(s.slice(0, j)) + "<mark>" + esc(s.slice(j, j + term.length)) + "</mark>" + esc(s.slice(j + term.length));
  }
  function search(q) {
    var terms = q.toLowerCase().split(/\s+/).filter(Boolean);
    if (!terms.length) { results.hidden = true; results.innerHTML = ""; return; }
    var hits = [];
    index.forEach(function (it) {
      var score = 0;
      for (var k = 0; k < terms.length; k++) {
        var t = terms[k];
        if (it.hay.indexOf(t) < 0) return;
        if (it.head.indexOf(t) >= 0) score += 10;
        if (it.e.t.toLowerCase().indexOf(t) >= 0) score += 3;
        score += 1;
      }
      if (!it.e.s) score += 2;
      hits.push({ it: it, score: score });
    });
    hits.sort(function (a, b) { return b.score - a.score; });
    hits = hits.slice(0, 12);
    if (!hits.length) {
      results.innerHTML = "<p>" + (zh() ? "没有结果。" : "No results.") + "</p>";
    } else {
      results.innerHTML = '<p class="sr-only">' + hits.length + " results</p><ol>" + hits.map(function (h) {
        var e = h.it.e;
        return '<li><a href="' + esc(e.u) + '"><span class="r-title">' + esc(e.s || e.t) + "</span>" +
          (e.s ? '<span class="r-page">' + esc(e.t) + "</span>" : "") +
          '<span class="r-text">' + snippet(e.x, terms[0]) + "</span></a></li>";
      }).join("") + "</ol>";
    }
    results.hidden = false;
  }
  var timer = null;
  input.addEventListener("focus", load);
  input.addEventListener("input", function () {
    clearTimeout(timer);
    timer = setTimeout(function () { (load() || Promise.resolve()).then(function () { search(input.value.trim()); }); }, 80);
  });
  input.addEventListener("keydown", function (e) {
    if (e.key === "Escape") { input.value = ""; search(""); }
    if (e.key === "ArrowDown") {
      var first = results.querySelector("a");
      if (first) { e.preventDefault(); first.focus(); }
    }
  });
  results.addEventListener("keydown", function (e) {
    var links = Array.prototype.slice.call(results.querySelectorAll("a"));
    var i = links.indexOf(document.activeElement);
    if (e.key === "ArrowDown" && i < links.length - 1) { e.preventDefault(); links[i + 1].focus(); }
    if (e.key === "ArrowUp") { e.preventDefault(); if (i > 0) links[i - 1].focus(); else input.focus(); }
    if (e.key === "Escape") { input.focus(); }
  });
  document.addEventListener("keydown", function (e) {
    if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey) return;
    var t = e.target;
    if (t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.isContentEditable)) return;
    e.preventDefault();
    if (sidebar && !sidebar.classList.contains("open") && menuBtn && getComputedStyle(menuBtn).display !== "none") menuBtn.click();
    input.focus();
  });
})();
