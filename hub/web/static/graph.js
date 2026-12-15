// The web page of a graph on the hub, /g/{id}: the graph and its list, the item card with
// the item's journal, answers to wait-me questions and comments, moves of the item's status
// and stage and its history. Data comes from the protocol (docs/hub/protocol.md): the stream
// for changes, GET for the snapshot and the history.
//
// Everything a person wrote (titles, notes, questions, entries, names) is untrusted. This
// file never parses text as HTML: it builds every element with createElement and sets text
// with text nodes; links are made only from http and https URLs. hub/web/web_test.go fails
// on innerHTML and its relatives.
//
// The layout of the graph is the one of the local page, plugin/page/taskgraph.html; it is
// ported here function by function (layers by dependency depth, fewer crossings, one track
// per bent arrow). A change to the layout there belongs here too.
(function () {
  "use strict";

  const I18N = {
    ru: {
      overview: "Сводка графа", theme: "Сменить тему", full: "Во весь экран (F)", left: "Осталось",
      stagesDone: "Пройдено стадий", needsYou: "Ждут вас",
      title: "Граф",
      state: { "wait-me": "Ждёт ответа", doing: "В работе", review: "На ревью", ready: "Можно начать", blocked: "Ждёт других", done: "Готово",
        todo: "Не начата" },
      answered: "Ответ получен, ждёт агента",
      due: "срок",
      count: function (n) { return "пунктов " + n; },
      updated: function (ago) { return "обновлено " + ago; },
      ago: function (min) {
        return min < 1 ? "только что" : min < 60 ? min + " мин назад" : min < 1440 ? Math.floor(min / 60) + " ч назад" : Math.floor(min / 1440) + " дн назад";
      },
      span: function (min) { return min < 60 ? min + " мин" : min < 1440 ? Math.floor(min / 60) + " ч" : Math.floor(min / 1440) + " дн"; },
      stale: function (span) { return "Хаб не получал обновлений от владельца " + span + ": граф может быть устаревшим."; },
      conn: "Нет связи с хабом, переподключаюсь…",
      gone: "Этого графа нет на хабе: его удалили или ссылка неверна.",
      loading: "Загрузка…",
      failed: function (m) { return "Не удалось загрузить граф: " + m; },
      owner: "владелец",
      signOut: "Выйти",
      sessions: "Сессии", changes: "Последние изменения",
      allGraphs: "Все графы", tabGraph: "Граф", tabList: "Список",
      dirLr: "→ Слева направо", dirLrTip: "Зависимости слева направо",
      dirTb: "↓ Сверху вниз", dirTbTip: "Зависимости сверху вниз",
      zoomIn: "Приблизить", zoomOut: "Отдалить", fit: "Вписать", fitTip: "Показать весь граф",
      help: "колесо — масштаб · зажать и тянуть — двигать · клик по пустому месту — снять выделение",
      empty: "Пунктов пока нет.",
      waiting: "Ждут ответа:", answeredList: "Ответ получен, ждут агента:", inReview: "На ревью:",
      free: "Свободны и без сессии:", waitOthers: "Ждут других:",
      conflict: "не стоит вести без договорённости:",
      and: "и",
      queue: "очередь:", noSession: "без сессии", session: "сессия",
      ask: "Вопрос:", dependsOn: "Зависит от",
      need: function (stage, part) { return "— нужно «" + stage + "»" + (part ? ", частично" : ""); },
      dependents: "От него зависят", conflicts: "Конфликты", details: "Подробности", links: "Ссылки",
      waitsFor: "ждёт: ",
      notes: "Заметки", graphNotes: "Заметки ко всему графу", noNotes: "Заметок пока нет.",
      notesBtn: function (n) { return "💬 Заметки" + (n ? " (" + n + ")" : ""); }, writeNote: "Написать заметку", close: "Закрыть",
      pick: "Выберите пункт на графе или в списке, чтобы увидеть его карточку.",
      kind: { decision: "решение", question: "вопрос", answer: "ответ", handoff: "передача", blocker: "блокер", comment: "комментарий", move: "перенос" },
      viaAgent: "через агента",
      hiddenEntry: "Запись скрыта.",
      replyTo: function (n) { return "в ответ на #" + n; },
      aboutItem: function (id) { return "к пункту " + id; },
      answerPh: "Ответ на вопрос или комментарий…", commentPh: "Комментарий…",
      answerBtn: "Ответить", commentBtn: "Комментировать",
      sending: "Отправляю…",
      tooLong: function (n, max) { return n + " байт из " + max + ": сократите текст."; },
      offline: "Не отправлено: нет связи с хабом. Текст на месте, попробуйте ещё раз.",
      itemGone: "Этого пункта уже нет в графе: запись не отправлена.",
      refused: function (m) { return "Хаб не принял запись: " + m; },
      status: { todo: "не начата", doing: "в работе", "wait-me": "ждёт ответа", review: "на ревью", done: "готово" },
      moveTitle: "Статус и стадия", statusLabel: "Статус", stageLabel: "Пройденная стадия", noStage: "ни одной",
      stageOf: function (name) { return "стадия " + name; },
      questionPh: "Вопрос к владельцу: обязателен, когда пункт ждёт ответа…", notePh: "Заметка, если нужна…",
      moveBtn: "Перенести",
      moveHelp: "Изменение применит fm владельца при следующей синхронизации. Если владелец уже изменил пункт, останется его вариант.",
      graphChanged: "Граф изменился, пока вы выбирали: проверьте и повторите.",
      pending: function (to) { return "Ждёт fm владельца: → " + to; },
      notApplied: function (to) { return "Не применено: владелец изменил пункт (просили → " + to + ")"; },
      pendingMark: "ждёт fm",
      history: "История", noHistory: "Изменений статуса и стадии пока нет.", olderHistory: "Есть и более старые изменения.",
      byOwner: function (who) { return who + ", владелец в своём графе"; },
      byMove: function (who, seq) { return who + " с хаба, #" + seq; },
      appeared: "появился", removed: "удалён"
    },
    en: {
      overview: "Graph overview", theme: "Switch theme", full: "Full screen (F)", left: "Remaining",
      stagesDone: "Stages reached", needsYou: "Waiting",
      title: "Graph",
      state: { "wait-me": "Waiting for an answer", doing: "In progress", review: "In review", ready: "Ready to start", blocked: "Waiting on others",
        done: "Done", todo: "Not started" },
      answered: "Answered, waiting for the agent",
      due: "due",
      count: function (n) { return n + " items"; },
      updated: function (ago) { return "updated " + ago; },
      ago: function (min) {
        return min < 1 ? "just now" : min < 60 ? min + " min ago" : min < 1440 ? Math.floor(min / 60) + " h ago" : Math.floor(min / 1440) + " d ago";
      },
      span: function (min) { return min < 60 ? min + " min" : min < 1440 ? Math.floor(min / 60) + " h" : Math.floor(min / 1440) + " d"; },
      stale: function (span) { return "The hub has had nothing from the owner for " + span + ": the graph may be out of date."; },
      conn: "Lost the connection to the hub, reconnecting…",
      gone: "There is no such graph on the hub: it was deleted, or the link is wrong.",
      loading: "Loading…",
      failed: function (m) { return "Could not load the graph: " + m; },
      owner: "owner",
      signOut: "Sign out",
      sessions: "Sessions", changes: "Recent changes",
      allGraphs: "All graphs", tabGraph: "Graph", tabList: "List",
      dirLr: "→ Left to right", dirLrTip: "Dependencies left to right",
      dirTb: "↓ Top to bottom", dirTbTip: "Dependencies top to bottom",
      zoomIn: "Zoom in", zoomOut: "Zoom out", fit: "Fit", fitTip: "Show the whole graph",
      help: "wheel — zoom · press and drag — move · click on empty space — clear selection",
      empty: "No items yet.",
      waiting: "Waiting for an answer:", answeredList: "Answered, waiting for the agent:", inReview: "In review:",
      free: "Free and without a session:", waitOthers: "Waiting on others:",
      conflict: "should not run without an agreement:",
      and: "and",
      queue: "queue:", noSession: "no session", session: "session",
      ask: "Question:", dependsOn: "Depends on",
      need: function (stage, part) { return "— needs “" + stage + "”" + (part ? ", partly" : ""); },
      dependents: "Needed by", conflicts: "Conflicts", details: "Details", links: "Links",
      waitsFor: "waits for: ",
      notes: "Notes", graphNotes: "Notes on the whole graph", noNotes: "No notes yet.",
      notesBtn: function (n) { return "💬 Notes" + (n ? " (" + n + ")" : ""); }, writeNote: "Write a note", close: "Close",
      pick: "Pick an item in the graph or the list to see its card.",
      kind: { decision: "decision", question: "question", answer: "answer", handoff: "handoff", blocker: "blocker", comment: "comment", move: "move" },
      viaAgent: "via agent",
      hiddenEntry: "This entry was hidden.",
      replyTo: function (n) { return "in reply to #" + n; },
      aboutItem: function (id) { return "on item " + id; },
      answerPh: "An answer to the question, or a comment…", commentPh: "A comment…",
      answerBtn: "Answer", commentBtn: "Comment",
      sending: "Sending…",
      tooLong: function (n, max) { return n + " bytes of " + max + ": make it shorter."; },
      offline: "Not sent: no connection to the hub. The text is still here; try again.",
      itemGone: "This item is no longer in the graph: the note was not sent.",
      refused: function (m) { return "The hub did not take it: " + m; },
      status: { todo: "not started", doing: "in progress", "wait-me": "waiting for an answer", review: "in review", done: "done" },
      moveTitle: "Status and stage", statusLabel: "Status", stageLabel: "Stage reached", noStage: "none yet",
      stageOf: function (name) { return "stage " + name; },
      questionPh: "A question for the owner: needed when the item waits for an answer…", notePh: "A note, if you like…",
      moveBtn: "Move",
      moveHelp: "The owner's fm applies the change at its next sync. If the owner has changed the item meanwhile, their version stays.",
      graphChanged: "The graph changed while you were choosing: check and try again.",
      pending: function (to) { return "Waiting for the owner's fm: → " + to; },
      notApplied: function (to) { return "Not applied: the owner changed the item (asked → " + to + ")"; },
      pendingMark: "waiting for fm",
      history: "History", noHistory: "No changes of status or stage yet.", olderHistory: "There are older changes too.",
      byOwner: function (who) { return who + ", the owner, in their graph"; },
      byMove: function (who, seq) { return who + " on the hub, #" + seq; },
      appeared: "added", removed: "removed"
    }
  };
  const STATUSES = ["todo", "doing", "wait-me", "review", "done"]; // snapshot-fields.json, items[].status
  const ORDER = ["wait-me", "doing", "review", "ready", "blocked", "done"];
  const BAR_ORDER = ["done", "doing", "review", "wait-me", "ready", "blocked"];
  const BODY_MAX = 4096; // bytes of UTF-8, protocol "Entry"
  const STALE_MIN = 30; // minutes without the owner's fm before the page says so
  const SVG = "http://www.w3.org/2000/svg";

  // ---- DOM: elements from code, text from data, never HTML from strings ----

  // h("div", {class: "x"}, child, "text", [more]) makes an element. Attribute names come
  // from this file only; values are set with setAttribute, never parsed as markup.
  function make(ns, tag, attrs, kids) {
    const e = ns ? document.createElementNS(ns, tag) : document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        const v = attrs[k];
        if (v == null || v === false) return;
        if (/^on/i.test(k) || /^(style|href|src|xlink:href|formaction)$/i.test(k)) throw new Error("attribute " + k + " is not set this way");
        e.setAttribute(k, v === true ? "" : String(v));
      });
    }
    add(e, kids);
    return e;
  }
  function h(tag, attrs) { return make(null, tag, attrs, Array.prototype.slice.call(arguments, 2)); }
  function s(tag, attrs) { return make(SVG, tag, attrs, Array.prototype.slice.call(arguments, 2)); }
  function add(e, k) {
    if (k == null || k === false) return;
    if (Array.isArray(k)) { k.forEach(function (x) { add(e, x); }); return; }
    e.appendChild(typeof k === "object" && k.nodeType ? k : document.createTextNode(String(k)));
  }
  function fill(e) { e.replaceChildren(); add(e, Array.prototype.slice.call(arguments, 1)); }
  // A link only for an absolute http or https URL; anything else stays plain text.
  function link(href, label) {
    let u = null;
    try { u = new URL(String(href)); } catch (e) { u = null; }
    if (!u || (u.protocol !== "http:" && u.protocol !== "https:")) return h("span", null, label);
    const a = h("a", { target: "_blank", rel: "noopener noreferrer" }, label);
    a.href = u.href;
    return a;
  }
  function ref(id) { return h("button", { type: "button", class: "ref", "data-go": id }, id); }
  function refs(ids, sep) {
    const out = [];
    ids.forEach(function (id, i) { if (i) out.push(sep == null ? " " : sep); out.push(ref(id)); });
    return out;
  }
  const $ = function (id) { return document.getElementById(id); };
  const store = {
    get: function (k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
    set: function (k, v) { try { localStorage.setItem(k, v); } catch (e) { } }
  };
  // Tables keyed by ids from the graph: ids are any text, "__proto__" and "constructor" included.
  const dict = function () { return Object.create(null); };
  const own = function (o, k) { return o != null && Object.prototype.hasOwnProperty.call(o, k); };
  const oneOf = function (v, allowed) { return allowed.indexOf(v) >= 0 ? v : null; };
  function trunc(x, n) { x = String(x == null ? "" : x); return x.length > n ? x.slice(0, n - 1) + "…" : x; }
  function minutesSince(iso) {
    const t = Date.parse(iso || "");
    return isNaN(t) ? null : Math.max(0, Math.floor((Date.now() - t) / 60000));
  }
  function clock(iso) {
    const t = new Date(iso || "");
    if (isNaN(t)) return "";
    const pad = function (n) { return (n < 10 ? "0" : "") + n; };
    const hm = pad(t.getHours()) + ":" + pad(t.getMinutes());
    return t.toDateString() === new Date().toDateString() ? hm : t.getFullYear() + "-" + pad(t.getMonth() + 1) + "-" + pad(t.getDate()) + " " + hm;
  }
  function person(u) {
    if (!u) return "";
    return "@" + u.login + (u.name ? " (" + u.name + ")" : "");
  }

  // ---- state ----

  const m = /^\/g\/([a-z0-9]{1,64})\/?$/.exec(location.pathname);
  const graphId = m ? m[1] : null;
  const api = function (rest) { return "/api/v1/graphs/" + graphId + (rest || ""); };
  let hash = ""; try { hash = decodeURIComponent(location.hash.slice(1)); } catch (e) { }
  const view = {
    lang: oneOf(store.get("fm-lang"), ["ru", "en"]),
    dir: oneOf(store.get("fm-dir"), ["lr", "tb"]) || (innerWidth < 680 ? "tb" : "lr"),
    tab: oneOf(store.get("fm-tab"), ["graph", "list"]) || "graph",
    sel: hash || null,
    notes: false, // the notes on the whole graph are open
    moved: false // the user panned or zoomed: a redraw keeps the viewBox
  };
  let tr = I18N.en;
  let me = null, meta = null, snap = null, gone = false;
  const entries = new Map(); // seq -> entry, hide records included
  let maxSeq = 0;
  let G = null, STAGES = [], LAST = -1, byId = dict(), sessById = dict(), groupIdx = dict(), dependents = dict(), counts = dict();
  let depth = dict(), cols = [], answeredBy = dict(), lastMove = dict();
  let hist = null; // the history of the open card's item: {id, rev, changes, more}

  // The graph and list keep their viewport when a panel opens.
  const info = $("info");
  let focusedConflict = null;
  function liveConflict(c) {
    return byId[c.a] && byId[c.b] && byId[c.a].state !== "done" && byId[c.b].state !== "done";
  }
  function stageProgress(it) {
    const n = it.status === "done" ? STAGES.length : (Number.isInteger(it.stage) ? it.stage + 1 : 0);
    return tr.stagesDone + " " + n + " / " + STAGES.length;
  }
  function updateOverview() {
    const total = G.items.length, done = counts.done || 0;
    $("percentage").textContent = (total ? Math.round(done * 100 / total) : 0) + "%";
    $("completed").textContent = done + " / " + total;
    $("remaining").textContent = tr.left + " " + (total - done);
    $("totals").textContent = tr.state.done + " " + done + " / " + total + " · " + $("remaining").textContent;
    $("infoTitle").textContent = $("title").textContent;
    $("infoBar").replaceChildren(...Array.from($("bar").children, function (n) { return n.cloneNode(true); }));
    $("infoLegend").replaceChildren(...Array.from($("legend").children, function (n) { return n.cloneNode(true); }));
    const waiting = G.items.filter(function (it) { return it.state === "wait-me" && !it.answered; });
    const attention = $("attention");
    attention.hidden = !waiting.length;
    attention.textContent = "⚑ " + tr.needsYou + " " + waiting.length;
    const conflicts = (G.conflicts || []).filter(liveConflict);
    $("conflicts").hidden = !conflicts.length;
    $("conflicts").textContent = "⚠ " + tr.conflicts + " " + conflicts.length;
    $("hints").querySelectorAll("li").forEach(function (li) {
      li.classList.toggle("warning", !!li.querySelector(".warn"));
    });
    if (!info.hidden) focusConflict(conflicts, focusedConflict);
  }
  function focusConflict(pairs, conflict) {
    const index = conflict === true ? 0 : pairs.findIndex(function (c) {
      return conflict && c.a === conflict.a && c.b === conflict.b;
    });
    focusedConflict = pairs[index] || null;
    const rows = $("hints").querySelectorAll(".warning");
    rows.forEach(function (row, i) { row.classList.toggle("current", i === index); });
    return rows[index];
  }
  function showInfo(conflict) {
    if (!G) return;
    closePanels();
    info.hidden = false;
    const at = focusConflict((G.conflicts || []).filter(liveConflict), conflict);
    highlight(null);
    info.scrollTop = at ? at.offsetTop - 48 : 0;
    $("dismiss").focus({ preventScroll: true });
  }
  function closePanels() {
    info.hidden = true;
    if (!$("detail").hidden) clearSelection();
    else if (G) highlight(null);
  }
  $("dismiss").addEventListener("click", function () { closePanels(); $("title").focus(); });
  ["title", "summary", "conflicts"].forEach(function (id) {
    $(id).addEventListener("click", function () {
      if (!info.hidden && id !== "conflicts") closePanels(); else showInfo(id === "conflicts");
    });
  });
  $("attention").addEventListener("click", function () {
    const waiting = G.items.filter(function (it) { return it.state === "wait-me" && !it.answered; });
    const i = waiting.findIndex(function (it) { return it.id === view.sel; });
    if (waiting.length) select(waiting[(i + 1) % waiting.length].id);
  });
  const systemTheme = matchMedia("(prefers-color-scheme: dark)");
  function applyTheme() {
    const theme = oneOf(store.get("fm-theme"), ["dark", "light"]);
    document.documentElement.dataset.theme = theme || (systemTheme.matches ? "dark" : "light");
  }
  applyTheme();
  systemTheme.addEventListener("change", applyTheme);
  $("theme").addEventListener("click", function () {
    const root = document.documentElement;
    root.dataset.theme = root.dataset.theme === "dark" ? "light" : "dark";
    store.set("fm-theme", root.dataset.theme);
  });
  function focusMode(on) {
    document.body.classList.toggle("focus", on);
    $("restore").hidden = !on;
    if (view.tab === "graph") fit();
  }
  async function toggleFull() {
    if (document.body.classList.contains("focus")) {
      focusMode(false);
      if (document.fullscreenElement) await document.exitFullscreen();
      return;
    }
    closePanels();
    if (view.tab !== "graph") setTab("graph");
    focusMode(true);
    try { await document.documentElement.requestFullscreen(); } catch (e) { /* keep the compact view */ }
  }
  $("full").addEventListener("click", toggleFull);
  $("restore").addEventListener("click", toggleFull);
  document.addEventListener("fullscreenchange", function () { focusMode(!!document.fullscreenElement); });
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") {
      if (!info.hidden || !$("detail").hidden) closePanels();
      else if (document.body.classList.contains("focus")) toggleFull();
      return;
    }
    if (!(e.target instanceof Element) || e.ctrlKey || e.altKey || e.metaKey || e.target.closest("textarea, input, select, [contenteditable]")) return;
    if (e.code === "KeyF" && !e.repeat) toggleFull();
    if (view.tab !== "graph") return;
    if (e.key === "0") fit();
    if (e.key === "+" || e.key === "-") zoomAt(box.clientWidth / 2, box.clientHeight / 2, e.key === "+" ? 1.25 : 0.8);
    if ((e.key === "Enter" || e.key === " ") && e.target.matches(".node, .cfl")) {
      e.preventDefault();
      if (e.target.matches(".node")) select(e.target.dataset.id);
      else showInfo(e.target.dataset);
    }
  });

  // SVG text does not ellipsize. Keep long ids, translations and stage counts inside their node.
  // Measure labels together, then constrain the ones that would overlap.
  function sizeNodes() {
    if (!box.clientWidth) return;
    const limits = { nid: 0.4, nmeta: 0.48, ntitle: 0.89, nstate: 0.54 };
    const changes = [];
    box.querySelectorAll("text[textLength]").forEach(function (t) { t.removeAttribute("textLength"); });
    box.querySelectorAll(".node").forEach(function (node) {
      const width = Number(node.querySelector(".box").getAttribute("width"));
      node.querySelectorAll("text").forEach(function (txt) {
        const limit = width * limits[txt.classList.contains("nstate") ? "nstate" : txt.classList[0]];
        if (txt.getComputedTextLength() > limit) changes.push([txt, limit]);
      });
    });
    changes.forEach(function (pair) {
      pair[0].setAttribute("textLength", pair[1]);
      pair[0].setAttribute("lengthAdjust", "spacingAndGlyphs");
    });
  }

  function langOf() {
    const l = view.lang || (G && G.lang);
    return l === "ru" || l === "en" ? l : "en";
  }
  function applyStatic() {
    const lang = langOf();
    tr = I18N[lang];
    document.documentElement.lang = lang;
    document.querySelectorAll("[data-t]").forEach(function (e) { e.textContent = tr[e.dataset.t]; });
    document.querySelectorAll("[data-tt]").forEach(function (e) {
      e.title = tr[e.dataset.tt];
      if (e.id !== "title" && e.id !== "summary") e.setAttribute("aria-label", e.title);
    });
    document.querySelectorAll("[data-lang]").forEach(function (b) { b.classList.toggle("on", b.dataset.lang === lang); });
  }
  function setTitle() {
    const T = (G && G.task) || {};
    const n = G ? G.items.filter(function (it) { return it.state === "wait-me" && !it.answered; }).length : 0;
    document.title = (n ? "(" + n + ") " : "") + (T.key ? T.key + " · " : "") + (T.title || tr.title) + " · Flagman";
  }
  function showError(text) { const e = $("err"); e.hidden = !text; e.textContent = text || ""; }

  // ---- model, as in the local page ----

  function depMet(d) {
    const t = byId[d.id]; if (!t) return false;
    const need = d.stage == null ? LAST : d.stage;
    return t.status === "done" || t.stage >= need;
  }
  function stateOf(it) {
    if (it.status === "done") return "done";
    if (it.status === "wait-me") return "wait-me";
    if (it.status === "doing") return "doing";
    if (it.status === "review") return "review";
    const hard = (it.deps || []).filter(function (d) { return d.kind !== "part"; });
    return hard.every(depMet) ? "ready" : "blocked";
  }
  function sessionStateOf(x) {
    const mine = G.items.filter(function (it) { return it.session === x.id; }).map(function (it) { return it.id; });
    (x.queue || []).forEach(function (id) { if (byId[id] && mine.indexOf(id) < 0) mine.push(id); });
    const got = mine.map(function (id) { return byId[id].state; });
    const has = function (v) { return got.indexOf(v) >= 0; };
    if (has("wait-me")) return "wait-me";
    if (has("doing")) return "doing";
    if (got.length && got.every(function (v) { return v === "done"; })) return "done";
    if (has("review")) return "review";
    return "todo";
  }
  function conflictsOf(id) { return (G.conflicts || []).filter(function (c) { return (c.a === id || c.b === id) && liveConflict(c); }); }
  function stageName(n) { return n == null ? STAGES[LAST] : STAGES[n]; }
  function stateLabel(it) { return it.answered ? tr.answered : tr.state[it.state]; }
  // A place of an item ({status, stage}) in words: "done, stage review".
  function placeText(p) {
    if (!p) return "";
    const st = own(tr.status, p.status) ? tr.status[p.status] : String(p.status);
    return st + ", " + tr.stageOf(p.stage >= 0 && p.stage < STAGES.length ? STAGES[p.stage] : tr.noStage);
  }
  function stageOfItem(it) { return typeof it.stage === "number" ? it.stage : -1; }
  function isAt(it, p) { return !!p && it.status === p.status && stageOfItem(it) === p.stage; }

  function buildModel() {
    G.items = G.items || [];
    STAGES = G.stages || []; LAST = STAGES.length - 1;
    byId = dict(); G.items.forEach(function (it, i) { it.idx = i; byId[it.id] = it; });
    sessById = dict(); (G.sessions || []).forEach(function (x) { sessById[x.id] = x; });
    groupIdx = dict(); (G.groups || []).forEach(function (g, i) { groupIdx[g.id] = i; });
    G.items.forEach(function (it) { it.state = stateOf(it); });
    (G.sessions || []).forEach(function (x) { x.state = sessionStateOf(x); });
    dependents = dict(); G.items.forEach(function (it) { (it.deps || []).forEach(function (d) { (dependents[d.id] = dependents[d.id] || []).push({ id: it.id, dep: d }); }); });
    counts = dict(); ORDER.forEach(function (x) { counts[x] = 0; }); G.items.forEach(function (it) { counts[it.state]++; });
    depth = dict();
    const depthOf = function (id, seen) {
      if (depth[id] != null) return depth[id];
      seen = seen || dict(); if (seen[id]) return 0; seen[id] = true;
      const ds = (byId[id].deps || []).filter(function (d) { return byId[d.id]; });
      depth[id] = ds.length ? 1 + Math.max.apply(null, ds.map(function (d) { return depthOf(d.id, seen); })) : 0;
      return depth[id];
    };
    G.items.forEach(function (it) { depthOf(it.id); });
    // The hub does not refuse dependency cycles: a cycle can leave a layer empty, so the layers
    // are renumbered without gaps (an arrow of a cycle then runs backwards).
    const used = Object.keys(depth).map(function (id) { return depth[id]; })
      .filter(function (d, i, a) { return a.indexOf(d) === i; }).sort(function (a, b) { return a - b; });
    Object.keys(depth).forEach(function (id) { depth[id] = used.indexOf(depth[id]); });
    cols = [];
    G.items.forEach(function (it) { (cols[depth[it.id]] = cols[depth[it.id]] || []).push(it); });
    markAnswered();
  }

  // An entry answers the current question of item X when it is a visible web answer to X
  // newer than wait_since[X] (protocol "Answers and wait-me"). The newest visible move of an
  // item is done when the history took it or the snapshot is at its `to`, waits for the
  // owner's fm while the snapshot is at its `from`, and was not applied otherwise
  // (protocol "Moves from the web").
  function markAnswered() {
    answeredBy = dict(); lastMove = dict();
    const since = (snap && snap.wait_since) || {};
    const moves = (snap && snap.moves) || {};
    entries.forEach(function (e) {
      if (e.kind === "answer" && !e.hidden && e.via === "web" && e.item != null && since[e.item] != null && e.seq > since[e.item]) {
        answeredBy[e.item] = true;
      }
      if (e.kind === "move" && !e.hidden && e.move && e.item != null && (!lastMove[e.item] || lastMove[e.item].seq < e.seq)) {
        lastMove[e.item] = e;
      }
    });
    if (G) G.items.forEach(function (it) {
      it.answered = it.state === "wait-me" && !!answeredBy[it.id];
      it.move = moveOf(it, own(lastMove, it.id) ? lastMove[it.id] : null, moves);
    });
  }

  // Where the newest move e of item it stands: null when there is nothing to show, else
  // whether it waits for the owner's fm or was not applied. moves is where the hub said each
  // item's newest move stood when it sent the snapshot; a move newer than that came after.
  function moveOf(it, e, moves) {
    if (!e || isAt(it, e.move.to)) return null;
    const st = own(moves, it.id) ? moves[it.id] : null;
    if (!st || e.seq > st.seq) return { entry: e, pending: isAt(it, e.move.from) };
    if (st.seq !== e.seq || st.taken_rev != null) return null; // taken, or the hub's newest was hidden since
    return { entry: e, pending: st.open && isAt(it, e.move.from) };
  }

  // ---- rendering ----

  // Everything that comes from the snapshot; view state (dir, tab, selection, viewBox) is kept.
  function render() {
    if (!snap) return;
    G = snap.snapshot;
    applyStatic();
    buildModel();
    const listEl = $("list"), keep = listEl.scrollTop;
    paintHeader();
    paintProgress();
    paintHints();
    updateOverview();
    paintSessions();
    paintChanges();
    paintList();
    renderGraph(view.dir);
    paintSelection();
    listEl.scrollTop = keep;
    document.body.dataset.rev = String(snap.rev);
  }
  // What entries change: the answered marks, the hints, the list and the card.
  function refresh() {
    if (!G) return;
    markAnswered();
    setTitle();
    paintHints();
    updateOverview();
    paintList();
    paintNodeStates();
    paintSelection();
  }
  let refreshQueued = false;
  function queueRefresh() {
    if (refreshQueued) return;
    refreshQueued = true;
    setTimeout(function () { refreshQueued = false; refresh(); }, 0);
  }

  function paintHeader() {
    const T = (G && G.task) || {};
    fill($("title"), G ? [T.key ? T.key + " · " : "", T.title || ""] : tr.loading);
    const parts = [];
    if (meta && meta.owner) parts.push([tr.owner + " ", h("b", null, person(meta.owner))]);
    (T.links || []).forEach(function (l) { parts.push(link(l.href, l.label || l.href)); });
    if (T.due) parts.push(tr.due + " " + T.due);
    const min = meta ? minutesSince(meta.updated_at) : null;
    if (min != null) parts.push(h("span", { title: clock(meta.updated_at) }, tr.updated(tr.ago(min))));
    if (G) parts.push(tr.count(G.items.length));
    const sub = $("sub"); sub.replaceChildren();
    parts.forEach(function (p, i) { if (i) add(sub, " · "); add(sub, p); });
    const synced = meta ? minutesSince(meta.owner_synced_at) : null;
    const stale = $("stale");
    stale.hidden = synced == null || synced < STALE_MIN;
    if (!stale.hidden) stale.textContent = tr.stale(tr.span(synced));
    const who = $("who"); who.replaceChildren();
    if (me) {
      const home = h("a", null, tr.allGraphs);
      home.href = "/";
      add(who, home);
      add(who, person(me));
      // a plain form: the browser sends Origin with it, as the hub requires
      const f = h("form", { method: "post", action: "/auth/signout" }, h("button", { type: "submit" }, tr.signOut));
      add(who, f);
    }
    setTitle();
  }

  function paintProgress() {
    const total = G.items.length, bar = $("bar");
    bar.replaceChildren();
    BAR_ORDER.forEach(function (x) {
      if (!counts[x]) return;
      const span = h("span", { class: "c-" + x, title: tr.state[x] + ": " + counts[x] });
      span.style.width = (100 * counts[x] / total) + "%"; // CSSOM, which the CSP allows
      bar.appendChild(span);
    });
    fill($("legend"), BAR_ORDER.filter(function (x) { return counts[x]; }).map(function (x) {
      return h("span", null, h("span", { class: "dot c-" + x }), tr.state[x] + ": ", h("b", null, String(counts[x])));
    }));
  }

  function paintHints() {
    const out = [];
    const ids = function (f) { return G.items.filter(f).map(function (it) { return it.id; }); };
    const waiting = ids(function (it) { return it.state === "wait-me" && !it.answered; });
    if (waiting.length) out.push([h("b", null, tr.waiting), " ", refs(waiting)]);
    const answered = ids(function (it) { return it.answered; });
    if (answered.length) out.push([h("b", null, tr.answeredList), " ", refs(answered)]);
    const review = ids(function (it) { return it.state === "review"; });
    if (review.length) out.push([h("b", null, tr.inReview), " ", refs(review)]);
    const free = ids(function (it) { return it.state === "ready" && !it.session; });
    if (free.length) out.push([h("b", null, tr.free), " ", refs(free)]);
    (G.conflicts || []).filter(liveConflict).forEach(function (c) {
      out.push([h("span", { class: "warn" }, "⚠"), " ", ref(c.a), " " + tr.and + " ", ref(c.b), " ", tr.conflict, " ", c.why]);
    });
    const blocked = G.items.filter(function (it) { return it.state === "blocked"; });
    if (blocked.length) {
      const parts = [h("b", null, tr.waitOthers), " "];
      blocked.forEach(function (it, i) {
        if (i) parts.push(" · ");
        const miss = (it.deps || []).filter(function (d) { return d.kind !== "part" && !depMet(d); }).map(function (d) { return d.id; });
        parts.push(ref(it.id), " ← ", refs(miss));
      });
      out.push(parts);
    }
    fill($("hints"), out.map(function (x) { return h("li", null, x); }));
  }

  function stateMark(state, label) { return h("span", { class: "state" }, h("span", { class: "dot c-" + state }), label); }

  function paintSessions() {
    const rows = [];
    (G.sessions || []).forEach(function (x) {
      rows.push(h("b", null, x.name), stateMark(x.state, tr.state[x.state]),
        h("span", { class: "muted" }, x.note || "", x.queue && x.queue.length ? [x.note ? " · " : "", tr.queue + " ", refs(x.queue, " → ")] : ""));
    });
    const loose = G.items.filter(function (it) { return !it.session && it.state !== "done"; }).map(function (it) { return it.id; });
    if (loose.length) rows.push(h("b", null, tr.noSession), h("span"), h("span", null, refs(loose)));
    fill($("sessions"), rows);
    $("sessionsBox").hidden = !rows.length;
  }

  // The owner's own record of changes (history in the snapshot), newest first.
  const CHANGES_SHOWN = 15;
  function paintChanges() {
    const rows = (Array.isArray(G.history) ? G.history : []).filter(function (x) { return x && typeof x.msg === "string"; });
    $("changes").hidden = !rows.length;
    const now = new Date(), pad = function (n) { return (n < 10 ? "0" : "") + n; };
    const todayKey = now.getFullYear() + "-" + pad(now.getMonth() + 1) + "-" + pad(now.getDate());
    fill($("changeList"), rows.slice(-CHANGES_SHOWN).reverse().map(function (x) {
      const mm = /^(\d{4}-\d\d-\d\d)[T ](\d\d:\d\d)/.exec(x.at || "");
      const day = mm && mm[1] === todayKey ? "" : mm ? mm[1].slice(5) + " " : "";
      const words = x.msg.split(" ");
      const msg = words.length > 1 && own(byId, words[1]) ? [words[0], " ", ref(words[1]), " ", words.slice(2).join(" ")] : x.msg;
      return h("li", null, h("span", { class: "when" }, mm ? day + mm[2] : ""), msg,
        x.rev != null ? h("span", { class: "muted" }, " rev " + x.rev) : null);
    }));
  }
  $("changes").open = store.get("fm-changes") === "1";
  $("changes").addEventListener("toggle", function () { store.set("fm-changes", $("changes").open ? "1" : "0"); });

  function paintList() {
    const el = $("list");
    if (!G.items.length) { fill(el, h("p", { class: "muted" }, tr.empty)); return; }
    const out = [];
    ORDER.filter(function (x) { return counts[x]; }).forEach(function (x) {
      out.push(h("h2", null, tr.state[x] + " · " + counts[x]));
      G.items.filter(function (it) { return it.state === x; }).forEach(function (it) {
        let why = it.wait || "";
        if (it.answered) why = tr.answered;
        if (x === "blocked") why = tr.waitsFor + (it.deps || []).filter(function (d) { return d.kind !== "part" && !depMet(d); }).map(function (d) { return d.id + " (" + stageName(d.stage) + ")"; }).join(", ");
        if (x === "ready") why = it.session ? tr.session + " " + it.session : tr.noSession;
        out.push(h("button", { type: "button", class: "row" + (it.id === view.sel ? " sel" : ""), "data-go": it.id },
          h("b", null, it.id), " · " + it.title, why ? h("span", { class: "why" }, " — " + trunc(why, 160)) : null,
          it.move && it.move.pending ? h("span", { class: "pending", title: moveText(it) }, " ⇢ " + tr.pendingMark) : null));
      });
    });
    fill(el, out);
  }

  // ---- the card: an item, or the whole graph when nothing is selected ----

  const detail = $("detail");
  // The item's head, then what a member does most (move it, see where it has been), then the
  // rest of the item, its notes and the box to write one.
  const cardInfo = h("div"), cardMove = h("div"), cardHistory = h("div"), cardMore = h("div"), cardNotes = h("div"), cardWrite = h("div");
  detail.append(cardInfo, cardMove, cardHistory, cardMore, cardNotes, cardWrite);
  // The card takes room only when it has something to show: an item is picked, or the notes
  // on the whole graph were asked for. Otherwise the graph gets the whole width.
  const mainBox = document.querySelector(".main"), notesBtn = $("notesBtn");
  let panelOpen = false; // the page starts with the card hidden
  notesBtn.addEventListener("click", function () {
    info.hidden = true;
    detail.scrollTop = 0;
    const open = !view.notes || !!view.sel;
    view.notes = open; view.sel = null; setHash(null);
    paintSelection();
  });
  function graphEntries() {
    let n = 0;
    entries.forEach(function (e) { if (e.kind !== "hide" && (e.item == null || !own(byId, e.item))) n++; });
    return n;
  }
  function closeCard() { view.notes = false; clearSelection(); notesBtn.focus(); }
  let writeKey = null, writerBusy = false, moveKey = null, moverBusy = false, moveNotice = null, historyAsked = null;

  function paintSelection() {
    const it = view.sel && own(byId, view.sel) ? byId[view.sel] : null;
    if (view.sel && G && !it) { view.sel = null; setHash(null); }
    highlight(view.sel);
    document.querySelectorAll(".row").forEach(function (r) { r.classList.toggle("sel", r.dataset.go === view.sel); });
    if (!G) return;
    notesBtn.textContent = tr.notesBtn(graphEntries());
    notesBtn.classList.toggle("on", !it && view.notes);
    const open = !!it || view.notes;
    if (open !== panelOpen) {
      panelOpen = open;
      detail.hidden = !open;
      mainBox.classList.toggle("nodetail", !open);
    }
    if (!open) return;
    const closer = h("button", { type: "button", class: "close", "aria-label": tr.close, title: tr.close }, "×");
    closer.addEventListener("click", closeCard);
    fill(cardInfo, closer, it ? itemHead(it) : h("h3", null, tr.graphNotes));
    // the move box keeps what the person chose until the item, the snapshot or the language changes
    const mk = it && snap ? it.id + ":" + snap.rev + ":" + langOf() : "";
    if (mk !== moveKey && !moverBusy) { moveKey = mk; fill(cardMove, it ? mover(it) : null); }
    if (it && snap && historyAsked !== it.id + ":" + snap.rev) loadHistory(it.id, snap.rev);
    fill(cardHistory, it ? historyList(it) : null);
    fill(cardMore, it ? itemMore(it) : null);
    const list = notesList(it ? it.id : null);
    // an item without notes shows no notes block; the whole graph says there are none yet
    fill(cardNotes, it && list.n ? h("h4", null, tr.notes + " (" + list.n + ")") : null, it && !list.n ? null : list.el);
    const key = (it ? it.id : "") + (it && it.state === "wait-me" ? ":ask" : "");
    // a box that is sending stays until its answer comes, so the answer lands where it was sent
    if (key !== writeKey && !writerBusy) { writeKey = key; fill(cardWrite, writer(it)); }
  }

  // The top of an item's card: what it is and where it stands.
  function itemHead(it) {
    const out = [h("h3", null, it.id + " · " + it.title)];
    const sess = it.session ? tr.session + " " + (sessById[it.session] ? sessById[it.session].name : it.session) : tr.noSession;
    out.push(h("div", null, stateMark(it.state, stateLabel(it)), h("span", { class: "meta" }, " · " + [it.group, sess].filter(Boolean).join(" · "))));
    if (STAGES.length) {
      const pipe = h("div", { class: "pipe" });
      STAGES.forEach(function (x, i) {
        if (i) add(pipe, " → ");
        // `stage` is the last stage reached: it is done, the next one is in progress
        const cls = i <= it.stage || it.status === "done" ? "done" : (i === it.stage + 1 ? "cur" : "");
        add(pipe, h("span", { class: cls || null }, x));
      });
      out.push(h("h4", null, stageProgress(it)), pipe);
    }
    if (it.wait) {
      out.push(h("div", { class: "ask" + (it.answered ? " answered" : "") }, h("b", null, tr.ask), " ", it.wait,
        it.answered ? [h("br"), h("span", { class: "answeredNote" }, tr.answered)] : null));
    } else if (it.answered) {
      out.push(h("p", { class: "answeredNote" }, tr.answered));
    }
    return out;
  }

  // The rest of an item's card: its summary, dependencies, conflicts, details and links.
  function itemMore(it) {
    const out = [];
    if (it.summary) out.push(h("div", { class: "text" }, it.summary));
    if (it.deps && it.deps.length) {
      out.push(h("h4", null, tr.dependsOn), h("ul", null, it.deps.map(function (d) {
        const t = byId[d.id];
        return h("li", null, depMet(d) ? h("span", { class: "ok" }, "✓") : h("span", { class: "no" }, "✗"), " ", ref(d.id), " ",
          t ? t.title : "?", h("span", { class: "muted" }, " " + tr.need(stageName(d.stage), d.kind === "part") + (d.note ? "; " + d.note : "")));
      })));
    }
    const rev = dependents[it.id] || [];
    if (rev.length) out.push(h("h4", null, tr.dependents), h("ul", null, rev.map(function (r) { return h("li", null, ref(r.id), " ", byId[r.id].title); })));
    const cf = conflictsOf(it.id);
    if (cf.length) {
      out.push(h("h4", null, tr.conflicts), h("ul", null, cf.map(function (c) {
        return h("li", null, h("span", { class: "warn" }, "⚠"), " ", ref(c.a === it.id ? c.b : c.a), " ", c.why);
      })));
    }
    if (it.details && it.details.length) out.push(h("h4", null, tr.details), h("ul", null, it.details.map(function (d) { return h("li", { class: "text" }, d); })));
    if (it.links && it.links.length) out.push(h("h4", null, tr.links), h("ul", null, it.links.map(function (l) { return h("li", null, link(l.href, l.label || l.href)); })));
    return out;
  }

  // The entries of an item in time order; for the whole graph, the entries without an item
  // and those whose item is gone from the snapshot.
  function notesList(id) {
    const mine = [];
    entries.forEach(function (e) {
      if (e.kind === "hide") return;
      const mineToo = id == null ? (e.item == null || !own(byId, e.item)) : e.item === id;
      if (mineToo) mine.push(e);
    });
    mine.sort(function (a, b) { return a.seq - b.seq; });
    if (!mine.length) return { n: 0, el: h("p", { class: "muted" }, tr.noNotes) };
    return { n: mine.length, el: h("ol", { class: "journal" }, mine.map(function (e) {
      const head = [h("b", null, person(e.author)), " · ",
        h("span", { class: "kind k-" + e.kind }, own(tr.kind, e.kind) ? tr.kind[e.kind] : e.kind), " · ",
        h("span", { title: e.created_at }, clock(e.created_at))];
      if (e.via === "agent") head.push(" · " + tr.viaAgent);
      if (id == null && e.item != null) head.push(" · " + tr.aboutItem(e.item));
      if (e.reply_to != null) head.push(" · " + tr.replyTo(e.reply_to));
      head.push(h("span", { class: "muted" }, " · #" + e.seq));
      const change = e.kind === "move" && e.move ? h("div", { class: "change" }, placeText(e.move.from) + " → " + placeText(e.move.to)) : null;
      const text = e.hidden ? tr.hiddenEntry : e.body;
      return h("li", { class: "entry" + (e.hidden ? " hidden" : ""), "data-seq": e.seq },
        h("div", { class: "head" }, head), change,
        text == null ? null : h("div", { class: "text" }, text));
    })) };
  }

  // The newest move of the item that the snapshot does not show yet, in words.
  function moveText(it) {
    const to = placeText(it.move.entry.move.to);
    return it.move.pending ? tr.pending(to) : tr.notApplied(to);
  }

  // The box that moves the item: status, stage, the question or a note. It sends only what
  // changed, with base_rev of the snapshot on screen; the owner's fm applies it.
  function mover(it) {
    const cur = { status: it.status, stage: stageOfItem(it) };
    const status = h("select", { "aria-label": tr.statusLabel, "data-move": "status" },
      STATUSES.map(function (x) { return h("option", { value: x }, tr.status[x]); }));
    status.value = cur.status;
    const stage = h("select", { "aria-label": tr.stageLabel, "data-move": "stage" },
      [h("option", { value: "-1" }, "— " + tr.noStage)].concat(STAGES.map(function (x, i) { return h("option", { value: String(i) }, x); })));
    stage.value = String(cur.stage);
    const ta = h("textarea", { rows: 2, "data-move": "note" });
    ta.value = draft("move-" + it.id);
    const btn = h("button", { type: "button", class: "primary", "data-move": "send" }, tr.moveBtn);
    const msg = h("span", { class: "msg", role: "status" });
    if (moveNotice && moveNotice.id === it.id) { msg.classList.add("bad"); msg.textContent = moveNotice.text; }
    moveNotice = null;
    const state = { busy: false, idem: null, sent: null };
    const request = function () {
      const body = { kind: "move", item: it.id, base_rev: snap.rev };
      if (status.value !== cur.status) body.status = status.value;
      if (+stage.value !== cur.stage) body.stage = +stage.value;
      if (ta.value.trim()) body.body = ta.value;
      return body;
    };
    const check = function () {
      const asks = status.value === "wait-me" && cur.status !== "wait-me";
      ta.placeholder = asks ? tr.questionPh : tr.notePh;
      ta.setAttribute("aria-label", ta.placeholder);
      const n = new TextEncoder().encode(ta.value).length;
      const same = status.value === cur.status && +stage.value === cur.stage;
      if (n > BODY_MAX) { msg.classList.add("bad"); msg.textContent = tr.tooLong(n, BODY_MAX); }
      btn.disabled = state.busy || same || (asks && !ta.value.trim()) || n > BODY_MAX;
    };
    const edited = function () { msg.classList.remove("bad"); msg.textContent = ""; draft("move-" + it.id, ta.value); check(); };
    [status, stage].forEach(function (x) { x.addEventListener("change", edited); });
    ta.addEventListener("input", edited);
    btn.addEventListener("click", function () {
      const body = request(), text = JSON.stringify(body);
      // the same key for the same request: a retry after a lost answer moves nothing twice
      if (state.sent !== text) { state.idem = newKey(); state.sent = text; }
      state.busy = true; moverBusy = true; check();
      msg.classList.remove("bad"); msg.textContent = tr.sending;
      const settle = function () { state.busy = false; moverBusy = false; check(); };
      call("POST", api("/entries"), body, { "Idempotency-Key": state.idem }).then(function (r) {
        settle();
        if (r.status === 201) {
          draft("move-" + it.id, "");
          msg.textContent = "";
          moveKey = null; // a fresh box, from the snapshot, once the card is painted again
          addEntry(r.data);
          return;
        }
        if (r.status === 401) { signIn(); return; }
        const err = (r.data && r.data.error) || {};
        if (err.code === "rev_conflict") {
          // the graph moved on: read it again, and say so in the box that comes with it
          moveNotice = { id: it.id, text: tr.graphChanged };
          moveKey = null;
          wantRev = Math.max(wantRev, (err.details && err.details.rev) || 0);
          pullSnapshot();
          msg.classList.add("bad"); msg.textContent = tr.graphChanged;
          return;
        }
        msg.classList.add("bad");
        msg.textContent = err.code === "invalid" && err.field === "item" ? tr.itemGone : tr.refused(err.message || ("HTTP " + r.status));
      }, function () {
        settle();
        msg.classList.add("bad"); msg.textContent = tr.offline;
      });
    });
    check();
    return h("div", { class: "write move" }, h("h4", null, tr.moveTitle),
      h("div", { class: "pick" }, h("label", null, tr.statusLabel + " ", status), h("label", null, tr.stageLabel + " ", stage)),
      ta, h("div", { class: "actions" }, btn, msg), h("p", { class: "muted help" }, tr.moveHelp));
  }

  // The history of the item's status and stage, newest first; a move still waiting for the
  // owner's fm, or not applied, on top.
  function historyList(it) {
    const rows = [];
    if (it.move) {
      const e = it.move.entry;
      rows.push(h("li", { class: "moveNote " + (it.move.pending ? "pending" : "notApplied") }, h("span", { class: "when", title: e.created_at }, clock(e.created_at)),
        moveText(it), h("span", { class: "muted" }, " · " + person(e.author) + " · #" + e.seq)));
    }
    const mine = hist && hist.id === it.id ? hist : null;
    (mine ? mine.changes : []).forEach(function (c) {
      const who = c.move_seq != null ? tr.byMove(person(c.by), c.move_seq) : tr.byOwner(person(c.by));
      const what = c.from && c.to ? placeText(c.from) + " → " + placeText(c.to) : c.to ? tr.appeared + ": " + placeText(c.to) : tr.removed;
      rows.push(h("li", { "data-rev": c.rev }, h("span", { class: "when", title: c.at }, clock(c.at)), what, h("span", { class: "muted" }, " · " + who)));
    });
    const out = [h("h4", null, tr.history)];
    if (rows.length) out.push(h("ol", { class: "history" }, rows));
    else if (mine) out.push(h("p", { class: "muted" }, tr.noHistory));
    if (mine && mine.more) out.push(h("p", { class: "muted" }, tr.olderHistory));
    return out;
  }
  // Reads the history of item id as of snapshot rev, once per rev while its card is open.
  function loadHistory(id, rev) {
    historyAsked = id + ":" + rev;
    call("GET", api("/items/" + encodeURIComponent(id) + "/history?limit=50")).then(function (r) {
      if (r.status === 401) { signIn(); return; }
      if (r.status !== 200 || !r.data || !Array.isArray(r.data.changes)) return;
      if (!hist || hist.id !== id || hist.rev <= rev) hist = { id: id, rev: rev, changes: r.data.changes, more: !!r.data.more };
      queueRefresh();
    }, function () { if (historyAsked === id + ":" + rev) historyAsked = null; });
  }

  // The writing box keeps its text through every redraw of the card: it is rebuilt only
  // when the selection changes, and drafts are kept per item for the session of the tab.
  const draftKey = "fm-draft-" + graphId + "-";
  function draft(key, v) {
    try {
      if (v === undefined) return sessionStorage.getItem(draftKey + key) || "";
      if (v) sessionStorage.setItem(draftKey + key, v); else sessionStorage.removeItem(draftKey + key);
    } catch (e) { }
    return "";
  }
  // Commenting is rare, so the box stays a button until asked for. It opens at once when the
  // item waits for an answer, or when a draft is kept for it.
  function writer(it, open) {
    const key = it ? it.id : "";
    const asks = !!it && it.state === "wait-me";
    if (!open && !asks && !draft(key)) {
      const b = h("button", { type: "button", class: "opener" }, it ? tr.commentBtn : tr.writeNote);
      b.addEventListener("click", function () {
        fill(cardWrite, writer(it, true));
        const t = cardWrite.querySelector("textarea");
        if (t) t.focus();
      });
      return h("div", { class: "write" }, b);
    }
    const ta = h("textarea", { rows: 3, placeholder: asks ? tr.answerPh : tr.commentPh, "aria-label": asks ? tr.answerBtn : tr.commentBtn });
    ta.value = draft(key);
    const answer = asks ? h("button", { type: "button", class: "primary", "data-kind": "answer" }, tr.answerBtn) : null;
    const comment = h("button", { type: "button", class: asks ? null : "primary", "data-kind": "comment" }, tr.commentBtn);
    const msg = h("span", { class: "msg", role: "status" });
    const state = { busy: false, idem: null, kind: null }, lang = langOf();
    const check = function () {
      const n = new TextEncoder().encode(ta.value).length, empty = !ta.value.trim();
      msg.classList.toggle("bad", n > BODY_MAX);
      if (n > BODY_MAX) msg.textContent = tr.tooLong(n, BODY_MAX);
      else if (msg.classList.contains("len")) msg.textContent = "";
      msg.classList.toggle("len", n > BODY_MAX);
      [answer, comment].forEach(function (b) { if (b) b.disabled = state.busy || empty || n > BODY_MAX; });
    };
    ta.addEventListener("input", function () { draft(key, ta.value); state.idem = null; msg.classList.remove("bad"); msg.textContent = ""; check(); });
    const send = function (kind) {
      const text = ta.value;
      state.busy = true; writerBusy = true; check();
      msg.classList.remove("bad"); msg.textContent = tr.sending;
      // the same key while the text is the same: a retry after a lost answer adds nothing twice
      if (state.kind !== kind) state.idem = null;
      state.kind = kind;
      state.idem = state.idem || newKey();
      const body = { kind: kind, body: text };
      if (it) body.item = it.id;
      // When the answer comes: the selection or the language may have changed meanwhile, and
      // the box was kept for it; now the card gets the box of what is on screen.
      const settle = function () {
        state.busy = false; writerBusy = false;
        if (lang !== langOf()) writeKey = null;
        setTimeout(paintSelection, 0);
      };
      call("POST", api("/entries"), body, { "Idempotency-Key": state.idem }).then(function (r) {
        settle();
        if (r.status === 201) {
          state.idem = null;
          if (ta.value === text) { ta.value = ""; draft(key, ""); }
          msg.textContent = "";
          addEntry(r.data);
        } else if (r.status === 401) {
          signIn();
        } else {
          msg.classList.add("bad");
          const err = (r.data && r.data.error) || {};
          msg.textContent = err.code === "invalid" && err.field === "item" ? tr.itemGone : tr.refused(err.message || ("HTTP " + r.status));
        }
        check();
      }, function () {
        settle();
        msg.classList.add("bad"); msg.textContent = tr.offline;
        check();
      });
    };
    [answer, comment].forEach(function (b) { if (b) b.addEventListener("click", function () { send(b.dataset.kind); }); });
    check();
    return h("div", { class: "write" }, ta, h("div", { class: "actions" }, answer, comment, msg));
  }
  function newKey() {
    const b = new Uint8Array(16);
    crypto.getRandomValues(b);
    return Array.prototype.map.call(b, function (x) { return (x < 16 ? "0" : "") + x.toString(16); }).join("");
  }

  // ---- the graph (layout ported from plugin/page/taskgraph.html) ----

  const box = $("graph");
  let natural = { w: 1, h: 1 }, vb = { x: 0, y: 0, w: 1, h: 1 };

  // An orthogonal polyline through flow-coordinate points [u, v], corners rounded by up to R.
  function ortho(pts, xy, R) {
    const p = pts.filter(function (q, i) { return i === 0 || q[0] !== pts[i - 1][0] || q[1] !== pts[i - 1][1]; });
    let d = "M" + xy(p[0][0], p[0][1]);
    for (let i = 1; i < p.length; i++) {
      const q = p[i];
      if (i < p.length - 1) {
        const a = p[i - 1], b = p[i + 1];
        const l1 = Math.abs(q[0] - a[0]) + Math.abs(q[1] - a[1]), l2 = Math.abs(b[0] - q[0]) + Math.abs(b[1] - q[1]);
        const r = Math.min(R, l1 / 2, l2 / 2);
        const ux = Math.sign(q[0] - a[0]), uy = Math.sign(q[1] - a[1]), wx = Math.sign(b[0] - q[0]), wy = Math.sign(b[1] - q[1]);
        d += " L" + xy(q[0] - ux * r, q[1] - uy * r) + " Q" + xy(q[0], q[1]) + " " + xy(q[0] + wx * r, q[1] + wy * r);
      } else d += " L" + xy(q[0], q[1]);
    }
    return d;
  }

  // Track order in a gap for hops {v0, v1}: going down, the lower start takes the track nearer the start;
  // going up, the upper one; the two groups go in whichever order crosses less. Sets h.t, returns the count.
  function orderTracks(hs) {
    const crossings = function (order) {
      let n = 0;
      order.forEach(function (a, i) {
        const lo = Math.min(a.v0, a.v1), hi = Math.max(a.v0, a.v1);
        order.forEach(function (b, j) {
          if (j > i && b.v0 > lo && b.v0 < hi) n++;
          if (j < i && b.v1 > lo && b.v1 < hi) n++;
        });
      });
      return n;
    };
    const down = hs.filter(function (x) { return x.v1 > x.v0; }).sort(function (p, q) { return (q.v0 - p.v0) || (q.v1 - p.v1); });
    const upw = hs.filter(function (x) { return x.v1 < x.v0; }).sort(function (p, q) { return (p.v0 - q.v0) || (p.v1 - q.v1); });
    const a = down.concat(upw), b = upw.concat(down);
    const order = crossings(b) < crossings(a) ? b : a;
    order.forEach(function (x, i) { x.t = i; });
    return order.length;
  }

  function renderGraph(dir) {
    $("graphwrap").classList.toggle("empty", !G.items.length);
    if (!G.items.length) {
      natural = { w: 1, h: 1 };
      fill(box, h("div", { class: "empty" }, tr.empty));
      return;
    }
    const TB = dir === "tb";
    // Layout runs in flow coordinates: u along the arrows, v across them; xy() turns them into screen x,y.
    const FL = TB ? 78 : 212, CR = TB ? 194 : 78, NG = TB ? 22 : 24, LS = 12, PORT = 16;
    const PRE = 46, POST = 16, PV = 16, M = 18, TS = 12, MINGAP = TB ? 48 : 64;
    const xy = function (u, v) { return TB ? v + "," + u : u + "," + v; };
    // Each layer holds nodes plus one narrow lane per arrow that skips that layer.
    const L = cols.map(function (c) { return c.map(function (it) { return { id: it.id, it: it }; }); });
    const up = dict(), dn = dict(), chain = dict();
    const linkUp = function (a, b) { (dn[a] = dn[a] || []).push(b); (up[b] = up[b] || []).push(a); };
    G.items.forEach(function (it) {
      (it.deps || []).forEach(function (d) {
        if (!byId[d.id]) return;
        let prev = d.id; const ids = [];
        for (let l = depth[d.id] + 1; l < depth[it.id]; l++) {
          const lid = "~" + d.id + ">" + it.id + "@" + l;
          L[l].push({ id: lid, lane: true, idx: 1e6 + L[l].length });
          ids.push(lid); linkUp(prev, lid); prev = lid;
        }
        linkUp(prev, it.id); chain[d.id + ">" + it.id] = ids;
      });
    });
    const sizeOf = function (x) {
      if (x.lane) return LS;
      const n = Math.max((up[x.id] || []).length, (dn[x.id] || []).length);
      return Math.max(CR, (n - 1) * PORT + 24);
    };
    const spanOf = function (layer) { return layer.reduce(function (acc, x) { return acc + sizeOf(x); }, 0) + NG * Math.max(0, layer.length - 1); };
    const maxSpan = Math.max.apply(null, L.map(spanOf));
    const pos = dict(), center = dict();
    const place = function (layer) {
      let c = PV + (maxSpan - spanOf(layer)) / 2;
      layer.forEach(function (x) { const sz = sizeOf(x); pos[x.id] = { v: c, cr: sz }; center[x.id] = c + sz / 2; c += sz + NG; });
    };
    const mean = function (ids, dflt) {
      const v = (ids || []).filter(function (id) { return center[id] != null; }).map(function (id) { return center[id]; });
      return v.length ? v.reduce(function (acc, x) { return acc + x; }, 0) / v.length : dflt;
    };
    const keyOf = function (x) { return x.it ? x.it.idx : x.idx; };
    const sortBy = function (layer, nb) {
      layer.forEach(function (x) { x.bary = mean(nb[x.id], center[x.id] != null ? center[x.id] : Infinity); });
      layer.sort(function (a, b) { return (a.bary - b.bary) || (keyOf(a) - keyOf(b)); });
    };
    const gi = function (it) { return groupIdx[it.group] != null ? groupIdx[it.group] : 1e6; };
    const sweep = function () {
      L.forEach(function (layer, li) { if (li > 0) sortBy(layer, up); place(layer); });
      for (let li = L.length - 2; li >= 0; li--) { sortBy(L[li], dn); place(L[li]); }
      L.forEach(function (layer, li) { if (li > 0) sortBy(layer, up); place(layer); });
    };
    // Fewer crossings: move one node at a time to its best place, restart from seeded shuffles.
    const pairs = L.map(function (layer, g) {
      const ps = [];
      if (g + 1 < L.length) layer.forEach(function (x) { (dn[x.id] || []).forEach(function (y) { ps.push([x.id, y]); }); });
      return ps;
    });
    const at = dict();
    const index = function (layer) { layer.forEach(function (x, i) { at[x.id] = i; }); };
    const gapCross = function (g) {
      const ps = pairs[g]; let n = 0;
      for (let i = 0; i < ps.length; i++) {
        for (let j = i + 1; j < ps.length; j++) if ((at[ps[i][0]] - at[ps[j][0]]) * (at[ps[i][1]] - at[ps[j][1]]) < 0) n++;
      }
      return n;
    };
    const t0 = Date.now(), late = function () { return Date.now() - t0 > 400; };
    const improve = function () {
      L.forEach(index);
      let cur = 0;
      for (let g = 0; g + 1 < L.length; g++) cur += gapCross(g);
      for (let better = true; better && cur > 0 && !late();) {
        better = false;
        L.forEach(function (layer, l) {
          const local = function () { return (l > 0 ? gapCross(l - 1) : 0) + gapCross(l); };
          for (let i = 0; i < layer.length; i++) {
            const base = local(), x = layer.splice(i, 1)[0];
            let bestJ = i, bestC = base;
            for (let j = 0; j <= layer.length; j++) {
              if (j === i) continue;
              layer.splice(j, 0, x); index(layer);
              const c = local();
              if (c < bestC) { bestC = c; bestJ = j; }
              layer.splice(j, 1);
            }
            layer.splice(bestJ, 0, x); index(layer);
            if (bestC < base) { cur -= base - bestC; better = true; }
          }
        });
      }
      return cur;
    };
    let seed = 1;
    const rnd = function () { seed = seed * 16807 % 2147483647; return seed / 2147483647; };
    L[0].sort(function (a, b) { return (gi(a.it) - gi(b.it)) || (a.it.idx - b.it.idx); });
    L.forEach(place); sweep();
    let bestOrder = null, bestCross = Infinity;
    for (let r = 0; r < 20 && bestCross > 0 && (r === 0 || !late()); r++) {
      if (r > 0) {
        L.forEach(function (layer) {
          for (let i = layer.length - 1; i > 0; i--) { const j = Math.floor(rnd() * (i + 1)), x = layer[i]; layer[i] = layer[j]; layer[j] = x; }
        });
      }
      const c = improve();
      if (c < bestCross) { bestCross = c; bestOrder = L.map(function (layer) { return layer.slice(); }); }
    }
    bestOrder.forEach(function (layer, l) { L[l] = layer; });

    const edges = [], inc = dict(), out = dict();
    G.items.forEach(function (it) {
      (it.deps || []).forEach(function (d) {
        if (!byId[d.id]) return;
        const e = { a: d.id, b: it.id, d: d, lanes: chain[d.id + ">" + it.id] || [], inOff: 0, outOff: 0 };
        edges.push(e); (inc[it.id] = inc[it.id] || []).push(e); (out[d.id] = out[d.id] || []).push(e);
      });
    });

    // Routes every arrow for the current order: ports, one track per bent hop, gap widths, layer positions.
    let U = [], gapW = [];
    const layout = function () {
      L.forEach(place);
      const spread = function (list, keyFn, prop, size) {
        list.sort(function (p, q) { return keyFn(p) - keyFn(q); });
        const n = list.length, step = n > 1 ? Math.min(TB ? 34 : PORT, (size - 12) / (n - 1)) : 0;
        list.forEach(function (e, i) { e[prop] = (i - (n - 1) / 2) * step; });
      };
      Object.keys(inc).forEach(function (id) { spread(inc[id], function (e) { return center[e.lanes.length ? e.lanes[e.lanes.length - 1] : e.a]; }, "inOff", pos[id].cr); });
      Object.keys(out).forEach(function (id) { spread(out[id], function (e) { return center[e.lanes.length ? e.lanes[0] : e.b]; }, "outOff", pos[id].cr); });
      const gaps = L.map(function () { return []; });
      edges.forEach(function (e) {
        e.pts = [{ l: depth[e.a], v: center[e.a] + e.outOff }]
          .concat(e.lanes.map(function (lid, i) { return { l: depth[e.a] + 1 + i, v: center[lid], lane: true }; }))
          .concat([{ l: depth[e.b], v: center[e.b] + e.inOff }]);
        e.hops = [];
        for (let i = 0; i + 1 < e.pts.length; i++) {
          const hop = { g: e.pts[i].l, v0: e.pts[i].v, v1: e.pts[i + 1].v, t: -1 };
          e.hops.push(hop); gaps[hop.g].push(hop);
        }
      });
      const gapN = gaps.map(function (hs) { return orderTracks(hs.filter(function (x) { return Math.abs(x.v1 - x.v0) > 0.5; })); });
      gapW = gapN.map(function (n) { return Math.max(MINGAP, 2 * M + (n - 1) * TS); });
      U = [PRE];
      for (let l = 1; l < L.length; l++) U[l] = U[l - 1] + FL + gapW[l - 1];
      L.forEach(function (layer, l) { layer.forEach(function (x) { pos[x.id].u = U[l]; }); });
      const trackU = function (g, t) { return U[g] + FL + (gapW[g] - (gapN[g] - 1) * TS) / 2 + t * TS; };
      return edges.map(function (e) {
        const pts = [[U[e.pts[0].l] + FL, e.pts[0].v]];
        e.hops.forEach(function (hop, i) {
          const next = e.pts[i + 1];
          if (hop.t >= 0) { const tu = trackU(hop.g, hop.t); pts.push([tu, hop.v0], [tu, hop.v1]); }
          pts.push([next.lane ? U[next.l] : U[next.l] - 1, hop.v1]);
          if (next.lane) pts.push([U[next.l] + FL, next.v]);
        });
        return pts;
      });
    };

    const routes = layout();
    const svgU = U[L.length - 1] + FL + POST, svgV = maxSpan + 2 * PV;
    natural = TB ? { w: svgV, h: svgU } : { w: svgU, h: svgV };

    const marker = function (id, cls) {
      return s("marker", { id: id, viewBox: "0 0 10 10", refX: "9.5", refY: "5", markerUnits: "userSpaceOnUse", markerWidth: "8", markerHeight: "8", orient: "auto" },
        s("path", { class: cls, d: "M0,0L10,5L0,10z" }));
    };
    const svg = s("svg", { class: "diagram" }, s("defs", null, marker("am", "mk-met"), marker("au", "mk-unmet")));
    // Each arrow over a halo in the canvas colour, so crossing arrows do not read as joined.
    edges.forEach(function (e, k) {
      const d = e.d, met = depMet(d), p = ortho(routes[k], xy, 6);
      svg.append(s("path", { class: "halo", d: p }),
        s("path", { class: "edge " + (met ? "met" : "unmet") + (d.kind === "part" ? " part" : ""), "data-a": e.a, "data-b": e.b,
          "marker-end": "url(#" + (met ? "am" : "au") + ")", d: p }, s("title", null, e.a + " → " + e.b + ": " + (d.note || ""))));
    });
    // Active conflicts remain visible. Selecting a past conflict still reveals its line.
    const label = function (u, v) { const q = xy(u, v).split(","); return { x: +q[0] - 6, y: +q[1] + 4 }; };
    (G.conflicts || []).forEach(function (c) {
      const a = pos[c.a], b = pos[c.b]; if (!a || !b) return;
      let p, lab;
      if (a.u !== b.u) {
        const f = a.u < b.u ? a : b, g = f === a ? b : a, E = TB ? 8 : 5;
        const dv = g.v - f.v, upw = dv < 0;
        const fv = upw ? E : f.cr - E;
        const gv = Math.abs(dv) < Math.min(f.cr, g.cr) ? Math.min(fv, g.cr - E) : (upw ? g.cr - E : E);
        const st = { u: f.u + FL, v: f.v + fv }, t = { u: g.u, v: g.v + gv };
        p = "M" + xy(st.u, st.v) + " L" + xy(t.u, t.v);
        lab = label((st.u + t.u) / 2, (st.v + t.v) / 2);
      } else {
        const va = a.v + a.cr / 2, vb2 = b.v + b.cr / 2, bend = Math.min(40, PRE - 6);
        p = "M" + xy(a.u, va) + " C" + xy(a.u - bend, va) + " " + xy(b.u - bend, vb2) + " " + xy(b.u, vb2);
        lab = label(a.u - bend * 0.75, (va + vb2) / 2);
      }
      svg.append(s("g", { class: "cfl", "data-live": liveConflict(c) ? "yes" : null, role: "button", tabindex: 0, "aria-label": c.why, "data-a": c.a, "data-b": c.b }, s("path", { class: "cf", d: p }, s("title", null, c.why)),
        s("text", { class: "cflabel", x: lab.x, y: lab.y }, "⚠")));
    });
    G.items.forEach(function (it) {
      const p = pos[it.id], w = TB ? p.cr : FL, ht = TB ? FL : p.cr, cf = conflictsOf(it.id).length;
      const g = s("g", { class: "node st-" + it.state, "data-id": it.id, role: "button", tabindex: 0, transform: "translate(" + xy(p.u, p.v) + ")" },
        s("title", { class: "ntip" }),
        s("rect", { class: "box", width: w, height: ht, rx: 8 }), s("rect", { class: "tint", width: w, height: ht, rx: 8 }),
        s("text", { class: "nid", x: 10, y: 16 }, it.id, cf ? s("tspan", { class: "cfmark", dx: 5 }, "⚠" + (cf > 1 ? cf : "")) : null),
        s("text", { class: "nmeta", x: w - 8, y: 15, "text-anchor": "end" }, [it.group, it.session].filter(Boolean).join(" · ")),
        s("text", { class: "ntitle", x: 12, y: 42 }, trunc(it.title, TB ? 23 : 25)));
      const step = Math.min(12, (w * .36) / STAGES.length);
      STAGES.forEach(function (x, i) {
        const on = it.status === "done" || i <= it.stage;
        g.append(s("rect", { class: "sd" + (on ? " on" : ""), x: 12 + i * step, y: ht - 16, width: step * .78, height: 4, rx: 2 }, s("title", null, x)));
      });
      g.append(s("text", { class: "nmeta nstate", x: w - 12, y: ht - 11, "text-anchor": "end" }));
      svg.append(g);
    });
    fill(box, svg);
    paintNodeStates();
    if (view.moved) applyVB(); else fit();
  }

  // The state label of each node: it changes with entries (answered) without a new layout.
  function paintNodeStates() {
    box.querySelectorAll(".node").forEach(function (n) {
      if (!own(byId, n.dataset.id)) return;
      const it = byId[n.dataset.id];
      n.classList.toggle("answered", !!it.answered);
      const pending = !!it.move && it.move.pending;
      n.classList.toggle("pending", pending);
      n.querySelector(".nstate").textContent = (pending ? "⇢ " : "") + stateLabel(it);
      n.querySelector(".ntip").textContent = it.id + " · " + it.title + " — " + stateLabel(it);
    });
    sizeNodes();
  }

  // Pan and zoom through the viewBox.
  function applyVB() {
    $("scale").textContent = Math.round(box.clientWidth / vb.w * 100) + "%";
    const x = box.querySelector("svg"); if (x) x.setAttribute("viewBox", vb.x + " " + vb.y + " " + vb.w + " " + vb.h);
  }
  function fit() {
    view.moved = false;
    const bw = box.clientWidth, bh = box.clientHeight;
    if (!bw || !bh) { vb = { x: 0, y: 0, w: natural.w, h: natural.h }; applyVB(); return; }
    const k = Math.min(bw / natural.w, Math.max(1, bh - 56) / natural.h, 1.65);
    vb = { w: bw / k, h: bh / k, x: 0, y: 0 };
    vb.x = (natural.w - vb.w) / 2;
    // Leave space below a short graph for the mobile card, even while the card is closed.
    vb.y = (natural.h - vb.h + 56 / k) * (bw <= 740 ? 0.15 : 0.5);
    applyVB();
  }
  function zoomAt(mx, my, f) {
    const bw = box.clientWidth, bh = box.clientHeight; if (!bw) return;
    const k = bw / vb.w, nk = Math.max(0.2, Math.min(3, k * f));
    const px = vb.x + mx / k, py = vb.y + my / k;
    vb = { w: bw / nk, h: bh / nk, x: px - mx / nk, y: py - my / nk };
    view.moved = true;
    applyVB();
  }
  box.addEventListener("wheel", function (e) {
    e.preventDefault();
    const r = box.getBoundingClientRect();
    zoomAt(e.clientX - r.left, e.clientY - r.top, Math.pow(1.0015, -e.deltaY));
  }, { passive: false });
  let drag = null, dragged = false;
  box.addEventListener("pointerdown", function (e) {
    if (e.button !== 0) return;
    dragged = false;
    drag = { x: e.clientX, y: e.clientY, vx: vb.x, vy: vb.y, moved: false };
  });
  window.addEventListener("pointermove", function (e) {
    if (!drag) return;
    const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
    if (!drag.moved && Math.abs(dx) + Math.abs(dy) < 4) return;
    if (!drag.moved) { drag.moved = true; view.moved = true; box.classList.add("grabbing"); }
    const k = box.clientWidth / vb.w;
    vb.x = drag.vx - dx / k; vb.y = drag.vy - dy / k; applyVB();
  });
  window.addEventListener("pointerup", function () { if (drag && drag.moved) dragged = true; drag = null; box.classList.remove("grabbing"); });
  document.querySelectorAll("[data-zoom]").forEach(function (b) {
    b.addEventListener("click", function () {
      const z = b.dataset.zoom;
      if (z === "fit") fit(); else zoomAt(box.clientWidth / 2, box.clientHeight / 2, z === "in" ? 1.25 : 0.8);
    });
  });
  window.addEventListener("resize", function () { sizeNodes(); fit(); });

  // ---- selection ----

  function setHash(id) {
    try { history.replaceState(null, "", id ? "#" + encodeURIComponent(id) : location.pathname + location.search); } catch (e) { }
  }
  function select(id) {
    info.hidden = true;
    if (view.sel !== id) $("detail").scrollTop = 0;
    if (!own(byId, id)) return;
    view.sel = id; view.notes = false;
    setHash(id);
    paintSelection();
  }
  function clearSelection() {
    info.hidden = true;
    view.notes = false;
    view.sel = null;
    setHash(null);
    paintSelection();
  }
  // The links of one item stay bright and its conflict lines show; everything else is dimmed.
  function highlight(id) {
    const pair = !info.hidden && focusedConflict;
    if (pair) id = pair.a;
    const it = id && own(byId, id) ? byId[id] : null, near = dict();
    if (pair) {
      near[pair.a] = near[pair.b] = true;
    } else if (it) {
      near[id] = true;
      (it.deps || []).forEach(function (d) { near[d.id] = true; });
      (dependents[id] || []).forEach(function (r) { near[r.id] = true; });
      conflictsOf(id).forEach(function (c) { near[c.a] = true; near[c.b] = true; });
    }
    const mine = function (e) { return !pair && !!it && (e.dataset.a === id || e.dataset.b === id); };
    box.querySelectorAll(".node").forEach(function (n) {
      n.classList.toggle("sel", n.dataset.id === view.sel);
      n.classList.toggle("dim", !!it && !near[n.dataset.id]);
    });
    box.querySelectorAll(".edge").forEach(function (e) { e.classList.toggle("dim", !!it && !mine(e)); e.classList.toggle("hl", mine(e)); });
    const alarm = new Set();
    box.querySelectorAll(".cfl").forEach(function (g) {
      const selected = pair ? g.dataset.a === pair.a && g.dataset.b === pair.b : mine(g);
      g.classList.toggle("on", selected);
      if (selected && g.hasAttribute("data-live")) { alarm.add(g.dataset.a); alarm.add(g.dataset.b); }
    });
    box.querySelectorAll(".node").forEach(function (n) { n.classList.toggle("alarm", alarm.has(n.dataset.id)); });
  }
  box.addEventListener("mouseover", function (e) {
    if (drag) return;
    const n = e.target.closest(".node");
    highlight(n ? n.dataset.id : view.sel);
  });
  box.addEventListener("mouseleave", function () { highlight(view.sel); });
  document.addEventListener("click", function (e) {
    if (dragged) { dragged = false; return; }
    const warning = e.target.closest(".cfl"); if (warning) { showInfo(warning.dataset); return; }
    const n = e.target.closest(".node");
    if (n) {
      if (e.target.closest(".cfmark")) showInfo(conflictsOf(n.dataset.id)[0]);
      else select(n.dataset.id);
      return;
    }
    const c = e.target.closest("[data-go]");
    if (c) { e.preventDefault(); if (!c.classList.contains("row")) setTab("graph"); select(c.dataset.go); return; }
    if (e.target.closest("#graph")) closePanels();
  });

  // ---- tabs, orientation, language ----

  function setTab(t) {
    view.tab = t;
    document.querySelectorAll(".tabs button[data-tab]").forEach(function (b) { b.classList.toggle("on", b.dataset.tab === t); b.setAttribute("aria-pressed", b.dataset.tab === t); });
    document.querySelectorAll(".tabs button[data-dir]").forEach(function (b) { b.hidden = t !== "graph"; });
    $("graphwrap").hidden = t !== "graph";
    $("list").hidden = t !== "list";
    if (t === "graph") { sizeNodes(); if (!view.moved) fit(); }
    store.set("fm-tab", t);
  }
  document.querySelectorAll(".tabs button[data-tab]").forEach(function (b) { b.addEventListener("click", function () { setTab(b.dataset.tab); }); });
  function setDir(d) {
    view.dir = d;
    view.moved = false;
    document.querySelectorAll(".tabs button[data-dir]").forEach(function (b) { b.classList.toggle("on", b.dataset.dir === d); b.setAttribute("aria-pressed", b.dataset.dir === d); });
    store.set("fm-dir", d);
    if (G) { renderGraph(d); highlight(view.sel); }
  }
  document.querySelectorAll(".tabs button[data-dir]").forEach(function (b) { b.addEventListener("click", function () { setDir(b.dataset.dir); }); });
  document.querySelectorAll("[data-lang]").forEach(function (b) {
    b.addEventListener("click", function () {
      view.lang = b.dataset.lang;
      store.set("fm-lang", view.lang);
      if (!writerBusy) writeKey = null; // the writing box has words in it too; its text is kept as a draft
      if (G) render(); else { applyStatic(); paintHeader(); }
    });
  });

  // ---- data ----

  // call returns {status, data}; a network failure rejects.
  function call(method, path, body, headers) {
    const opt = { method: method, credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" } };
    Object.keys(headers || {}).forEach(function (k) { opt.headers[k] = headers[k]; });
    if (body !== undefined) { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
    return fetch(path, opt).then(function (r) {
      const ra = parseInt(r.headers.get("Retry-After"), 10) || 0;
      return r.json().then(function (data) { return { status: r.status, data: data, retryAfter: ra }; },
        function () { return { status: r.status, data: null, retryAfter: ra }; });
    });
  }

  // Signed out (the session ended): sign in again and come back. Not twice in a row, in case
  // the hub keeps refusing the page's requests.
  function signIn() {
    let last = 0;
    try { last = +sessionStorage.getItem("fm-signin") || 0; } catch (e) { }
    if (Date.now() - last < 60000) { showError(tr.failed("401 unauthorized")); return; }
    try { sessionStorage.setItem("fm-signin", String(Date.now())); } catch (e) { }
    location.assign("/signin?next=" + encodeURIComponent(location.pathname + location.hash));
  }
  function graphGone() {
    gone = true;
    if (stream) { stream.close(); stream = null; }
    $("conn").hidden = true;
    showError(tr.gone);
  }
  // Answers other than 200 from a GET of the graph: what the page does about them.
  function failed(r) {
    if (r.status === 401) signIn();
    else if (r.status === 404) graphGone();
    else showError(tr.failed(((r.data && r.data.error && r.data.error.message) || "HTTP " + r.status)));
  }

  function addEntry(e) {
    if (!e || typeof e.seq !== "number" || entries.has(e.seq)) return;
    entries.set(e.seq, e);
    if (e.seq > maxSeq) maxSeq = e.seq;
    // a hide record: the hidden entry loses its text here too
    if (e.kind === "hide" && e.reply_to != null && entries.has(e.reply_to)) {
      const t = entries.get(e.reply_to);
      t.hidden = true; t.body = null;
    }
    queueRefresh();
  }

  // How long to wait before trying again: Retry-After when the hub sent one, else the
  // growing pause; with jitter, so the tabs of a team do not all come back at once.
  function pause(r, delay) {
    // at most two minutes, whatever a proxy on the way says
    const base = r && r.retryAfter ? Math.min(r.retryAfter, 120) * 1000 : delay;
    return base * (0.8 + Math.random() * 0.4);
  }
  const retryable = function (r) { return r.status === 429 || r.status >= 500; };

  // The snapshot: one GET at a time, retried with a growing pause while the hub is
  // unreachable or busy (one chain only: while it waits, new calls do nothing), and again
  // while the stream announces a newer rev.
  let wantRev = 0, pulling = false;
  function pullSnapshot() {
    if (pulling || gone) return;
    pulling = true;
    let delay = 3000;
    const later = function (r) { setTimeout(attempt, pause(r, delay)); delay = Math.min(delay * 2, 60000); };
    const attempt = function () {
      if (gone) { pulling = false; return; }
      const headers = snap ? { "If-None-Match": '"' + snap.rev + '"' } : {};
      call("GET", api("/snapshot"), undefined, headers).then(function (r) {
        if (retryable(r)) { later(r); return; }
        pulling = false;
        if (r.status === 200 && r.data) {
          snap = r.data;
          showError("");
          render();
        } else if (r.status !== 304) { failed(r); return; }
        if (snap && snap.rev < wantRev) pullSnapshot();
      }, function () { later(null); });
    };
    attempt();
  }

  // Entries over REST (after a reset, or while the hub refuses the stream): from the last
  // one the page had when it started, page by page. The cursor is its own, retries included:
  // entries that come over the stream meanwhile must not make it skip the ones between.
  let paging = false;
  function pullEntries() {
    if (paging || gone) return;
    paging = true;
    let cursor = maxSeq, delay = 3000;
    const later = function (r) { setTimeout(next, pause(r, delay)); delay = Math.min(delay * 2, 60000); };
    const next = function () {
      if (gone) { paging = false; return; }
      call("GET", api("/entries?since=" + cursor + "&limit=500")).then(function (r) {
        if (retryable(r)) { later(r); return; }
        if (r.status !== 200 || !r.data) { paging = false; failed(r); return; }
        delay = 3000;
        r.data.entries.forEach(function (e) { addEntry(e); if (e.seq > cursor) cursor = e.seq; });
        if (r.data.more && r.data.entries.length) next(); else paging = false;
      }, function () { later(null); });
    };
    next();
  }

  // The stream: graph metadata, snapshot revisions and entries as they happen. The browser
  // reconnects by itself after a network error, sending the last entry's seq; when the hub
  // refuses the stream (401, 404, 429, 503) the browser gives up, and the page checks why and
  // opens a new one later.
  let stream = null, retry = 3000;
  function connect() {
    if (gone) return;
    const es = new EventSource(api("/stream?since=" + maxSeq));
    stream = es;
    es.addEventListener("open", function () { $("conn").hidden = true; retry = 3000; });
    es.addEventListener("graph", function (e) { meta = JSON.parse(e.data); paintHeader(); });
    es.addEventListener("snapshot", function (e) {
      const d = JSON.parse(e.data);
      if (snap && d.rev === snap.rev) { snap.wait_since = d.wait_since; queueRefresh(); return; }
      wantRev = Math.max(wantRev, d.rev);
      pullSnapshot();
    });
    es.addEventListener("entry", function (e) { addEntry(JSON.parse(e.data)); });
    es.addEventListener("reset", function () { wantRev = 0; if (snap) snap.rev = -1; pullSnapshot(); pullEntries(); });
    es.addEventListener("deleted", function () { graphGone(); });
    es.addEventListener("error", function () {
      if (es !== stream) return;
      $("conn").textContent = tr.conn;
      $("conn").hidden = false;
      if (es.readyState !== EventSource.CLOSED) return;
      stream = null;
      // refused (too many streams, the hub restarting): the page still loads what it can
      pullSnapshot();
      pullEntries();
      call("GET", api()).then(function (r) {
        if (r.status === 200) { meta = r.data; paintHeader(); } else if (r.status === 401 || r.status === 404) { failed(r); return; }
        setTimeout(connect, pause(null, retry));
        retry = Math.min(retry * 2, 60000);
      }, function () { setTimeout(connect, pause(null, retry)); retry = Math.min(retry * 2, 60000); });
    });
  }

  // ---- start ----

  applyStatic();
  setTab(view.tab);
  setDir(view.dir);
  paintHeader();
  setInterval(function () { paintHeader(); }, 30000);
  if (!graphId) { showError(tr.gone); return; }
  call("GET", "/api/v1/me").then(function (r) {
    if (r.status === 401) { signIn(); return; }
    if (r.status === 200) { me = r.data; paintHeader(); }
    try { sessionStorage.removeItem("fm-signin"); } catch (e) { }
    pullSnapshot();
    connect();
  }, function () { pullSnapshot(); connect(); });
})();
