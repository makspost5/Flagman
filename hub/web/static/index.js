// The hub's main page (#101): for a signed-in person, the graphs they own and all graphs on the
// hub, from GET /api/v1/graphs. Someone not signed in keeps the page as it is: a link to sign in.
// Every element is built with createElement and text goes in as text (see web_test.go).
"use strict";
(function () {
  const ru = /^ru\b/i.test(navigator.language || "");
  const tr = ru ? {
    mine: "Мои графы", all: "Все графы на хабе", none: "Пока нет графов. Опубликуйте граф командой fm hub publish ЗАДАЧА.",
    noneMine: "Вы ещё не опубликовали ни одного графа.", untitled: "Без названия", by: "владелец",
    done: function (d, t) { return d + " из " + t + " готово"; }, waiting: function (n) { return "ждут: " + n; },
    updated: "обновлён", signedIn: "Вы вошли как", tokens: "Мои входы fm", failed: "Не удалось загрузить графы: "
  } : {
    mine: "My graphs", all: "All graphs on the hub", none: "No graphs yet. Publish one with fm hub publish TASK.",
    noneMine: "You have not published a graph yet.", untitled: "Untitled", by: "owner",
    done: function (d, t) { return d + " of " + t + " done"; }, waiting: function (n) { return n + " waiting"; },
    updated: "updated", signedIn: "Signed in as", tokens: "My fm sign-ins", failed: "Could not load the graphs: "
  };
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
    const title = g.title || g.key || tr.untitled;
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
  function section(id, title, list, empty) {
    const box = $(id);
    box.querySelector("h2").textContent = title;
    const ul = box.querySelector("ul");
    ul.replaceChildren();
    if (!list.length) ul.appendChild(h("li", "hint", empty));
    list.forEach(function (g) { ul.appendChild(graphItem(g)); });
    box.hidden = false;
  }
  function fail(why) { const e = $("err"); e.textContent = tr.failed + why; e.hidden = false; }

  function why(r) { return r.data && r.data.error && r.data.error.message ? r.data.error.message : String(r.status); }

  call("/api/v1/me").then(function (me) {
    if (me.status === 401) return; // not signed in: the page stays as it is
    if (me.status !== 200 || !me.data) { fail(why(me)); return; }
    document.documentElement.lang = ru ? "ru" : "en";
    $("guest").hidden = true;
    const tokens = h("a", null, tr.tokens);
    tokens.href = "/tokens";
    $("who").replaceChildren(document.createTextNode(tr.signedIn + " " + owner(me.data) + " · "), tokens);
    return call("/api/v1/graphs").then(function (r) {
      if (r.status !== 200 || !r.data || !Array.isArray(r.data.graphs)) { fail(why(r)); return; }
      const all = r.data.graphs;
      section("mine", tr.mine, all.filter(function (g) { return g.mine; }), all.length ? tr.noneMine : tr.none);
      section("all", tr.all, all, tr.none);
    });
  }).catch(function (e) { fail(e && e.message ? e.message : String(e)); });
})();
