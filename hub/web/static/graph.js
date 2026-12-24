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

  // Where the hub's pages live: "" on the hub; a copy served under a folder (the live demo)
  // sets data-root on <html>.
  const ROOT = document.documentElement.dataset.root || "";
  // A snapshot page (snapshot.js, share.js): the graph's data is in the file, nothing can be
  // changed, and times are as of the moment the snapshot was taken.
  const SNAP = window.FM_SNAPSHOT || null;
  const now = function () { return SNAP ? SNAP.taken : Date.now(); };
  const README = "https://github.com/makspost5/Flagman#readme";
  const INSTALL = "https://github.com/makspost5/Flagman/blob/main/docs/hub/install.md";

  const I18N = {
    ru: {
      overview: "Сводка графа", theme: "Сменить тему", full: "Во весь экран (F)", left: "Осталось",
      stagesDone: "Пройдено стадий", needsYou: "Ждут вас", needsAnswer: "Ждут ответа",
      title: "Граф", archived: "В архиве",
      state: { "wait-me": "Ждёт ответа", doing: "В работе", review: "На ревью", ready: "Можно начать", blocked: "Ждёт других", done: "Готово",
        todo: "Не начата" },
      waits: "Ждёт",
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
      handOver: "Передать граф…", handLogin: "Логин нового владельца", handSubmit: "Передать", handCancel: "Отмена",
      handHint: "Новый владелец должен хотя бы раз войти на хаб. fm прежнего владельца перестанет отправлять этот граф.",
      handDone: function (who) { return "Граф передан: " + who; },
      sessions: "Сессии", changes: "Последние изменения",
      allGraphs: "Все графы", tabGraph: "Граф", tabList: "Список",
      dirLr: "→ Слева направо", dirLrTip: "Зависимости слева направо",
      dirTb: "↓ Сверху вниз", dirTbTip: "Зависимости сверху вниз",
      zoomIn: "Приблизить", zoomOut: "Отдалить", fit: "Вписать", fitTip: "Вписать граф, не мельче 60%",
      help: "колесо — масштаб · зажать и тянуть — двигать · клик по пустому месту — снять выделение",
      empty: "Пунктов пока нет.",
      waiting: "Ждут ответа:", answeredList: "Ответ получен, ждут агента:", inReview: "На ревью:",
      free: "Свободны и без сессии:", waitOthers: "Ждут других:",
      conflict: "не стоит вести без договорённости:",
      and: "и",
      queue: "очередь:", noSession: "без сессии", session: "сессия",
      ask: "Вопрос:", dependsOn: "Зависит от",
      need: function (stage, part) { return "— нужно «" + stage + "»" + (part ? ", частично" : ""); },
      dependents: "От него зависят", conflicts: "Конфликты", details: "Описание", links: "Ссылки",
      task: "Задача", pr: "PR", noTask: "нет ссылки", noPr: "ещё нет", group: "Группа", sessionRow: "Сессия",
      progress: "Ход работы", copyAgent: "Скопировать для агента", copied: "Скопировано", copyText: "Показать текст",
      copyFailed: "Не удалось скопировать: текст выделен, нажмите Ctrl+C",
      lone: "Без связей", foldDone: function (n) { return "Готово: " + n; },
      waitsFor: "ждёт: ",
      notes: "Заметки", noNotes: "Заметок пока нет.",
      writeNote: "Написать заметку", close: "Закрыть",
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
      parents: "Родительские графы",
      subgraph: "Подграф",
      subProgress: function (done, total) { return "подграф: " + done + " из " + total; },
      subWaiting: function (n) { return "ждут: " + n; },
      subGone: "подграф недоступен",
      subCycle: "Связи подграфов замыкаются в цикл или слишком глубоки: пункт, на котором обход остановился, взят как записан у владельца.",
      subOpen: "Открыть",
      ownerStill: function (state) { return "в графе владельца ещё " + state.toLowerCase(); },
      status: { todo: "не начата", doing: "в работе", "wait-me": "ждёт ответа", review: "на ревью", done: "готово" },
      statusLabel: "Сменить статус", noStage: "ни одной", cancel: "Отмена", undo: "Отменить",
      transitions: { todo: "Вернуть в план", doing: "Взять в работу", review: "Отправить на ревью", "wait-me": "Запросить ответ…", done: "Завершить" },
      askNow: "Задать вопрос", withNote: "Добавить комментарий", reopen: "Переоткрыть",
      taskNotes: "Заметки к задаче", attach: "Привязать заметку", wholeGraph: "Весь граф",
      findTask: "Найти задачу по коду или названию", noMatch: "Задача не найдена",
      allNotes: "Все", graphOnly: "К графу", itemsOnly: "К задачам",
      stageOf: function (name) { return "стадия " + name; },
      questionPh: "Вопрос к владельцу: обязателен, когда пункт ждёт ответа…", notePh: "Заметка, если нужна…",
      moveBtn: "Перенести",
      subMoveOff: "Статус и стадию этого пункта задаёт подграф: здесь их не меняют.",
      snapshotOf: function (title, when) {
        return "Снимок графа «" + title + "» на " + when + ". На общем хабе Flagman вашей команды здесь можно " +
          "отвечать на вопросы, двигать пункты и видеть изменения вживую.";
      },
      share: "Поделиться снимком: картинка и страница для тех, у кого нет хаба",
      whatIs: "Что такое Flagman", howTo: "Как развернуть хаб", notInSnapshot: "Не входит в снимок",
      subgraphStatus: "Статус этого пункта теперь берётся из подграфа.",
      graphChanged: "Граф изменился, пока вы выбирали: проверьте и повторите.",
      pending: function (to) { return "Ждёт fm владельца: → " + to; },
      notApplied: function (to) { return "Не применено: владелец изменил пункт (просили → " + to + ")"; },
      pendingMark: "ждёт fm",
      history: "История", olderHistory: "Есть и более старые изменения.",
      byOwner: function (who) { return who + ", владелец в своём графе"; },
      byMove: function (who, seq) { return who + " с хаба, #" + seq; },
      appeared: "появился", removed: "удалён"
    },
    en: {
      overview: "Graph overview", theme: "Switch theme", full: "Full screen (F)", left: "Remaining",
      stagesDone: "Stages reached", needsYou: "Waiting", needsAnswer: "Waiting",
      title: "Graph", archived: "Archived",
      state: { "wait-me": "Waiting for an answer", doing: "In progress", review: "In review", ready: "Ready to start", blocked: "Waiting on others",
        done: "Done", todo: "Not started" },
      waits: "Waiting",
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
      handOver: "Hand over…", handLogin: "Login of the new owner", handSubmit: "Hand over", handCancel: "Cancel",
      handHint: "The new owner must have signed in to the hub once. The previous owner's fm stops sending this graph.",
      handDone: function (who) { return "Handed over to " + who; },
      sessions: "Sessions", changes: "Recent changes",
      allGraphs: "All graphs", tabGraph: "Graph", tabList: "List",
      dirLr: "→ Left to right", dirLrTip: "Dependencies left to right",
      dirTb: "↓ Top to bottom", dirTbTip: "Dependencies top to bottom",
      zoomIn: "Zoom in", zoomOut: "Zoom out", fit: "Fit", fitTip: "Fit the graph, no smaller than 60%",
      help: "wheel — zoom · press and drag — move · click on empty space — clear selection",
      empty: "No items yet.",
      waiting: "Waiting for an answer:", answeredList: "Answered, waiting for the agent:", inReview: "In review:",
      free: "Free and without a session:", waitOthers: "Waiting on others:",
      conflict: "should not run without an agreement:",
      and: "and",
      queue: "queue:", noSession: "no session", session: "session",
      ask: "Question:", dependsOn: "Depends on",
      need: function (stage, part) { return "— needs “" + stage + "”" + (part ? ", partly" : ""); },
      dependents: "Needed by", conflicts: "Conflicts", details: "Description", links: "Links",
      task: "Task", pr: "PR", noTask: "no link", noPr: "not yet", group: "Group", sessionRow: "Session",
      progress: "Progress", copyAgent: "Copy for the agent", copied: "Copied", copyText: "Show the text",
      copyFailed: "Could not copy: the text is selected, press Ctrl+C",
      lone: "Not linked", foldDone: function (n) { return "Done: " + n; },
      waitsFor: "waits for: ",
      notes: "Notes", noNotes: "No notes yet.",
      writeNote: "Write a note", close: "Close",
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
      parents: "Parent graphs",
      subgraph: "Subgraph",
      subProgress: function (done, total) { return "subgraph: " + done + " of " + total; },
      subWaiting: function (n) { return "waiting: " + n; },
      subGone: "subgraph unavailable",
      subCycle: "The subgraph links loop or go too deep: the item where the walk stopped is taken as its owner recorded it.",
      subOpen: "Open",
      ownerStill: function (state) { return "the owner's graph still says " + state.toLowerCase(); },
      status: { todo: "not started", doing: "in progress", "wait-me": "waiting for an answer", review: "in review", done: "done" },
      statusLabel: "Change status", noStage: "none yet", cancel: "Cancel", undo: "Undo",
      transitions: { todo: "Return to plan", doing: "Start work", review: "Send for review", "wait-me": "Request an answer…", done: "Mark done" },
      askNow: "Ask question", withNote: "Add a comment", reopen: "Reopen",
      taskNotes: "Task notes", attach: "Attach note", wholeGraph: "Whole graph",
      findTask: "Search by task ID or title", noMatch: "No matching task",
      allNotes: "All", graphOnly: "Graph", itemsOnly: "Tasks",
      stageOf: function (name) { return "stage " + name; },
      questionPh: "A question for the owner: needed when the item waits for an answer…", notePh: "A note, if you like…",
      moveBtn: "Move",
      subMoveOff: "This item's status and stage come from its subgraph: they are not changed here.",
      snapshotOf: function (title, when) {
        return "Snapshot of " + title + " as of " + when + ". On your team's Flagman hub you could answer " +
          "questions here, move items and see changes live.";
      },
      share: "Share a snapshot: a picture and a page for people without the hub",
      whatIs: "What is Flagman", howTo: "How to set up a hub", notInSnapshot: "Not part of this snapshot",
      subgraphStatus: "This item's status now follows its subgraph.",
      graphChanged: "The graph changed while you were choosing: check and try again.",
      pending: function (to) { return "Waiting for the owner's fm: → " + to; },
      notApplied: function (to) { return "Not applied: the owner changed the item (asked → " + to + ")"; },
      pendingMark: "waiting for fm",
      history: "History", olderHistory: "There are older changes too.",
      byOwner: function (who) { return who + ", the owner, in their graph"; },
      byMove: function (who, seq) { return who + " on the hub, #" + seq; },
      appeared: "added", removed: "removed"
    }
  };
  const STATUSES = ["doing", "review", "wait-me", "done", "todo"]; // snapshot-fields.json, items[].status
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
    return isNaN(t) ? null : Math.max(0, Math.floor((now() - t) / 60000));
  }
  function clock(iso) {
    const t = new Date(iso || "");
    if (isNaN(t)) return "";
    const pad = function (n) { return (n < 10 ? "0" : "") + n; };
    const hm = pad(t.getHours()) + ":" + pad(t.getMinutes());
    return t.toDateString() === new Date(now()).toDateString() ? hm : t.getFullYear() + "-" + pad(t.getMonth() + 1) + "-" + pad(t.getDate()) + " " + hm;
  }
  function person(u) {
    if (!u) return "";
    return "@" + u.login + (u.name ? " (" + u.name + ")" : "");
  }

  // ---- state ----

  const m = location.pathname.startsWith(ROOT + "/") ?
    /^\/g\/([a-z0-9]{1,64})\/?$/.exec(location.pathname.slice(ROOT.length)) : null;
  const graphId = SNAP ? SNAP.graph : m ? m[1] : null;
  const api = function (rest) { return ROOT + "/api/v1/graphs/" + graphId + (rest || ""); };
  let hash = ""; try { hash = decodeURIComponent(location.hash.slice(1)); } catch (e) { }
  const view = {
    lang: document.documentElement.lang,
    dir: oneOf(store.get("fm-dir"), ["lr", "tb"]) || (innerWidth < 680 ? "tb" : "lr"),
    tab: oneOf(store.get("fm-tab"), ["graph", "list"]) || "graph",
    sel: hash || null,
    loneDone: false, // the finished items of the "not linked" block are shown
    notes: !hash && new URLSearchParams(location.search).get("notes") === "1",
    moved: false // the user panned or zoomed: a redraw keeps the viewBox
  };
  let tr = I18N.en;
  let meta = null, snap = null, gone = false, isAdmin = false, myId = null;
  const entries = new Map(); // seq -> entry, hide records included
  let maxSeq = 0;
  let G = null, STAGES = [], LAST = -1, byId = dict(), sessById = dict(), groupIdx = dict(), dependents = dict(), counts = dict();
  let depth = dict(), cols = [], lone = [], answeredBy = dict(), lastMove = dict();
  let subs = dict(), parents = []; // GET /subgraphs by item id; GET /parents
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
    attention.textContent = "⚑ " + (SNAP ? tr.needsAnswer : tr.needsYou) + " " + waiting.length;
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
    if (document.querySelector("dialog[open]")) return;
    if (picker) {
      if (e.key === "Escape") { e.preventDefault(); dismissPicker(true); }
      return;
    }
    if (e.code === "KeyN" && !e.repeat && !e.ctrlKey && !e.metaKey && !e.altKey &&
        !e.target.closest("textarea, input, select, [contenteditable]")) { notesBtn.click(); return; }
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
    if ((e.key === "Enter" || e.key === " ") && e.target.matches(".node, .cfl, .fold")) {
      e.preventDefault();
      if (e.target.matches(".fold")) toggleLone();
      else if (e.target.matches(".node")) select(e.target.dataset.id);
      else showInfo(e.target.dataset);
    }
  });

  // SVG text does not ellipsize. Keep long ids, translations and stage counts inside their node.
  // Titles are cut to measured width in fmCard; here the short labels that would overlap shrink.
  function sizeNodes() {
    if (!box.clientWidth) return;
    const limits = { nid: 0.45, nmeta: 0.55 }; // shares of the top row, between the paddings and a gap
    const changes = [];
    box.querySelectorAll("text[textLength]").forEach(function (t) { t.removeAttribute("textLength"); });
    box.querySelectorAll(".node").forEach(function (node) {
      const width = Number(node.querySelector(".box").getAttribute("width"));
      node.querySelectorAll(".nid, .nmeta").forEach(function (txt) {
        const limit = txt.classList.contains("nstate") ? stateRoom(node) : (width - 32) * limits[txt.classList[0]];
        if (txt.getComputedTextLength() > limit) changes.push([txt, limit]);
      });
    });
    changes.forEach(function (pair) {
      pair[0].setAttribute("textLength", pair[1]);
      pair[0].setAttribute("lengthAdjust", "spacingAndGlyphs");
    });
  }

  // Between the stage markers and the right edge of the card; an unlinked item has its state in
  // the top row, next to the id.
  function stateRoom(node) {
    const width = Number(node.querySelector(".box").getAttribute("width"));
    if (node.classList.contains("lone")) return (width - 32) * 0.55;
    return width - 32 - STAGES.length * window.fmStageStep(width, STAGES.length || 1, details === "full");
  }

  function langOf() {
    return view.lang === "ru" ? "ru" : "en";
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
    // The owner recorded the item done (at the last stage), but its subgraph was reopened since:
    // that stage is stale, so only the live status counts and the dependents wait again.
    if (t.recorded === "done" && t.status !== "done") return false;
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

  // ---- subgraphs ----

  // The hub's live summary of the graph an item links to (GET /subgraphs), or null: none read
  // yet, or one read for a link the item no longer has.
  function subOf(it) {
    const x = it.sub != null && own(subs, it.id) ? subs[it.id] : null;
    return x && x.graph === it.sub ? x : null;
  }
  // The status the hub computes from the subgraph replaces the recorded one before anything
  // reads it, so the item's mark, the readiness of the items that depend on it and the
  // progress all agree. The recorded status is kept to say when the owner's graph lags.
  function liveStatuses() {
    G.items.forEach(function (it) {
      if (!own(it, "recorded")) it.recorded = it.status;
      const x = subOf(it);
      it.status = (x && x.available && oneOf(x.status, STATUSES)) || it.recorded;
    });
  }
  // "subgraph: 2 of 3 · waiting: 1 · @ivan", or that it is unavailable; null without a summary.
  function subLabel(it) {
    const x = subOf(it);
    if (!x) return null;
    if (!x.available) return tr.subGone;
    const n = x.items || {};
    return [tr.subProgress(n.done || 0, n.total || 0), n.waiting ? tr.subWaiting(n.waiting) : "",
      x.owner ? "@" + x.owner.login : ""].filter(Boolean).join(" · ");
  }
  // The short mark on a node: "▸ 2/3".
  function subMark(it) {
    const x = subOf(it), n = (x && x.items) || {};
    return "▸" + (x && x.available ? " " + (n.done || 0) + "/" + (n.total || 0) : "");
  }
  // "the owner's graph still says not started" while the recorded status lags the live one.
  function lagNote(it) {
    return it.recorded !== it.status && own(tr.state, it.recorded) ? tr.ownerStill(tr.state[it.recorded]) : null;
  }
  // A link to another graph of this hub; the id is data, so it is encoded.
  function graphLink(id, label) {
    if (SNAP) return h("span", { class: "offSnapshot", title: tr.notInSnapshot }, label);
    const a = h("a", null, label);
    a.href = ROOT + "/g/" + encodeURIComponent(id);
    return a;
  }

  // When each item got its current status, by the snapshot's history (oldest first). A step to
  // another stage within the same status keeps the time. fm writes local time without a zone.
  function statusTimes() {
    const times = new Map();
    const note = function (id, status, at) {
      const was = times.get(id);
      if (!was || was.status !== status) times.set(id, { status, at });
    };
    for (const row of Array.isArray(G.history) ? G.history : []) {
      if (!row || typeof row.msg !== "string") continue;
      const at = typeof row.at === "string" ? Date.parse(row.at) : NaN;
      const set = /^(?:set|start|done|ask|next) (\S+) (?:stage=(?:(?! (?:summary|title|wait)=).)* )?status=([\w-]+)/.exec(row.msg);
      if (set) { note(set[1], set[2], at); continue; }
      // A single sync may apply several moves and answers from the hub.
      for (const move of row.msg.split("; ")) {
        const moved = /^(\S+) (doing|review|wait-me|done|todo)(?:, stage .*: moved|: answered) on the hub by @/.exec(move);
        if (moved) note(moved[1], moved[2], at);
      }
    }
    return times;
  }
  // Minutes in the current status. "Ready" and "blocked" come from other items and an answer
  // from the journal, so the history does not say when they began.
  function statusAge(it) {
    const since = it.sub == null && it.status !== "todo" && !it.answered ? it.since : null;
    const age = since && since.status === it.status ? Math.floor((now() - since.at) / 60000) : 0;
    return age >= 1 ? " · " + tr.span(age) : "";
  }

  function buildModel() {
    G.items = G.items || [];
    liveStatuses();
    STAGES = G.stages || []; LAST = STAGES.length - 1;
    byId = dict(); G.items.forEach(function (it, i) { it.idx = i; byId[it.id] = it; });
    sessById = dict(); (G.sessions || []).forEach(function (x) { sessById[x.id] = x; });
    groupIdx = dict(); (G.groups || []).forEach(function (g, i) { groupIdx[g.id] = i; });
    const times = statusTimes();
    G.items.forEach(function (it) {
      it.state = stateOf(it);
      it.since = times.get(it.id);
    });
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
    lone = window.fmGraph.loneItems(G, liveConflict);
    const layered = G.items.filter(function (it) { return lone.indexOf(it) < 0; });
    // The hub does not refuse dependency cycles: a cycle can leave a layer empty, so the layers
    // are renumbered without gaps (an arrow of a cycle then runs backwards).
    const used = layered.map(function (it) { return depth[it.id]; })
      .filter(function (d, i, a) { return a.indexOf(d) === i; }).sort(function (a, b) { return a - b; });
    cols = used.map(function () { return []; });
    layered.forEach(function (it) { depth[it.id] = used.indexOf(depth[it.id]); cols[depth[it.id]].push(it); });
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
  // An item linked to a subgraph shows none: the hub takes no new move of it, and fm applies
  // none that came before the link.
  function moveOf(it, e, moves) {
    if (!e || it.sub != null || isAt(it, e.move.to)) return null;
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

  // The way up from a subgraph: "↑ Payments / A3 · Mobile / M5", one link per parent item.
  function paintParents() {
    const nav = $("parents"), out = [], was = nav.hidden;
    parents.forEach(function (p) {
      if (!p || typeof p.graph !== "string") return;
      if (out.length) out.push(" · ");
      const a = graphLink(p.graph, [(p.title || p.graph) + " / ", h("b", null, String(p.item))]);
      if (p.item_title) a.title = p.item_title;
      out.push(a);
    });
    nav.hidden = !out.length;
    nav.setAttribute("aria-label", tr.parents);
    fill(nav, out.length ? [h("span", { "aria-hidden": "true" }, "↑ ")].concat(out) : null);
    // the row takes height from the graph: one the person left alone fits the new box
    if (nav.hidden !== was && !view.moved && box.querySelector("svg")) fit();
  }

  function paintHeader() {
    paintParents();
    const T = (G && G.task) || {};
    fill($("title"), G ? [T.key ? T.key + " · " : "", T.title || ""] : tr.loading);
    const parts = [];
    if (meta && meta.archived) parts.push(h("b", null, tr.archived));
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
    stale.hidden = !!SNAP || (meta && meta.archived) || synced == null || synced < STALE_MIN;
    if (!stale.hidden) stale.textContent = tr.stale(tr.span(synced));
    paintSnapshotBanner(T.title || (SNAP && SNAP.title) || "");
    paintHandover();
    setTitle();
  }

  // An admin on the web hands the graph to another person (POST .../owner). The box sits
  // apart from #sub, which paintHeader rebuilds, so an open form keeps what was typed.
  function paintHandover() {
    const box = $("handover");
    box.hidden = !isAdmin || !meta || gone;
    if (box.hidden || box.childElementCount) return;
    closedHandover(box, null);
  }
  function closedHandover(box, notice) {
    const open = action("open", tr.handOver, function () { openHandover(box); }, tr.handOver);
    fill(box, [open, notice ? h("p", { role: "status" }, notice) : null]);
  }
  function openHandover(box) {
    const input = h("input", { type: "text", name: "login", autocomplete: "off", spellcheck: "false", maxlength: "200",
      required: "", placeholder: tr.handLogin, "aria-label": tr.handLogin });
    const submit = h("button", { type: "submit" }, tr.handSubmit);
    const msg = h("p", { role: "status" }, tr.handHint);
    const form = h("form", null, input, submit,
      action("cancel", tr.handCancel, function () { closedHandover(box, null); }, tr.handCancel));
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      const login = input.value.trim().replace(/^@/, "");
      if (!login) return;
      submit.disabled = true;
      call("POST", ROOT + "/api/v1/graphs/" + encodeURIComponent(graphId) + "/owner", { login: login }).then(function (r) {
        submit.disabled = false;
        if (r.status === 200 && r.data && r.data.owner) {
          meta = r.data;
          paintHeader();
          closedHandover(box, tr.handDone(person(meta.owner)));
          return;
        }
        if (r.status === 401) { signIn(); return; }
        msg.className = "bad";
        msg.textContent = (r.data && r.data.error && r.data.error.message) || "HTTP " + r.status;
      }, function () {
        submit.disabled = false;
        msg.className = "bad";
        msg.textContent = tr.conn;
      });
    });
    fill(box, [form, msg]);
    input.focus({ preventScroll: true });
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
          it.sub != null ? h("span", { class: "subl" }, " ▸ " + [subLabel(it) || it.sub, lagNote(it)].filter(Boolean).join(" · ")) : null,
          it.move && it.move.pending ? h("span", { class: "pending", title: moveText(it) }, " ⇢ " + tr.pendingMark) : null));
      });
    });
    fill(el, out);
  }

  // ---- the card: an item, or the whole graph when nothing is selected ----

  const detail = $("detail");
  // The item's head and its question, what a member does most (move it, answer), what the item is
  // about, its notes and history, then what it is linked to.
  const cardInfo = h("div"), cardMove = h("div"), cardFacts = h("div"), cardHistory = h("div"), cardMore = h("div"), cardNotes = h("div"), cardWrite = h("div");
  detail.append(cardInfo, cardMove, cardWrite, cardFacts, cardNotes, cardHistory, cardMore);
  // Cards float over the canvas so opening one keeps the same graph coordinates.
  const mainBox = document.querySelector(".main"), notesBtn = $("notesBtn");
  let panelOpen = false; // the page starts with the card hidden
  function icon(name, size = 16) {
    const paths = {
      note: "M5 4h15v11l-5 5H5z M15 20v-5h5 M8 8h8 M8 12h5",
      search: "M17 10a7 7 0 1 0-14 0a7 7 0 1 0 14 0ZM15 15l6 6",
      flag: "M5 21V4m0 1c6-5 8 3 15-1v10c-7 4-9-4-15 1",
      chevron: "m9 6 6 6-6 6", cross: "M6 6l12 12M6 18 18 6",
      arrow: "M12 19V5m-6 6 6-6 6 6", back: "m10 5-7 7 7 7 M3 12h17",
      mark: "M4 4h6v6H4z M14 14h6v6h-6z M7 10v4q0 3 3 3h4",
      check: "m4 12 5 5L20 6"
    };
    return s("svg", { viewBox: "0 0 24 24", width: size, height: size, fill: "none", stroke: "currentColor",
      "stroke-width": 1.7, "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true",
      class: name === "chevron" ? "caret" : null }, s("path", { d: paths[name] }));
  }
  function stateIcon(state) {
    return h("span", { class: "stateGlyph state-" + state, "aria-hidden": "true" },
      state === "done" ? icon("check", 12) : state === "wait-me" ? icon("flag", 12) : null);
  }
  function action(cls, label, handler, ...content) {
    const b = h("button", { type: "button", class: cls, title: label, "aria-label": label }, content.length ? content : label);
    b.addEventListener("click", handler);
    return b;
  }
  let picker = null;
  function dismissPicker(restore) {
    if (!picker) return;
    const {trigger, menu} = picker;
    picker = null;
    trigger.setAttribute("aria-expanded", "false");
    menu.remove();
    if (restore && trigger.isConnected) trigger.focus({ preventScroll: true });
  }
  function outside(e) {
    if (picker && !picker.menu.contains(e.target) && !picker.trigger.contains(e.target)) dismissPicker();
  }
  document.addEventListener("pointerdown", outside, true);
  document.addEventListener("focusin", outside);
  window.addEventListener("resize", function () { if (picker) picker.place(); });
  detail.addEventListener("scroll", function () { if (picker) picker.place(); });
  function popup(trigger, title, kind) {
    if (picker && picker.trigger === trigger) { dismissPicker(true); return null; }
    dismissPicker();
    const menu = h("div", { class: "picker " + kind, role: "dialog", "aria-label": title });
    trigger.setAttribute("aria-expanded", "true");
    document.body.append(menu);
    function place() {
      const r = trigger.getBoundingClientRect(), m = menu.getBoundingClientRect();
      const above = r.top - 16, below = innerHeight - r.bottom - 16;
      const flip = kind === "destMenu" || (below < m.height && above > below);
      const top = flip ? r.top - 7 - m.height : r.bottom + 7;
      const left = Math.min(innerWidth, detail.getBoundingClientRect().right) - m.width - 10;
      menu.style.left = Math.max(10, Math.min(left, r.left)) + "px";
      menu.style.top = Math.max(10, Math.min(innerHeight - 10 - m.height, top)) + "px";
    }
    picker = { trigger, menu, place };
    return picker;
  }
  // Both pickers use real buttons, with search for the (potentially long) list of tasks.
  function chooseMenu(trigger, title, rows, selected, pick, search) {
    const p = popup(trigger, title, search ? "destMenu" : "statusMenu");
    if (!p) return;
    const list = h("div", { class: "optionList" });
    const input = search ? h("input", { type: "search", placeholder: tr.findTask, "aria-label": tr.findTask }) : null;
    const withNote = search ? null : h("input", { type: "checkbox" });
    fill(p.menu, search ? h("label", { class: "optionQuery" }, icon("search"), input) :
      h("div", { class: "optionHeader" }, title), list,
      withNote ? h("label", { class: "withNote" }, withNote, tr.withNote) : null);
    function draw() {
      const q = input ? input.value.trim().toLowerCase() : "";
      list.replaceChildren();
      for (const row of rows) {
        const label = row.key ? row.key + " · " + row.label : row.label;
        if (q && !label.toLowerCase().includes(q)) continue;
        const current = row.value === selected;
        const b = action("pickOption", label, function () {
          dismissPicker(true);
          if (!current) pick(row.value, withNote && withNote.checked);
        }, row.state ? stateIcon(row.state) : icon("mark"), row.key ? h("code", null, row.key) : null,
        h("span", { class: "optionLabel" }, row.label), current ? icon("check") : null);
        b.dataset.choice = row.value;
        if (current) b.setAttribute("aria-current", "true");
        list.append(b);
      }
      if (!list.childElementCount) list.append(h("div", { class: "noFound", role: "status" }, tr.noMatch));
      p.place();
    }
    draw();
    if (input) input.addEventListener("input", draw);
    (input || list.querySelector('[aria-current="true"]') || list.firstChild).focus({ preventScroll: true });
    p.menu.addEventListener("keydown", function (e) {
      if (e.isComposing || e.target === withNote) return;
      const buttons = Array.from(list.querySelectorAll("button")), i = buttons.indexOf(e.target);
      if (!buttons.length) return;
      if (e.key === "Enter" && e.target === input) { e.preventDefault(); buttons[0].click(); }
      if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
      e.preventDefault();
      if (e.key === "ArrowUp" && i === 0 && input) { input.focus(); return; }
      const next = e.key === "ArrowDown" ? i + 1 : (i <= 0 ? buttons.length : i) - 1;
      buttons[next % buttons.length].focus();
    });
  }

  const notebook = h("section", { class: "notebook" });
  const feed = h("div", { class: "feed" }), composer = h("div", { class: "composer" });
  const notebookHead = h("div", { class: "nbHead" }), filters = h("div", { class: "scope" });
  notebook.append(notebookHead, filters, feed, composer);
  detail.append(notebook);
  let scope = "all", taskFilter = null, target = "", composerKey = null;
  function showNotebook(id) {
    info.hidden = true;
    view.notes = true;
    view.sel = null;
    setHash(null);
    scope = id ? "task" : "all";
    taskFilter = id;
    target = id || "";
    feed.scrollTop = 0;
    paintSelection();
  }
  notesBtn.addEventListener("click", function () {
    if (view.notes) closeCard(); else showNotebook(null);
  });
  function journalEntries() {
    return Array.from(entries.values()).filter(e => e.kind !== "hide").sort((a, b) => b.seq - a.seq);
  }
  function taskNotes(it, count) {
    return action("itemNotes", tr.taskNotes + " · " + count, () => showNotebook(it.id),
      icon("note"), tr.taskNotes, h("b", null, count), icon("chevron", 14));
  }
  function destination() {
    const b = action("destTrigger", tr.attach, function () {
      const rows = [{ value: "", label: tr.wholeGraph }];
      for (const it of G.items) rows.push({ value: it.id, key: it.id, label: it.title, state: it.state });
      chooseMenu(b, tr.attach, rows, target, function (id) {
        const input = composer.querySelector("textarea");
        const next = JSON.stringify(["comment", id]);
        if (input.value && !draft(next)) {
          draft(next, input.value);
          draft(JSON.stringify(["comment", target]), "");
        }
        target = id;
        paintComposer();
        composer.querySelector("textarea").focus();
      }, true);
    });
    const it = byId[target];
    const label = it ? it.id + " · " + it.title : target || tr.wholeGraph;
    b.setAttribute("aria-label", tr.attach + " · " + label);
    b.setAttribute("aria-haspopup", "dialog");
    b.setAttribute("aria-expanded", "false");
    fill(b, it ? stateIcon(it.state) : icon("mark"), h("span", { class: "destLabel" }, label), icon("chevron", 14));
    return b;
  }
  function paintComposer() {
    const key = JSON.stringify([target, langOf(), snap.rev]);
    if (key === composerKey || writerBusy) return;
    const editing = composer.contains(document.activeElement);
    const old = composer.querySelector("textarea");
    if (picker && composer.contains(picker.trigger)) dismissPicker();
    composerKey = key;
    fill(composer, writer(target, true));
    if (editing && old) {
      const field = composer.querySelector("textarea");
      field.focus({ preventScroll: true });
      field.setSelectionRange(old.selectionStart, old.selectionEnd);
    }
  }
  function paintNotebook(all) {
    if (taskFilter && !own(byId, taskFilter)) { scope = "all"; taskFilter = null; }
    const selected = taskFilter && byId[taskFilter];
    fill(notebookHead, icon("note", 18), h("strong", null, tr.notes), h("b", null, all.length),
      action("cancel", tr.close, closeCard, icon("cross", 19)));
    const choices = [["all", tr.allNotes], ["graph", tr.graphOnly], ["items", tr.itemsOnly]];
    if (selected) choices.push(["task", selected.id]);
    fill(filters, choices.map(function ([key, label]) {
      const b = action("", label, function () {
        scope = key;
        if (!composer.querySelector("textarea").value && !writerBusy) {
          if (key === "task") target = selected.id;
          else if (key === "items") target = target || (G.items[0] && G.items[0].id) || "";
          else target = "";
        }
        feed.scrollTop = 0;
        paintNotebook(all);
      });
      b.setAttribute("aria-pressed", String(key === scope));
      return b;
    }));
    const visible = all.filter(function (e) {
      if (scope === "task") return e.item === taskFilter;
      const item = e.item != null && own(byId, e.item);
      return scope === "all" || (scope === "items" ? item : !item);
    });
    const top = feed.scrollTop;
    fill(feed, selected && scope === "task" ? action("backTo", selected.title, () => select(selected.id),
      icon("back"), selected.id + " · " + selected.title) : null, notesList(visible));
    feed.scrollTop = top;
    paintComposer();
  }
  function closeCard() { view.notes = false; clearSelection(); notesBtn.focus(); }
  let writeKey = null, writerBusy = false, moveKey = null, factsKey = null, historyAsked = null;

  function paintSelection() {
    const it = view.sel && own(byId, view.sel) ? byId[view.sel] : null;
    if (view.sel && G && !it) { view.sel = null; setHash(null); }
    highlight(view.sel);
    document.querySelectorAll(".row").forEach(function (r) { r.classList.toggle("sel", r.dataset.go === view.sel); });
    if (!G) return;
    $("noteCount").textContent = String(entries.size - hiddenRecords);
    notesBtn.setAttribute("aria-expanded", String(!!view.notes));
    notesBtn.classList.toggle("on", !!view.notes);
    const open = !!it || view.notes;
    if (open !== panelOpen) {
      panelOpen = open;
      detail.hidden = !open;
      mainBox.classList.toggle("nodetail", !open);
    }
    detail.classList.toggle("writing", !!view.notes);
    if (!it && picker && cardMove.contains(picker.trigger)) dismissPicker();
    if (!view.notes && picker && composer.contains(picker.trigger)) dismissPicker();
    if (!view.notes && feed.firstChild) feed.replaceChildren();
    if (!open) return;
    if (view.notes) { paintNotebook(journalEntries()); return; }
    const closer = action("close", tr.close, closeCard, "×");
    fill(cardInfo, closer, itemHead(it));
    const mk = JSON.stringify([it.id, snap.rev, it.status, langOf(), it.move && it.move.entry.seq, !!sending.has(it.id), failures.has(it.id)]);
    if (mk !== moveKey) {
      if (picker && cardMove.contains(picker.trigger)) dismissPicker();
      moveKey = mk;
      fill(cardMove, mover(it));
    }
    // Painted again only when something in it changed: the text for an agent may be open and selected.
    const text = agentTextOf(it), fk = JSON.stringify([it.id, it.state, it.summary, it.details, it.links, it.group, it.session,
      (G.groups || [])[groupIdx[it.group]], sessById[it.session], langOf(), text]);
    if (fk !== factsKey) {
      const shown = cardFacts.querySelector(".agent details[open]");
      const stay = !!shown && JSON.parse(factsKey)[0] === it.id;
      factsKey = fk;
      fill(cardFacts, itemFacts(it, text));
      if (stay && cardFacts.querySelector(".agent details")) cardFacts.querySelector(".agent details").open = true;
    }
    if (historyAsked !== it.id + ":" + snap.rev) loadHistory(it.id, snap.rev);
    const expanded = cardHistory.querySelector("details[open]");
    fill(cardHistory, historyList(it));
    if (expanded && expanded.dataset.item === it.id && cardHistory.querySelector("details")) cardHistory.querySelector("details").open = true;
    fill(cardMore, itemMore(it));
    let count = 0;
    entries.forEach(function (e) { if (e.kind !== "hide" && e.item === it.id) count++; });
    fill(cardNotes, taskNotes(it, count));
    const key = JSON.stringify([it.id, it.state === "wait-me", langOf()]);
    if (key !== writeKey) {
      writeKey = key;
      fill(cardWrite, it.state === "wait-me" ? writer(it.id, false) : null);
    }
  }

  // The top of an item's card: what it is and where it stands.
  function itemHead(it) {
    const out = [h("h3", null, it.id + " · " + it.title)];
    const meta = [it.status === "todo" ? stateLabel(it) : null, lagNote(it)].filter(Boolean);
    if (meta.length) out.push(h("div", { class: "taskMeta" }, meta.join(" · ")));
    if (it.wait) {
      out.push(h("div", { class: "ask" + (it.answered ? " answered" : "") }, h("b", null, tr.ask), " ", it.wait,
        it.answered ? [h("br"), h("span", { class: "answeredNote" }, tr.answered)] : null));
    } else if (it.answered) {
      out.push(h("p", { class: "answeredNote" }, tr.answered));
    }
    return out;
  }

  // What an item is about: its task and pull request (told by the address of a link), the other
  // links, group and session; the description, the text for an agent, the progress.
  function itemFacts(it, text) {
    const by = { task: [], pr: [], link: [] }, rows = [];
    window.fmGraph.linkInfos(it.links).forEach(function (info, i) {
      const l = it.links[i], out = by[info.kind];
      if (out.length) out.push(", ");
      out.push(h("span", { title: info.tip }, link(l && l.href, info.name)));
    });
    const row = function (name, value) { if (value && value.length !== 0) rows.push(h("dt", null, name), h("dd", null, value)); };
    // A finished item without a pull request misses nothing, and in a snapshot nobody adds one.
    const none = function (words) { return SNAP || it.state === "done" ? null : h("span", { class: "muted" }, words); };
    const grp = (G.groups || [])[groupIdx[it.group]], sess = sessById[it.session];
    row(tr.task, by.task.length ? by.task : none(tr.noTask));
    row(tr.pr, by.pr.length ? by.pr : none(tr.noPr));
    row(tr.links, by.link);
    row(tr.group, it.group && ((grp && grp.title) || it.group));
    row(tr.sessionRow, it.session && ((sess && sess.name) || it.session));
    return [rows.length ? h("dl", { class: "facts" }, rows) : null,
      it.details && it.details.length ? [h("h4", null, tr.details), it.details.map(function (d) { return h("p", { class: "text" }, d); })] : null,
      text ? agentBlock(text) : null,
      it.summary ? [h("h4", null, tr.progress), h("p", { class: "text" }, it.summary)] : null];
  }

  // The text the owner gives to an agent, or null: fm changes only one's own graph, nobody takes
  // a finished item, and one that stands for a subgraph is worked on there.
  function agentTextOf(it) {
    const mine = !SNAP && !!myId && !!meta && !!meta.owner && meta.owner.id === myId;
    if (!mine || it.state === "done" || it.sub != null) return null;
    return window.fmGraph.agentText({ graph: G, item: it, lang: langOf(), met: depMet, answered: it.answered,
      conflicts: conflictsOf(it.id).map(function (c) { return { id: c.a === it.id ? c.b : c.a, why: c.why }; }) });
  }
  function agentBlock(text) {
    const pre = h("pre", null, text), more = h("details", null, h("summary", null, tr.copyText), pre);
    const b = h("button", { type: "button", class: "copy", "data-copy": true }, tr.copyAgent);
    const said = function (words) { b.textContent = words; setTimeout(function () { b.textContent = tr.copyAgent; }, 4000); };
    // Without the clipboard (a hub on plain http): the old way, then by hand.
    const byHand = function () {
      const was = more.open, sel = getSelection(), range = document.createRange();
      more.open = true;
      range.selectNodeContents(pre); sel.removeAllRanges(); sel.addRange(range);
      let ok = false; try { ok = document.execCommand("copy"); } catch (e) { ok = false; }
      if (ok) { sel.removeAllRanges(); more.open = was; }
      said(ok ? tr.copied : tr.copyFailed);
    };
    b.addEventListener("click", function () {
      if (!navigator.clipboard) { byHand(); return; }
      navigator.clipboard.writeText(text).then(function () { said(tr.copied); }, byHand);
    });
    return h("div", { class: "agent" }, b, more);
  }

  // The rest of an item's card: its subgraph, dependencies and conflicts.
  function itemMore(it) {
    const out = [];
    if (it.sub != null) out.push(h("h4", null, tr.subgraph), subCard(it));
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
    return out;
  }

  // The card's block on the subgraph: its name, owner, progress, those waiting, the way there.
  function subCard(it) {
    const x = subOf(it);
    if (!x) return h("p", null, graphLink(it.sub, it.sub));
    if (!x.available) return h("p", { class: "muted" }, tr.subGone + " (" + x.graph + ")");
    const n = x.items || {};
    return h("div", { class: "subcard" },
      h("div", null, graphLink(x.graph, (x.key ? x.key + " · " : "") + (x.title || x.graph))),
      h("div", { class: "meta" }, [tr.subProgress(n.done || 0, n.total || 0), n.waiting ? tr.subWaiting(n.waiting) : "",
        x.owner ? tr.owner + " " + person(x.owner) : ""].filter(Boolean).join(" · ")),
      x.cycle ? h("p", { class: "muted" }, tr.subCycle) : null,
      h("div", null, graphLink(x.graph, tr.subOpen + " →")));
  }

  function notesList(mine) {
    if (!mine.length) return h("p", { class: "muted" }, tr.noNotes);
    return h("ol", { class: "journal" }, mine.map(function (e) {
      const head = [h("b", null, person(e.author)), " · ",
        h("span", { class: "kind k-" + e.kind }, own(tr.kind, e.kind) ? tr.kind[e.kind] : e.kind), " · ",
        h("span", { title: e.created_at }, clock(e.created_at))];
      if (e.via === "agent") head.push(" · " + tr.viaAgent);
      const item = e.item != null && own(byId, e.item) ? byId[e.item] : null;
      if (!item && e.item != null) head.push(" · " + tr.aboutItem(e.item));
      if (e.reply_to != null) head.push(" · " + tr.replyTo(e.reply_to));
      head.push(h("span", { class: "muted" }, " · #" + e.seq));
      const change = e.kind === "move" && e.move ? h("div", { class: "change" }, placeText(e.move.from) + " → " + placeText(e.move.to)) : null;
      const text = e.hidden ? tr.hiddenEntry : e.body;
      return h("li", { class: "entry" + (e.hidden ? " hidden" : ""), "data-seq": e.seq },
        h("div", { class: "head" }, head),
        item ? h("button", { class: "jump", "data-go": item.id, type: "button" }, icon("mark", 13), item.id + " · " + item.title) :
          e.item == null ? h("div", { class: "general" }, tr.wholeGraph) : null, change,
        text == null ? null : h("div", { class: "text" }, text));
    }));
  }

  // The newest move of the item that the snapshot does not show yet, in words.
  function moveText(it) {
    const to = placeText(it.move.entry.move.to);
    return it.move.pending ? tr.pending(to) : tr.notApplied(to);
  }

  // Stage is the last completed milestone, not the one in progress.
  function stageAfter(it, status) {
    if (status === "done") return LAST;
    if (status === "todo") return -1;
    if (status === "wait-me") return stageOfItem(it);
    const names = status === "review" ? ["review", "ревью"] : ["code", "код", "работа", "work"];
    const active = STAGES.findIndex(name => names.includes(name.trim().toLowerCase()));
    // Custom workflows need not have an equivalent milestone. Avoid guessing by position.
    if (active < 0) return Math.min(stageOfItem(it), Math.max(-1, LAST - 1));
    return active - 1;
  }
  function stageMeter(it) {
    if (!STAGES.length) return null;
    const count = it.status === "done" ? STAGES.length : stageOfItem(it) + 1;
    const label = stageProgress(it) + (count ? " — " + STAGES.slice(0, count).join(" · ") : "");
    return h("span", { class: "stageMeter state-" + it.status, role: "img", "aria-label": label, title: label },
      h("span", { class: "stageTrack" }, STAGES.map(function (_, i) {
        const active = i === count && (it.status === "doing" || it.status === "review");
        return h("i", { class: i < count ? "passed" : active ? "active" : null });
      })), h("span", null, count + " / " + STAGES.length));
  }

  // A move becomes a journal entry. Undo is possible only before the POST.
  const sending = new Map(), failures = new Map();
  const notices = h("div", { class: "notices", "aria-live": "polite" });
  mainBox.append(notices);
  function sayFailed(id, error) {
    const notice = h("div", { class: "toast bad", role: "alert" }, id + " · " + error,
      action("cancel", tr.close, () => notice.remove(), icon("cross")));
    notices.append(notice);
  }
  function requestMove(it, status, rev, note, draftId) {
    if (sending.has(it.id) || (it.move && it.move.pending)) return;
    const body = { kind: "move", item: it.id, base_rev: rev, status, stage: stageAfter(it, status) };
    if (note && note.trim()) body.body = note;
    const previous = failures.get(it.id);
    const key = previous && previous.text === JSON.stringify(body) ? previous.key : newKey();
    failures.delete(it.id);
    const undo = action("revert", tr.undo, function () {
      clearTimeout(timer);
      sending.delete(it.id);
      toast.remove();
      paintSelection();
    });
    const toast = h("div", { class: "toast" }, icon("check"), h("span", null, it.id + " → " + tr.status[status]), undo);
    notices.append(toast);
    const timer = setTimeout(send, 5500);
    sending.set(it.id, { body, send });
    paintSelection();
    function send() {
      clearTimeout(timer);
      sending.get(it.id).send = null;
      undo.remove();
      call("POST", api("/entries"), body, { "Idempotency-Key": key }).then(function (r) {
        if (r.status === 201) {
          if (draftId && draft(draftId) === note) draft(draftId, "");
          addEntry(r.data);
          finish();
          return;
        }
        if (r.status === 401) { signIn(); finish(); return; }
        const err = (r.data && r.data.error) || {};
        if (err.code === "rev_conflict" || err.code === "subgraph_status") {
          // the graph moved on, or the item got linked to a subgraph meanwhile: read it again
          wantRev = Math.max(wantRev, (err.details && err.details.rev) || 0);
          pullSnapshot();
          // a linked item cannot be moved again, which is what clears a kept error: say this one once
          if (err.code === "subgraph_status") finish(tr.subgraphStatus, true); else finish(tr.graphChanged);
          return;
        }
        finish(err.code === "invalid" && err.field === "item" ? tr.itemGone : tr.refused(err.message || ("HTTP " + r.status)));
      }, function () { finish(tr.offline); });
    }
    function finish(error, once) {
      sending.delete(it.id);
      toast.remove();
      if (error) {
        const said = once || view.sel !== it.id;
        if (!once) failures.set(it.id, { text: JSON.stringify(body), key, error, said });
        if (said) sayFailed(it.id, error);
      }
      queueRefresh();
    }
  }
  window.addEventListener("pagehide", function () {
    sending.forEach(function (move) { if (move.send) move.send(); });
  });

  function moveNote(trigger, it, status, rev) {
    const asks = status === "wait-me", title = asks ? tr.askNow : tr.transitions[status];
    const p = popup(trigger, title, "questionMenu");
    if (!p) return;
    const key = JSON.stringify(["move", status, it.id]), placeholder = asks ? tr.questionPh : tr.notePh;
    const ta = h("textarea", { rows: 3, "data-move": "note", placeholder, "aria-label": placeholder });
    ta.value = draft(key);
    const msg = h("span", { class: "bad", role: "status" });
    const cancel = action("", tr.cancel, () => dismissPicker(true));
    const submit = action("askNow", asks ? tr.askNow : tr.moveBtn, function () {
      dismissPicker(true);
      requestMove(it, status, rev, ta.value, key);
    });
    submit.dataset.move = "send";
    function check() {
      const n = new TextEncoder().encode(ta.value).length;
      msg.textContent = n > BODY_MAX ? tr.tooLong(n, BODY_MAX) : "";
      submit.disabled = n > BODY_MAX || (asks && !ta.value.trim());
    }
    ta.addEventListener("input", function () { draft(key, ta.value); check(); });
    ta.addEventListener("keydown", function (e) {
      if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); submit.click(); }
    });
    fill(p.menu, h("strong", null, title), ta, msg, h("div", { class: "questionActions" }, cancel, submit));
    check();
    p.place();
    ta.focus({ preventScroll: true });
  }
  // An item linked to a subgraph has no menu: its status and stage come from the subgraph.
  function linkedStatus(it) {
    // A move that failed before the item got linked cannot be retried: say why once and drop it.
    const failed = failures.get(it.id);
    if (failed) {
      failures.delete(it.id);
      if (!failed.said) sayFailed(it.id, failed.error);
    }
    return [h("div", { class: "inlineControls" },
      h("span", { class: "linkedStatus state-" + it.status }, stateIcon(it.status), h("span", null, tr.status[it.status] || it.status)),
      it.recorded === it.status ? stageMeter(it) : null), // the recorded stage is stale while the statuses differ
    h("p", { class: "muted" }, tr.subMoveOff)];
  }
  function mover(it) {
    if (SNAP) {
      return [h("div", { class: "inlineControls" },
        h("span", { class: "linkedStatus state-" + it.status }, stateIcon(it.status), h("span", null, tr.status[it.status] || it.status)),
        it.sub == null || it.recorded === it.status ? stageMeter(it) : null)];
    }
    if (it.sub != null) return linkedStatus(it);
    const rev = snap.rev, queued = sending.get(it.id);
    const pending = it.move && it.move.pending;
    const shown = queued ? queued.body : pending ? it.move.entry.move.to : it;
    const caption = tr.status[shown.status] || shown.status;
    const status = action("statusTrigger state-" + shown.status, tr.statusLabel + " · " + caption, function () {
      const order = [it.status, ...STATUSES.filter(k => k !== it.status)];
      const rows = order.map(k => ({
        value: k, state: k, label: k === it.status ? tr.status[k] :
          k === "doing" && it.status === "done" ? tr.reopen : tr.transitions[k]
      }));
      chooseMenu(status, tr.statusLabel, rows, it.status, function (next, withNote) {
        if (next === "wait-me" || withNote) moveNote(status, it, next, rev);
        else requestMove(it, next, rev);
      });
    }, stateIcon(shown.status), h("span", null, caption), icon("chevron", 14));
    status.dataset.move = "status";
    status.setAttribute("aria-haspopup", "dialog");
    status.setAttribute("aria-expanded", "false");
    status.disabled = !!queued || !!pending;
    const error = failures.get(it.id);
    return [h("div", { class: "inlineControls" }, status, stageMeter(shown)),
      queued ? h("div", { class: "muted", role: "status" }, tr.sending) : null,
      error ? h("div", { class: "bad", role: "status" }, error.error) : null];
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
    const latest = it.move ? rows.shift() : null;
    return [latest ? h("ol", { class: "history" }, latest) : null,
      rows.length ? h("details", { class: "recent", "data-item": it.id }, h("summary", null, tr.history + " · " + rows.length),
        h("ol", { class: "history" }, rows), mine.more ? h("p", { class: "muted" }, tr.olderHistory) : null) : null];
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
  let draftKey = null; // No persistent drafts without a verified account.
  const localDrafts = new Map();
  function draft(key, v) {
    // Keep unsent text even when the browser disallows session storage.
    if (v === undefined && localDrafts.has(key)) return localDrafts.get(key);
    if (v !== undefined) localDrafts.set(key, v);
    if (!draftKey) return "";
    try {
      if (v === undefined) return sessionStorage.getItem(draftKey + key) || "";
      if (v) sessionStorage.setItem(draftKey + key, v); else sessionStorage.removeItem(draftKey + key);
    } catch (e) { }
    return "";
  }
  // Notebook comments and answers share the API, but an answer is always tied to its question.
  function writer(id, inNotebook) {
    if (SNAP) return null;
    const key = JSON.stringify([inNotebook ? "comment" : "answer", id]);
    const ta = h("textarea", { rows: inNotebook ? 2 : 3, placeholder: inNotebook ? tr.writeNote : tr.answerPh,
      "aria-label": inNotebook ? tr.writeNote : tr.answerBtn });
    ta.value = draft(key);
    const answer = inNotebook ? null : h("button", { type: "button", class: "primary", "data-kind": "answer" }, tr.answerBtn);
    const comment = h("button", { type: "button", class: inNotebook ? "send" : null, "data-kind": "comment",
      "aria-label": tr.commentBtn, title: tr.commentBtn }, inNotebook ? icon("arrow", 17) : tr.commentBtn);
    const dest = inNotebook ? destination() : null;
    const msg = h("span", { class: "msg", role: "status" });
    const state = { busy: false, idem: null, kind: null };
    function check() {
      const n = new TextEncoder().encode(ta.value).length;
      if (n > BODY_MAX) { msg.classList.add("bad"); msg.textContent = tr.tooLong(n, BODY_MAX); }
      if (dest) dest.disabled = state.busy;
      for (const b of [answer, comment]) {
        if (b) b.disabled = state.busy || !ta.value.trim() || n > BODY_MAX;
      }
    }
    ta.addEventListener("input", function () {
      draft(key, ta.value);
      state.idem = null;
      msg.classList.remove("bad");
      msg.textContent = "";
      check();
    });
    ta.addEventListener("keydown", function (e) {
      if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); (answer || comment).click(); }
    });
    function send(kind) {
      const text = ta.value;
      state.busy = true;
      if (inNotebook) writerBusy = true;
      check();
      msg.classList.remove("bad");
      msg.textContent = tr.sending;
      if (state.kind !== kind) state.idem = null;
      state.kind = kind;
      state.idem = state.idem || newKey();
      const body = { kind, body: text };
      if (id) body.item = id;
      function settle() {
        state.busy = false;
        if (inNotebook) writerBusy = false;
        check();
        setTimeout(paintSelection, 0);
      }
      call("POST", api("/entries"), body, { "Idempotency-Key": state.idem }).then(function (r) {
        if (r.status === 201) {
          state.idem = null;
          if (ta.value === text) {
            ta.value = "";
            if (draft(key) === text) draft(key, "");
          }
          msg.textContent = "";
          if (inNotebook && view.notes && target === id) {
            if ((scope === "task" && id !== taskFilter) || (scope === "items" && !id) || (scope === "graph" && id)) scope = "all";
            feed.scrollTop = 0;
          }
          addEntry(r.data);
        } else if (r.status === 401) {
          signIn();
        } else {
          msg.classList.add("bad");
          const err = (r.data && r.data.error) || {};
          msg.textContent = err.code === "invalid" && err.field === "item" ? tr.itemGone : tr.refused(err.message || ("HTTP " + r.status));
        }
        settle();
      }, function () {
        msg.classList.add("bad");
        msg.textContent = tr.offline;
        settle();
      });
    }
    for (const b of [answer, comment]) {
      if (b) b.addEventListener("click", function () { send(b.dataset.kind); });
    }
    check();
    return h("div", { class: inNotebook ? "noteForm" : "write" }, ta,
      h("div", { class: inNotebook ? "sendRow" : "actions" }, dest, answer, comment), msg);
  }
  function newKey() {
    const b = new Uint8Array(16);
    crypto.getRandomValues(b);
    return Array.prototype.map.call(b, function (x) { return (x < 16 ? "0" : "") + x.toString(16); }).join("");
  }

  // ---- the graph (layout ported from plugin/page/taskgraph.html) ----

  const box = $("graph");
  let natural = { w: 1, h: 1, fitW: 1, fitH: 1 }, vb = { x: 0, y: 0, w: 1, h: 1 };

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

  let cards, details, font;
  window.addEventListener("fm-view", function () {
    if (!G) return;
    const prefs = document.documentElement.dataset;
    if (cards !== prefs.cards || details !== prefs.fill) {
      view.moved = false;
      renderGraph(view.dir);
      highlight(view.sel);
    } else if (font !== prefs.gfont) {
      renderGraph(view.dir);
      highlight(view.sel);
    }
  });
  // The phone layout has its own type sizes.
  matchMedia("(max-width: 740px)").addEventListener("change", function () {
    if (!G) return;
    renderGraph(view.dir);
    highlight(view.sel);
  });

  // The items nothing is linked to, in a compact grid under the graph instead of one long first
  // layer. The finished ones are folded into a line. Returns the block and grows `natural`.
  const LONE = { left: 16, gap: 10, pad: 14, head: 38, fold: 30 };
  function loneBlock(TB) {
    if (!lone.length) return null;
    const C = LONE, size = window.fmCard(cards, "lone", false), large = window.fmCard("l", "lone", false);
    const done = lone.filter(function (it) { return it.state === "done"; });
    // choosing a folded item shows it; the fold then stays open
    if (done.some(function (it) { return it.id === view.sel; })) view.loneDone = true;
    const shown = view.loneDone ? lone : lone.filter(function (it) { return it.state !== "done"; });
    const wide = Math.floor((natural.w - 2 * C.pad) / (size.width + C.gap));
    const n = Math.max(1, Math.min(TB ? 2 : 5, Math.max(wide, TB ? 2 : 3), Math.max(shown.length, 2)));
    const rows = Math.ceil(shown.length / n);
    const place = function (card, above) {
      const grid = rows ? rows * (card.height + C.gap) - C.gap : 0;
      return { y: above + (above ? 14 : 16), w: 2 * C.pad + n * card.width + (n - 1) * C.gap,
        h: C.head + grid + (done.length ? C.fold + (rows ? 4 : 0) : C.pad) };
    };
    const at = place(size, natural.h), most = place(large, natural.fitH);
    natural = { w: Math.max(natural.w, at.w + 2 * C.left), h: at.y + at.h + 16,
      fitW: Math.max(natural.fitW, most.w + 2 * C.left), fitH: most.y + most.h + 16 };
    const block = s("g", { class: "loneblock" },
      s("rect", { class: "lonebox", x: C.left, y: at.y, width: at.w, height: at.h, rx: 12 }),
      s("text", { class: "lonetitle", x: C.left + C.pad, y: at.y + 24 }, tr.lone),
      s("text", { class: "nmeta", x: C.left + at.w - C.pad, y: at.y + 24, "text-anchor": "end" }, done.length + " / " + lone.length));
    shown.forEach(function (it, i) {
      const x = C.left + C.pad + (i % n) * (size.width + C.gap), y = at.y + C.head + Math.floor(i / n) * (size.height + C.gap);
      block.append(s("g", { class: "node st-" + it.state + " lone", "data-id": it.id, role: "button", tabindex: 0, transform: "translate(" + x + "," + y + ")" },
        s("title", { class: "ntip" }),
        s("rect", { class: "box", width: size.width, height: size.height, rx: 8 }), s("rect", { class: "tint", width: size.width, height: size.height, rx: 8 }),
        s("text", { class: "nid", x: 12, y: size.top }, it.id, it.sub != null ? s("tspan", { class: "submark", dx: 5 }, subMark(it)) : null),
        details === "brief" ? null : s("text", { class: "nmeta nstate", x: size.width - 12, y: size.top, "text-anchor": "end" }),
        size.lines(it.title, null, size.height).map(function (line) { return s("text", { class: line.cls, x: 12, y: line.y }, line.text); })));
    });
    if (done.length) {
      block.append(s("g", { class: "fold", role: "button", tabindex: 0, "aria-expanded": String(view.loneDone),
        transform: "translate(" + (C.left + C.pad) + "," + (at.y + at.h - C.fold) + ")" },
        s("rect", { width: 150, height: C.fold - 6, rx: 6 }), s("text", { x: 6, y: 16 }, (view.loneDone ? "▾ " : "▸ ") + tr.foldDone(done.length))));
    }
    return block;
  }
  function toggleLone() {
    view.loneDone = !view.loneDone;
    if (!view.loneDone && lone.some(function (it) { return it.id === view.sel && it.state === "done"; })) clearSelection();
    renderGraph(view.dir);
    highlight(view.sel);
    const fold = box.querySelector(".fold"); if (fold) fold.focus({ preventScroll: true });
  }

  function renderGraph(dir) {
    cards = document.documentElement.dataset.cards;
    details = document.documentElement.dataset.fill;
    font = document.documentElement.dataset.gfont;
    const brief = details === "brief";
    $("graphwrap").classList.toggle("empty", !G.items.length);
    if (!G.items.length) {
      natural = { w: 1, h: 1, fitW: 1, fitH: 1 };
      fill(box, h("div", { class: "empty" }, tr.empty));
      return;
    }
    const TB = dir === "tb";
    // Layout runs in flow coordinates: u along the arrows, v across them; xy() turns them into screen x,y.
    const size = window.fmCard(cards, details, TB), top = size.top;
    const FL = TB ? size.height : size.width, CR = TB ? size.width : size.height;
    const NG = TB ? 22 : 24, LS = 12, PORT = 16;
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
    const sizeOf = function (x, min = CR) {
      if (x.lane) return LS;
      const n = Math.max((up[x.id] || []).length, (dn[x.id] || []).length);
      return Math.max(min, (n - 1) * PORT + 24);
    };
    const spanOf = function (layer, min) {
      return layer.reduce((acc, x) => acc + sizeOf(x, min), 0) + NG * Math.max(0, layer.length - 1);
    };
    const widest = min => Math.max.apply(null, L.map(layer => spanOf(layer, min)).concat(0)); // no layers when nothing is linked
    const maxSpan = widest(CR);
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
    if (L.length) L[0].sort(function (a, b) { return (gi(a.it) - gi(b.it)) || (a.it.idx - b.it.idx); });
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
    const svgU = L.length ? U[L.length - 1] + FL + POST : 0, svgV = L.length ? maxSpan + 2 * PV : 0;
    // Fit against the same card size for all three choices. Otherwise smaller cards
    // are zoomed back up and their text can even look larger than on a large card.
    const large = window.fmCard("l", details, TB);
    const fitU = svgU + L.length * ((TB ? large.height : large.width) - FL);
    const fitV = L.length ? widest(TB ? large.width : large.height) + 2 * PV : 0;
    natural = TB ? { w: svgV, h: svgU, fitW: fitV, fitH: fitU } : { w: svgU, h: svgV, fitW: fitU, fitH: fitV };
    const unlinked = loneBlock(TB); // below the layers; makes `natural` larger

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
    // Active conflicts remain visible. Selecting a past conflict reveals its line when both items are in the layers.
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
      if (!pos[it.id]) return; // in the "not linked" block
      const p = pos[it.id], w = TB ? p.cr : FL, ht = TB ? FL : p.cr, cf = conflictsOf(it.id).length;
      const g = s("g", { class: "node st-" + it.state, "data-id": it.id, role: "button", tabindex: 0, transform: "translate(" + xy(p.u, p.v) + ")" },
        s("title", { class: "ntip" }),
        s("rect", { class: "box", width: w, height: ht, rx: 8 }), s("rect", { class: "tint", width: w, height: ht, rx: 8 }),
        s("text", { class: "nid", x: 12, y: top }, it.id, cf ? s("tspan", { class: "cfmark", dx: 5 }, "⚠" + (cf > 1 ? cf : "")) : null,
          it.sub != null ? s("tspan", { class: "submark", dx: 5 }, subMark(it)) : null));
      for (const line of size.lines(it.title, it.summary, ht)) {
        g.append(s("text", { class: line.cls, x: 12, y: line.y }, line.text));
      }
      svg.append(g);
      if (brief) return;
      g.append(s("text", { class: "nmeta", x: w - 12, y: top, "text-anchor": "end" }, [it.group, it.session].filter(Boolean).join(" · ")));
      const step = window.fmStageStep(w, STAGES.length, details === "full");
      STAGES.forEach(function (x, i) {
        // the recorded stage is stale while a linked item's live status differs from the recorded one
        const stale = it.recorded !== it.status;
        const on = it.status === "done" || (!stale && i <= it.stage);
        const active = !stale && i === it.stage + 1 && (it.status === "doing" || it.status === "review");
        g.append(s("rect", { class: "sd" + (on ? " on" : active ? " active" : ""), x: 12 + i * step, y: ht - 16, width: step * .78, height: 4, rx: 2 }, s("title", null, x)));
      });
      g.append(s("text", { class: "nmeta nstate", x: w - 12, y: ht - 11, "text-anchor": "end" }));
    });
    if (unlinked) svg.append(unlinked);
    fill(box, svg);
    paintNodeStates();
    if (view.moved) applyVB(); else fit();
  }

  // The state label of each node: it changes with entries (answered) without a new layout.
  function paintNodeStates() {
    const widthOf = window.fmLabelWidth(cards);
    box.querySelectorAll(".node").forEach(function (n) {
      if (!own(byId, n.dataset.id)) return;
      const it = byId[n.dataset.id];
      n.classList.toggle("answered", !!it.answered);
      const pending = !!it.move && it.move.pending;
      n.classList.toggle("pending", pending);
      const label = n.querySelector(".nstate"), age = statusAge(it);
      if (label) {
        const mark = pending ? "⇢ " : "", texts = [mark + stateLabel(it)];
        if (details === "full" && age) {
          if (it.state === "wait-me") texts.unshift(mark + tr.waits + age);
          texts.unshift(mark + stateLabel(it) + age);
        }
        // The longest text that fits; the tooltip has the state and the time in full.
        const room = stateRoom(n);
        while (texts.length > 1 && widthOf(texts[0]) > room) texts.shift();
        if (label.textContent !== texts[0]) label.textContent = texts[0];
      }
      n.querySelector(".ntip").textContent = [it.id + " · " + it.title + " — " + stateLabel(it) + age, subLabel(it), lagNote(it)].filter(Boolean).join(" · ");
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
    // Keep cards readable and start at the beginning of oversized graphs.
    const k = Math.max(0.6, Math.min(bw / natural.fitW, Math.max(1, bh - 56) / natural.fitH, 1.65));
    vb = { w: bw / k, h: bh / k, x: 0, y: 0 };
    vb.x = natural.w > vb.w ? -8 : (natural.w - vb.w) / 2;
    // Leave space below a short graph for the mobile card, even while the card is closed.
    vb.y = natural.h > vb.h - 56 / k ? -8 : (natural.h - vb.h + 56 / k) * (bw <= 740 ? 0.15 : 0.5);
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
    if (byId[id].state === "done" && !view.loneDone && lone.indexOf(byId[id]) >= 0) renderGraph(view.dir); // it is folded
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
    if (e.target.closest(".fold")) { toggleLone(); return; }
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
  function changeLanguage(lang) {
    if (view.lang === lang) return;
    view.lang = lang;
    dismissPicker();
    if (G) render(); else { applyStatic(); paintHeader(); }
  }

  // ---- data ----

  // call returns {status, data}; a network failure rejects.
  function call(method, path, body, headers) {
    const opt = { method: method, credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" } };
    Object.keys(headers || {}).forEach(function (k) { opt.headers[k] = headers[k]; });
    if (body !== undefined) { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
    if (body && body.kind === "move") opt.keepalive = true;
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
    location.assign(ROOT + "/signin?next=" + encodeURIComponent(location.pathname.slice(ROOT.length) + location.hash));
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

  let hiddenRecords = 0;
  function addEntry(e) {
    if (!e || typeof e.seq !== "number" || entries.has(e.seq)) return;
    entries.set(e.seq, e);
    if (e.kind === "hide") hiddenRecords++;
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
          if (hasSubs()) pullSubgraphs(); // the links may be new
        } else if (r.status !== 304) { failed(r); return; }
        if (snap && snap.rev < wantRev) pullSnapshot();
      }, function () { later(null); });
    };
    attempt();
  }

  // The summaries of the subgraphs: after a snapshot that links to any, and on the stream's
  // subgraph event. One GET at a time; a call while one is out reads again after it, since
  // the answer on its way may be older than the change.
  let subPulling = false, subAgain = false;
  function hasSubs() { return !!G && G.items.some(function (it) { return it.sub != null; }); }
  function pullSubgraphs() {
    if (gone) return;
    if (subPulling) { subAgain = true; return; }
    subPulling = true; subAgain = false;
    let delay = 3000;
    const later = function (r) { setTimeout(attempt, pause(r, delay)); delay = Math.min(delay * 2, 60000); };
    const attempt = function () {
      if (gone) { subPulling = false; return; }
      call("GET", api("/subgraphs")).then(function (r) {
        if (retryable(r)) { later(r); return; }
        subPulling = false;
        if (r.status === 200 && r.data && Array.isArray(r.data.subgraphs)) {
          subs = dict();
          r.data.subgraphs.forEach(function (x) { if (x && typeof x.item === "string") subs[x.item] = x; });
          render();
        } else if (r.status === 401 || r.status === 404) { failed(r); return; }
        if (subAgain) pullSubgraphs();
      }, function () { later(null); });
    };
    attempt();
  }
  // The parents, for the header: when the page opens and when it reconnects.
  function pullParents() {
    if (gone) return;
    call("GET", api("/parents")).then(function (r) {
      if (r.status === 200 && r.data && Array.isArray(r.data.parents)) { parents = r.data.parents; paintParents(); }
    }, function () { });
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
    es.addEventListener("graph", function (e) { meta = JSON.parse(e.data); paintHeader(); queueRefresh(); });
    es.addEventListener("snapshot", function (e) {
      const d = JSON.parse(e.data);
      if (snap && d.rev === snap.rev) { snap.wait_since = d.wait_since; queueRefresh(); return; }
      wantRev = Math.max(wantRev, d.rev);
      pullSnapshot();
    });
    es.addEventListener("entry", function (e) { addEntry(JSON.parse(e.data)); });
    es.addEventListener("subgraph", function () { if (hasSubs()) pullSubgraphs(); });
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
      if (hasSubs()) pullSubgraphs();
      pullParents();
      call("GET", api()).then(function (r) {
        if (r.status === 200) { meta = r.data; paintHeader(); queueRefresh(); } else if (r.status === 401 || r.status === 404) { failed(r); return; }
        setTimeout(connect, pause(null, retry));
        retry = Math.min(retry * 2, 60000);
      }, function () { setTimeout(connect, pause(null, retry)); retry = Math.min(retry * 2, 60000); });
    });
  }

  // The banner of a snapshot page: what this is, as of when, and what the team hub adds.
  function paintSnapshotBanner(title) {
    const box = $("snapshot");
    if (!SNAP || !box) return;
    const t = new Date(SNAP.taken), pad = function (n) { return (n < 10 ? "0" : "") + n; };
    const when = t.getFullYear() + "-" + pad(t.getMonth() + 1) + "-" + pad(t.getDate()) + " " +
      pad(t.getHours()) + ":" + pad(t.getMinutes());
    fill(box, [tr.snapshotOf(title, when), " ", link(README, tr.whatIs), " · ", link(INSTALL, tr.howTo)]);
    box.hidden = false;
  }

  // ---- start ----

  applyStatic();
  setTab(view.tab);
  setDir(view.dir);
  paintHeader();
  setInterval(function () {
    paintHeader();
    if (details === "full") paintNodeStates();
  }, 30000);
  if (!graphId) { showError(tr.gone); return; }
  if (SNAP) {
    // Everything is in the file: the metadata, the snapshot, the entries, the subgraphs.
    const brand = document.querySelector(".brandLink");
    if (brand) { brand.href = README; brand.removeAttribute("data-tt"); brand.title = tr.whatIs; }
    if ($("share")) $("share").remove();
    call("GET", ROOT + "/api/v1/me").then(function (r) {
      if (r.status === 200 && r.data) window.setupProfile(r.data, changeLanguage, { snapshot: true });
      call("GET", api()).then(function (g) { if (g.status === 200) { meta = g.data; paintHeader(); } });
      pullSnapshot();
      pullEntries();
    });
    return;
  }
  // A restored page may have been opened by the previous signed-in person.
  window.addEventListener("pageshow", function (e) { if (e.persisted) location.reload(); });
  call("GET", ROOT + "/api/v1/me").then(function (r) {
    if (r.status === 401) { signIn(); return; }
    if (r.status === 200 && r.data && r.data.id) {
      isAdmin = r.data.role === "admin";
      myId = r.data.id;
      draftKey = "fm-draft-" + JSON.stringify([r.data.id, graphId]) + ":";
      window.setupProfile(r.data, changeLanguage);
    }
    if (window.fmShare) {
      window.fmShare.attach({
        graphId: graphId, root: ROOT, pageURL: location.href.split("#")[0],
        lang: function () { return view.lang; },
        head: function () {
          const T = (G && G.task) || {};
          return { title: T.title || "", key: T.key || graphId, done: counts.done || 0, total: G ? G.items.length : 0, lang: view.lang };
        },
        svg: function () { return $("graph").querySelector("svg.diagram"); },
        showGraph: function () {
          if (view.tab === "graph") return null;
          const was = view.tab;
          setTab("graph");
          return function () { setTab(was); };
        },
        hasSubs: hasSubs
      });
    }
    try { sessionStorage.removeItem("fm-signin"); } catch (e) { }
    pullSnapshot();
    pullParents();
    connect();
  }, function () { pullSnapshot(); pullParents(); connect(); });
})();
