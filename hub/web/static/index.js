// The graph directory uses the hub's signed-in list. A card contains only a small
// sample of the topology. Only opening a graph fetches its full snapshot.
"use strict";
(function () {
  // Where the hub's pages live: "" on the hub; a copy served under a folder (the live demo)
  // sets data-root on <html>.
  const ROOT = document.documentElement.dataset.root || "";
  const labels = {
    ru: {
      archive: "Архив", archiveEmpty: "В архиве пока нет графов", showDone: "Показывать завершённые",
      move: "В архив", restore: "Восстановить", moved: "Граф в архиве", restored: "Граф восстановлен",
      undo: "Отменить", moveFailed: "Не удалось переместить граф. ",
      title: "Графы", search: "Поиск по графам и авторам", noResults: "Графы не найдены",
      all: "Все графы", mine: "Мои", waiting: "Ждут меня", none: "Графов пока нет. Опубликуйте граф командой fm hub publish ЗАДАЧА.",
      clear: "Очистить", reset: "Сбросить фильтры", untitled: "Без названия", failed: "Не удалось загрузить графы. ",
      maps: "Обзор", table: "Таблица", more: "Показать ещё", notes: "Заметки", sample: "Фрагмент",
      done: "Готово", ongoing: "В работе", needs: "Ждут вас", empty: "Нет задач",
      columns: ["Граф", "Состояние", "Прогресс", "Владелец", "Обновлено", "Заметки"]
    },
    en: {
      archive: "Archive", archiveEmpty: "No archived graphs yet", showDone: "Show completed",
      move: "Archive", restore: "Restore", moved: "Graph archived", restored: "Graph restored",
      undo: "Undo", moveFailed: "Could not move graph. ",
      title: "Graphs", search: "Search graphs or owners", noResults: "No matching graphs",
      all: "All graphs", mine: "Mine", waiting: "Needs me", none: "No graphs yet. Publish one with fm hub publish TASK.",
      clear: "Clear", reset: "Clear filters", untitled: "Untitled", failed: "Could not load graphs. ",
      maps: "Overview", table: "Table", more: "Show more", notes: "Notes", sample: "Sample",
      done: "Done", ongoing: "In progress", needs: "Needs you", empty: "No tasks",
      columns: ["Graph", "Status", "Progress", "Owner", "Updated", "Notes"]
    }
  };
  const $ = id => document.getElementById(id);
  const list = $("listing");
  const archived = new URLSearchParams(location.search).get("archived") === "1";
  const completed = $("showCompleted");
  let completedKey, admin, moving = false, noticeTimer;
  let tr = labels.en, layout = "maps", filter = "all", layoutKey;
  function h(tag, cls, ...children) {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    for (const child of children) if (child != null) node.append(child);
    return node;
  }
  function svg(tag, attrs, ...children) {
    const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
    node.append(...children);
    return node;
  }
  const paths = {
    note: "M5 4h15v11l-5 5H5z M15 20v-5h5 M8 8h8 M8 12h5",
    search: "M17 10a7 7 0 1 0-14 0a7 7 0 1 0 14 0ZM15 15l6 6",
    maps: "M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z",
    table: "M4 5h16M4 12h16M4 19h16",
    flag: "M5 21V4m0 1c6-5 8 3 15-1v10c-7 4-9-4-15 1",
    archive: "M3 4h18v5H3z M5 9v11h14V9 M10 13h4",
    restore: "M4 10a8 8 0 1 1 1 7 M4 4v6h6 M12 8v5l3 2",
    back: "M20 12H4 M10 6l-6 6 6 6", cross: "M6 6l12 12M6 18 18 6", check: "m4 12 5 5L20 6"
  };
  function icon(name, size = 16) {
    return svg("svg", { viewBox: "0 0 24 24", width: size, height: size, fill: "none", stroke: "currentColor",
      "stroke-width": 1.7, "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" },
      svg("path", { d: paths[name] }));
  }

  // Layer the sample without recursion. Cyclic components can have no root.
  function positions(preview) {
    const pending = preview.statuses.map(() => 0), next = pending.map(() => []);
    for (const [a, b] of preview.edges) { next[a].push(b); pending[b]++; }
    const todo = new Set(pending.keys()), layers = [];
    while (todo.size) {
      const layer = Array.from(todo).filter(i => !pending[i]);
      if (!layer.length) layer.push(todo.values().next().value);
      for (const i of layer) {
        todo.delete(i);
        for (const child of next[i]) pending[child]--;
      }
      for (let i = 0; i < layer.length; i += 5) layers.push(layer.slice(i, i + 5));
    }
    const points = [];
    layers.forEach(function (layer, col) {
      const x = layers.length === 1 ? 150 : 24 + col * 252 / (layers.length - 1);
      const step = Math.min(35, 102 / layer.length);
      layer.forEach((id, row) => { points[id] = [x, 56 + step * (row - (layer.length - 1) / 2)]; });
    });
    return { points, scale: Math.min(1, 7.5 / layers.length) };
  }
  function miniature(preview) {
    if (!preview || !preview.statuses.length) return h("div", "mini blank", preview ? tr.empty : "—");
    const { points, scale } = positions(preview);
    const drawing = svg("svg", { viewBox: "0 0 300 112", "aria-hidden": "true" });
    for (const [a, b] of preview.edges) {
      const [x, y] = points[a], [u, v] = points[b], mid = (x + u) / 2;
      drawing.append(svg("path", { class: "miniEdge", d: "M" + x + " " + y + " C" + mid + " " + y + " " + mid + " " + v + " " + u + " " + v }));
    }
    for (const [a, b] of preview.conflicts) {
      const [x1, y1] = points[a], [x2, y2] = points[b];
      drawing.append(svg("line", { class: "miniConflict", x1, y1, x2, y2 }));
    }
    preview.statuses.forEach(function (state, i) {
      const [x, y] = points[i];
      const rect = { x: -14, y: -7, width: 28, height: 14, rx: 4 };
      const mark = state === "done" ? "M-4 0l3 3 5-6" : state === "wait-me" ? "M0-4v5 M0 3v1" : "M-8 0h2 M-3 0H7";
      drawing.append(svg("g", { transform: "translate(" + x + "," + y + ") scale(" + scale + ")", class: "m-" + state },
        svg("rect", { ...rect, fill: "var(--tile)" }),
        svg("rect", { ...rect, fill: "currentColor", "fill-opacity": .18, stroke: "currentColor" }),
        svg("path", { d: mark, fill: "none", stroke: "currentColor", "stroke-width": 1.6 })));
    });
    return h("div", "mini", drawing, preview.partial ? h("span", "sample", tr.sample) : null);
  }

  function updated(stamp) {
    const date = new Date(stamp);
    if (isNaN(date.getTime())) return h("span", "time", "—");
    const minutes = Math.max(0, Math.floor((Date.now() - date) / 60000));
    const [unit, divisor] = minutes < 60 ? ["minute", 1] : minutes < 1440 ? ["hour", 60] : ["day", 1440];
    const lang = document.documentElement.lang;
    const when = !minutes ? (lang === "ru" ? "сейчас" : "now") : minutes < 10080 ? new Intl.RelativeTimeFormat(lang, { style: "short", numeric: "auto" }).format(-Math.floor(minutes / divisor), unit)
      : date.toLocaleDateString(lang, { day: "numeric", month: "short" });
    const time = h("time", "time", when);
    time.dateTime = stamp;
    time.title = date.toLocaleString(lang);
    return time;
  }
  function project(g) {
    const { total, done, waiting } = g.items, percent = total ? Math.round(done / total * 100) : 0;
    const flag = waiting ? h("span", "attention", icon("flag", 13), tr.needs + " · " + waiting) :
      !total ? h("span", "hint", tr.empty) : done === total ? h("span", "finished", icon("check", 14), tr.done) :
        h("span", "ongoing", tr.ongoing);
    const title = g.title || g.key || tr.untitled;
    const link = h("a", "openGraph", title);
    link.href = ROOT + "/g/" + encodeURIComponent(g.id);
    const key = h("span", "key", g.title ? g.key : "");
    const heading = h("h2", "", link);
    const bar = h("i");
    bar.style.width = percent + "%";
    const progress = h("div", "progressRow", h("div", "track", bar),
      h("span", "numbers", done + " / " + total), h("b", "", percent + "%"));
    const name = g.owner.name || g.owner.login;
    const initial = Array.from(name)[0] || "?";
    const person = h("span", "person", h("span", "ava a" + initial.codePointAt(0) % 3, initial.toUpperCase()), h("span", "", name));
    person.title = (g.owner.name ? g.owner.name + " " : "") + "@" + g.owner.login;
    const notes = h("a", "nb", h("span", "stat", icon("note", 14), g.preview ? g.preview.notes : "—"));
    notes.href = link.getAttribute("href") + "?notes=1";
    notes.title = tr.notes + " · " + title;
    notes.setAttribute("aria-label", notes.title + (g.preview ? " · " + g.preview.notes : ""));
    const actions = h("div", "graphActions", notes);
    if (g.mine || admin) {
      const button = h("button", "moveGraph", icon(archived ? "restore" : "archive", 16));
      button.title = (archived ? tr.restore : tr.move) + " · " + title;
      button.setAttribute("aria-label", button.title);
      button.addEventListener("click", () => moveGraph(g, !archived));
      actions.append(button);
    }
    if (layout === "maps") {
      return h("article", "project", h("div", "heading", key, flag), heading, miniature(g.preview),
        progress, h("div", "byline", person, updated(g.updated_at), actions));
    }
    return h("article", "project", h("div", "idLabel", key, heading), flag, progress, person,
      updated(g.updated_at), actions);
  }
  const search = $("search");
  let page = [], counts = { all: 0, mine: 0, waiting: 0 }, more = false, offset = 0;
  let controller, timer, account, renderedQuery;
  const cacheKey = "fm-catalog-v1";

  // Retain already loaded pages while clearing out old projects. Adjust the
  // next offset by exactly one. A different search or a concurrent page load
  // needs a fresh result instead of editing the wrong list.
  async function moveGraph(g, target, request = controller, index = page.indexOf(g)) {
    if (moving) return;
    moving = true;
    // The current request can finish and replace the page before the PUT returns.
    const loading = list.hasAttribute("aria-busy");
    const notice = $("notice");
    clearTimeout(noticeTimer);
    notice.hidden = true;
    $("workspace").classList.add("moving");
    try {
      const response = await fetch(ROOT + "/api/v1/graphs/" + encodeURIComponent(g.id) + "/archive", {
        method: "PUT", credentials: "same-origin", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ archived: target })
      });
      if (response.status === 401) { guest(); return; }
      if (!response.ok) throw Error("HTTP " + response.status);
      forget();
      const undo = h("button", "", tr.undo);
      undo.addEventListener("click", () => moveGraph(g, !target, request, index));
      notice.replaceChildren(h("span", "", (target ? tr.moved : tr.restored) + " · " + (g.title || g.key || tr.untitled)), undo);
      notice.hidden = false;
      noticeTimer = setTimeout(() => { notice.hidden = true; notice.replaceChildren(); }, 7000);
      const removing = target !== archived;
      if (loading || request !== controller || request.signal.aborted || list.hasAttribute("aria-busy") ||
          index < 0 || (removing && page.length === 1 && more)) {
        await load();
        return;
      }
      const delta = removing ? -1 : 1;
      offset += delta;
      counts.all += delta;
      if (g.mine) counts.mine += delta;
      if (g.items.waiting) counts.waiting += delta;
      if (removing) page.splice(index, 1);
      else page.splice(index, 0, g);
      if (removing && page.length) {
        list.querySelectorAll(".project")[index].remove();
        paintToolbar();
      } else paint();
    } catch (e) {
      notice.replaceChildren(tr.moveFailed + e.message);
      notice.hidden = false;
      noticeTimer = setTimeout(() => { notice.hidden = true; }, 7000);
    } finally {
      moving = false;
      $("workspace").classList.remove("moving");
    }
  }

  function paintToolbar() {
    for (const b of $("filters").children) {
      b.replaceChildren(tr[b.value], h("small", "", counts[b.value]));
      b.setAttribute("aria-pressed", String(filter === b.value));
    }
    for (const b of $("layouts").children) {
      b.title = tr[b.value];
      b.setAttribute("aria-label", b.title);
      b.setAttribute("aria-pressed", String(layout === b.value));
      b.replaceChildren(icon(b.value), h("span", "", b.title));
    }
    $("more").textContent = tr.more;
    $("more").hidden = !more;
  }

  function paint() {
    paintToolbar();
    list.className = layout;
    list.replaceChildren();
    if (layout === "table" && page.length) list.append(h("div", "columns", ...tr.columns.map(t => h("span", "", t))));
    for (const g of page) list.append(project(g));
    if (!page.length) {
      const filtered = counts.all || !completed.checked || search.value.trim() || filter !== "all";
      const blank = h("div", "empty", filtered ? tr.noResults : archived ? tr.archiveEmpty : tr.none);
      if (filtered) {
        const reset = h("button", "", tr.reset);
        reset.addEventListener("click", function () {
          filter = "all";
          search.value = "";
          completed.checked = true;
          saveCompleted();
          load();
          search.focus();
        });
        blank.append(reset);
      }
      list.append(blank);
    }
  }

  function fail(why) {
    $("err").textContent = tr.failed + why;
    $("err").hidden = false;
  }
  function forget() {
    try { sessionStorage.removeItem(cacheKey); } catch (e) { /* storage disabled */ }
  }
  function guest() {
    forget();
    $("workspace").hidden = true;
    $("notice").replaceChildren();
    $("profile").hidden = true;
    $("guest").hidden = false;
    list.replaceChildren();
  }

  // At most the first page in this tab, for this user. Never display cached
  // content until the hub has authenticated the request and validated its ETag.
  async function load(append = false) {
    clearTimeout(timer);
    if (controller) controller.abort();
    controller = new AbortController();
    const signal = controller.signal;
    // A failed search leaves the previous results visible. Only continue their own query.
    const query = JSON.stringify([filter, search.value.trim(), completed.checked]);
    append = append && query === renderedQuery;
    const params = new URLSearchParams({ preview: "1", scope: filter, limit: "24", offset: append ? String(offset) : "0" });
    if (archived) params.set("archived", "1");
    if (!completed.checked) params.set("show_completed", "0");
    if (search.value.trim()) params.set("q", search.value.trim());
    const path = ROOT + "/api/v1/graphs?" + params;
    $("clear").hidden = !search.value;
    $("more").disabled = true;
    $("err").hidden = true;
    list.setAttribute("aria-busy", "true");
    let cached = null;
    const headers = { Accept: "application/json" };
    if (!append) {
      try {
        const saved = JSON.parse(sessionStorage.getItem(cacheKey));
        if (saved && saved.user === account && saved.path === path && saved.tag && Array.isArray(saved.data.graphs)) {
          cached = saved.data;
          headers["If-None-Match"] = saved.tag;
        }
      } catch (e) { forget(); }
    }
    try {
      const response = await fetch(path, { signal, headers, cache: "no-store", credentials: "same-origin" });
      if (signal.aborted) return;
      if (response.status === 401) { guest(); return; }
      if (!response.ok && response.status !== 304) throw Error("HTTP " + response.status);
      const data = response.status === 304 ? cached : await response.json();
      if (signal.aborted) return;
      if (!data || !Array.isArray(data.graphs) || !data.counts) throw Error("Invalid graph list");
      if (!append && response.status === 200) {
        const tag = response.headers.get("ETag");
        try { sessionStorage.setItem(cacheKey, JSON.stringify({ user: account, path, tag, data })); } catch (e) { forget(); }
      }
      if (!append) { page = []; offset = 0; renderedQuery = query; }
      const seen = new Set(page.map(g => g.id));
      const added = data.graphs.filter(g => !seen.has(g.id));
      page.push(...added);
      offset += data.graphs.length;
      more = !!data.more;
      counts = data.counts;
      $("workspace").hidden = false;
      if (append) {
        paintToolbar();
        list.append(...added.map(project));
      } else paint();
    } catch (e) {
      if (!signal.aborted) fail(e.message);
    } finally {
      if (!signal.aborted) {
        list.removeAttribute("aria-busy");
        $("more").disabled = false;
      }
    }
  }
  function saveCompleted() {
    try { localStorage.setItem(completedKey, completed.checked ? "1" : "0"); } catch (e) { /* storage disabled */ }
  }
  completed.addEventListener("change", function () { saveCompleted(); load(); });
  $("more").addEventListener("click", () => load(true));
  for (const b of $("filters").children) {
    b.addEventListener("click", function () {
      if (filter === b.value && $("err").hidden) return;
      filter = b.value;
      load();
    });
  }
  for (const b of $("layouts").children) {
    b.addEventListener("click", function () {
      if (layout === b.value) return;
      layout = b.value;
      try { localStorage.setItem(layoutKey, layout); } catch (e) { /* storage disabled */ }
      paint();
    });
  }
  $("clear").append(icon("cross", 15));
  $("glass").append(icon("search"));
  $("clear").addEventListener("click", function () { search.value = ""; load(); search.focus(); });
  search.addEventListener("input", function () {
    clearTimeout(timer);
    if (controller) controller.abort();
    $("clear").hidden = !search.value;
    $("more").disabled = true;
    timer = setTimeout(load, 250);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key === "/" && !e.ctrlKey && !e.altKey && !e.metaKey && !document.querySelector("dialog[open]") &&
        document.activeElement !== search && !$("workspace").hidden) { e.preventDefault(); search.focus(); }
  });

  const narrow = matchMedia("(max-width: 630px)");
  function searchHint() {
    search.placeholder = narrow.matches ? (tr === labels.ru ? "Найти граф" : "Find a graph") : tr.search;
  }
  narrow.addEventListener("change", searchHint);

  async function start() {
    const response = await fetch(ROOT + "/api/v1/me", { cache: "no-store", credentials: "same-origin" });
    if (response.status === 401) { guest(); return; }
    if (!response.ok) throw Error("HTTP " + response.status);
    const me = await response.json();
    account = me.id;
    admin = me.role === "admin";
    completedKey = "fm-catalog-completed:" + account;
    try { completed.checked = localStorage.getItem(completedKey) !== "0"; } catch (e) { /* storage disabled */ }
    layoutKey = "fm-catalog-layout:" + account;
    try { if (localStorage.getItem(layoutKey) === "table") layout = "table"; } catch (e) { /* storage disabled */ }
    $("guest").hidden = true;
    window.setupProfile(me, function (lang) {
      tr = labels[lang];
      $("pageTitle").textContent = archived ? tr.archive : tr.title;
      document.title = $("pageTitle").textContent + " · Flagman";
      $("completedLabel").textContent = tr.showDone;
      const link = $("archiveLink");
      link.href = archived ? ROOT + "/" : ROOT + "/?archived=1";
      link.title = archived ? tr.title : tr.archive;
      link.setAttribute("aria-label", link.title);
      link.replaceChildren(icon(archived ? "back" : "archive"), h("span", "", link.title));
      $("brand").title = tr.all;
      $("clear").title = tr.clear;
      $("clear").setAttribute("aria-label", tr.clear);
      searchHint();
      search.setAttribute("aria-label", tr.search);
      if (!$("workspace").hidden) paint();
    });
    await load();
  }
  window.addEventListener("pageshow", function (event) {
    if (!event.persisted) return;
    fetch(ROOT + "/api/v1/me", { cache: "no-store" }).then(r => r.ok ? r.json() : null).then(function (me) {
      if (!me || me.id !== account) location.reload();
      else load();
    }).catch(e => fail(e.message));
  });
  start().catch(e => fail(e.message));
})();
