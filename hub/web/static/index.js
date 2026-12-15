// The hub's main page (#101): for a signed-in person, the graphs they own and all graphs on the
// hub, from GET /api/v1/graphs. Someone not signed in keeps the page as it is: a link to sign in.
// Every element is built with createElement and text goes in as text (see web_test.go).
"use strict";
(function () {
  const labels = { ru: {
    title: "Графы", search: "Найти граф или автора", noResults: "Таких графов нет.",
    mine: "Мои графы", all: "Все графы на хабе", none: "Пока нет графов. Опубликуйте граф командой fm hub publish ЗАДАЧА.",
    noneMine: "Вы ещё не опубликовали ни одного графа.", untitled: "Без названия", by: "владелец",
    done: function (d, t) { return d + " из " + t + " готово"; }, waiting: function (n) { return "ждут: " + n; },
    updated: "обновлён", failed: "Не удалось загрузить графы: "
  }, en: {
    title: "Graphs", search: "Search graphs or owners", noResults: "No matching graphs.",
    mine: "My graphs", all: "All graphs on the hub", none: "No graphs yet. Publish one with fm hub publish TASK.",
    noneMine: "You have not published a graph yet.", untitled: "Untitled", by: "owner",
    done: function (d, t) { return d + " of " + t + " done"; }, waiting: function (n) { return n + " waiting"; },
    updated: "updated", failed: "Could not load the graphs: "
  } };
  let ru = document.documentElement.lang === "ru", tr = ru ? labels.ru : labels.en;
  const $ = function (id) { return document.getElementById(id); };

  function h(tag, cls) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    for (let i = 2; i < arguments.length; i++) {
      const k = arguments[i];
      if (k == null || k === false) continue;
      e.appendChild(typeof k === "object" ? k : document.createTextNode(String(k)));
    }
    return e;
  }
  function call(path) {
    return fetch(path, { credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" } })
      .then(function (r) { return r.json().then(function (d) { return { status: r.status, data: d }; }, function () { return { status: r.status, data: null }; }); });
  }
  function when(stamp) {
    const t = Date.parse(stamp);
    return isNaN(t) ? stamp : new Date(t).toLocaleString(ru ? "ru-RU" : "en-GB", { dateStyle: "medium", timeStyle: "short" });
  }
  function owner(o) { return o.name ? o.name + " (@" + o.login + ")" : "@" + o.login; }

  function graphItem(g) {
    const title = [g.key, g.title].filter(Boolean).join(" · ") || tr.untitled;
    const a = h("a", null, title);
    a.href = "/g/" + encodeURIComponent(g.id);
    const it = g.items || { total: 0, done: 0, waiting: 0 };
    const bits = [tr.done(it.done, it.total)];
    bits.push(tr.by + " " + owner(g.owner), tr.updated + " " + when(g.updated_at));
    const meta = h("div", "hint", it.waiting ? h("span", "needs", "⚑ ", tr.waiting(it.waiting), " · ") : null, bits.join(" · "));
    const bar = h("div", "progress");
    const fill = h("span");
    fill.className = "fill";
    fill.style.width = (it.total ? 100 * it.done / it.total : 0) + "%";
    bar.appendChild(fill);
    return h("li", it.waiting ? "waits" : null, a, bar, meta);
  }
  let graphs = [], mineOnly = true;
  function paint() {
    const mine = graphs.filter(function (g) { return g.mine; });
    $("pageTitle").textContent = tr.title;
    document.title = tr.title + " · Flagman";
    $("mineTab").textContent = tr.mine + "  " + mine.length;
    $("allTab").textContent = tr.all + "  " + graphs.length;
    $("mineTab").setAttribute("aria-pressed", String(mineOnly));
    $("allTab").setAttribute("aria-pressed", String(!mineOnly));
    $("search").placeholder = tr.search;
    $("search").setAttribute("aria-label", tr.search);
    const query = $("search").value.trim().toLowerCase();
    const list = (mineOnly ? mine : graphs).filter(function (g) {
      return [g.key, g.title, owner(g.owner)].join(" ").toLowerCase().includes(query);
    });
    $("mine").hidden = !mineOnly;
    $("all").hidden = mineOnly;
    const ul = $(mineOnly ? "mine" : "all").querySelector("ul");
    ul.replaceChildren();
    if (!list.length) ul.appendChild(h("li", "hint", query ? tr.noResults : graphs.length ? tr.noneMine : tr.none));
    list.forEach(function (g) { ul.appendChild(graphItem(g)); });
  }
  $("mineTab").addEventListener("click", function () { mineOnly = true; paint(); });
  $("allTab").addEventListener("click", function () { mineOnly = false; paint(); });
  $("search").addEventListener("input", paint);
  function fail(why) { const e = $("err"); e.textContent = tr.failed + why; e.hidden = false; }

  function why(r) { return r.data && r.data.error && r.data.error.message ? r.data.error.message : String(r.status); }

  call("/api/v1/me").then(function (me) {
    if (me.status === 401) return; // not signed in: the page stays as it is
    if (me.status !== 200 || !me.data) { fail(why(me)); return; }
    $("guest").hidden = true;
    window.setupProfile(me.data, function (lang) {
      tr = labels[lang];
      ru = lang === "ru";
      if (!$("workspace").hidden) paint();
    });
    return call("/api/v1/graphs").then(function (r) {
      if (r.status !== 200 || !r.data || !Array.isArray(r.data.graphs)) { fail(why(r)); return; }
      graphs = r.data.graphs;
      mineOnly = new URLSearchParams(location.search).get("scope") !== "all" && graphs.some(function (g) { return g.mine; });
      $("workspace").hidden = false;
      paint();
    });
  }).catch(function (e) { fail(e && e.message ? e.message : String(e)); });
})();
