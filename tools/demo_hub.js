// The live demo of the hub: answers the hub pages' API calls in the browser, from the sample
// data in hub-data.js (tools/demo_hub.py). It runs before the pages' own scripts: it tells them
// where they live (data-root), and replaces fetch and EventSource for the hub's API. What a
// visitor changes stays in this browser tab (sessionStorage); "Start over" drops it.
//
// It follows docs/hub/protocol.md for what the pages read. Where the hub would wait for the
// owner's fm, the demo plays it: a few seconds after a move or an answer, the owner's fm takes
// it, the snapshot gets a new revision and the item's history a line.
(function () {
  "use strict";
  var DATA = window.FM_HUB_DEMO;
  var KEY = "fm-hub-demo-v1";
  var FM_DELAY = 4000; // how long the owner's fm takes to sync in the demo
  // the folder of this script is the hub's root: .../hub/demo_hub.js
  var ROOT = new URL(document.currentScript.src).pathname.replace(/\/[^/]*$/, "");
  document.documentElement.dataset.root = ROOT;
  var API = ROOT + "/api/v1/";
  var realFetch = window.fetch.bind(window);

  // ---- state: the sample data with real times, then what this tab changed ----

  function iso(ms) { return new Date(ms).toISOString(); }
  function fresh() {
    var now = Date.now(), min = 60000;
    var graphs = DATA.graphs.map(function (g) {
      var c = JSON.parse(JSON.stringify(g));
      c.created_at = iso(now - g.created_ago * min);
      c.updated_at = iso(now - g.updated_ago * min);
      c.owner_synced_at = iso(now - Math.min(g.updated_ago, 2) * min);
      c.entries.forEach(function (e) {
        e.created_at = iso(now - e.ago * min); delete e.ago;
        e.author = DATA.users[e.author]; e.reply_to = null; e.hidden = false; e.move = null;
      });
      Object.keys(c.history).forEach(function (id) {
        c.history[id].forEach(function (h) { h.at = iso(now - h.ago * min); delete h.ago; h.by = DATA.users[h.by]; });
      });
      c.moves = {};
      return c;
    });
    return { graphs: graphs };
  }
  var state = null;
  try { state = JSON.parse(sessionStorage.getItem(KEY)); } catch (e) { }
  if (!state || !Array.isArray(state.graphs)) state = fresh();
  function save() { try { sessionStorage.setItem(KEY, JSON.stringify(state)); } catch (e) { } }
  save();

  var me = DATA.users[DATA.me];
  function graph(id) { return state.graphs.filter(function (g) { return g.id === id; })[0] || null; }
  function owner(g) { return DATA.users[g.owner]; }
  function metadata(g) {
    var m = {
      id: g.id, url: location.origin + ROOT + "/g/" + g.id, owner: owner(g), created_at: g.created_at,
      rev: g.rev, updated_at: g.updated_at, owner_synced_at: g.owner_synced_at,
      last_seq: g.entries.length ? g.entries[g.entries.length - 1].seq : 0
    };
    if (g.archived) m.archived = true;
    return m;
  }
  function counts(items) {
    var c = { total: items.length, done: 0, waiting: 0 };
    items.forEach(function (it) {
      if (it.status === "done") c.done++;
      if (it.status === "wait-me") c.waiting++;
    });
    return c;
  }
  function textOf(s) { return s == null ? "" : String(s); }

  // ---- the list of graphs (GET /api/v1/graphs?preview=1) ----

  function preview(g) {
    var items = g.snapshot.items, n = Math.min(items.length, 18), index = {};
    var p = { notes: g.entries.filter(function (e) { return e.kind !== "hide"; }).length,
      statuses: [], edges: [], conflicts: [], partial: n < items.length };
    items.slice(0, n).forEach(function (it, i) { index[it.id] = i; p.statuses.push(it.status); });
    items.slice(0, n).forEach(function (it, i) {
      (it.deps || []).forEach(function (d) {
        var j = index[d.id];
        if (j !== undefined && j !== i && p.edges.length < 36) p.edges.push([j, i]);
      });
    });
    waveEdges(items.slice(0, n), g.snapshot.groups || [], p.edges).forEach(function (e) { if (p.edges.length < 36) p.edges.push(e); });
    (g.snapshot.conflicts || []).forEach(function (c) {
      var a = index[c.a], b = index[c.b];
      if (a !== undefined && b !== undefined && a !== b && items[a].status !== "done" &&
          items[b].status !== "done" && p.conflicts.length < 36) p.conflicts.push([a, b]);
    });
    return p;
  }
  // As waveEdges in hub/internal/graphs/rules.go: from the ends of a wave to the starts of the next.
  function waveEdges(items, groups, deps) {
    var inside = deps.filter(function (e) { return items[e[0]].group === items[e[1]].group; });
    var depth = items.map(function () { return 0; }), out = [];
    items.forEach(function () { inside.forEach(function (e) { depth[e[1]] = Math.max(depth[e[1]], depth[e[0]] + 1); }); });
    var framed = {}; groups.forEach(function (g) { if (g.frame) framed[g.id] = true; });
    var pick = function (id, side) { // side 0: nothing in the group comes after the item; 1: before it
      var all = items.map(function (it, i) { return i; }).filter(function (i) { return framed[id] && items[i].group === id; });
      var some = all.filter(function (i) { return !inside.some(function (e) { return e[side] === i; }); });
      return some.length ? some : all;
    };
    groups.forEach(function (g) {
      var first = pick(g.id, 1);
      (g.after || []).forEach(function (before) {
        var last = pick(before, 0); if (before === g.id || !first.length || !last.length) return;
        var deepest = last.reduce(function (a, b) { return depth[b] > depth[a] ? b : a; });
        last.forEach(function (i) { if (i !== deepest) out.push([i, first[0]]); });
        first.forEach(function (i) { out.push([deepest, i]); });
      });
    });
    return out;
  }
  function list(q) {
    var archived = q.get("archived") === "1", hideDone = q.get("show_completed") === "0";
    var pool = state.graphs.filter(function (g) {
      if (!!g.archived !== archived) return false;
      var c = counts(g.snapshot.items);
      return !(hideDone && c.total && c.done === c.total);
    }).sort(function (a, b) { return a.updated_at < b.updated_at ? 1 : a.updated_at > b.updated_at ? -1 : 0; });
    var mine = function (g) { return g.owner === DATA.me; };
    var waiting = function (g) { return counts(g.snapshot.items).waiting > 0; };
    var totals = { all: pool.length, mine: pool.filter(mine).length, waiting: pool.filter(waiting).length };
    var scope = q.get("scope") || "all";
    if (scope === "mine") pool = pool.filter(mine);
    if (scope === "waiting") pool = pool.filter(waiting);
    var text = (q.get("q") || "").trim().toLowerCase();
    if (text) {
      pool = pool.filter(function (g) {
        var o = owner(g), t = g.snapshot.task || {};
        return [t.key, t.title, o.login, o.name].some(function (s) { return textOf(s).toLowerCase().indexOf(text) >= 0; });
      });
    }
    var limit = Math.min(Math.max(parseInt(q.get("limit"), 10) || 24, 1), 60);
    var offset = Math.max(parseInt(q.get("offset"), 10) || 0, 0);
    var page = pool.slice(offset, offset + limit).map(function (g) {
      var t = g.snapshot.task || {}, m = metadata(g);
      m.key = t.key || null; m.title = t.title || null; m.mine = mine(g);
      m.items = counts(g.snapshot.items); m.preview = preview(g);
      return m;
    });
    return { graphs: page, counts: totals, more: offset + limit < pool.length };
  }

  // ---- subgraphs and parents ----

  function subStatus(items) {
    var c = counts(items), review = 0, started = false;
    items.forEach(function (it) {
      if (it.status === "review") review++;
      if (it.status !== "todo" || (typeof it.stage === "number" && it.stage >= 0)) started = true;
    });
    c.status = !c.total ? "todo" : c.done === c.total ? "done" : c.done + review === c.total ? "review" : started ? "doing" : "todo";
    return c;
  }
  function subgraphs(g) {
    return g.snapshot.items.filter(function (it) { return it.sub; }).map(function (it) {
      var s = graph(it.sub);
      if (!s) return { item: it.id, graph: it.sub, available: false, cycle: false };
      var t = s.snapshot.task || {}, st = subStatus(s.snapshot.items);
      return { item: it.id, graph: s.id, available: true, cycle: false, title: t.title || null, key: t.key || null,
        owner: owner(s), url: metadata(s).url, rev: s.rev, updated_at: s.updated_at,
        items: { total: st.total, done: st.done, waiting: st.waiting }, status: st.status };
    });
  }
  function parents(g) {
    var out = [];
    state.graphs.forEach(function (p) {
      p.snapshot.items.forEach(function (it) {
        if (it.sub === g.id) out.push({ graph: p.id, item: it.id, title: (p.snapshot.task || {}).title || null,
          item_title: it.title || "", url: metadata(p).url });
      });
    });
    return out;
  }

  // ---- streams: a stand-in for EventSource on the hub's /stream ----

  var streams = [];
  function FakeStream(url) {
    var self = this, m = /\/graphs\/([a-z0-9]+)\/stream\?since=(\d+)/.exec(url);
    this.url = url; this.readyState = 0; this.listeners = {};
    this.graphId = m ? m[1] : null;
    var since = m ? +m[2] : 0;
    setTimeout(function () {
      var g = graph(self.graphId);
      if (self.readyState === 2) return;
      if (!g) { self.readyState = 2; self.emit("error", null); return; }
      self.readyState = 1;
      streams.push(self);
      self.emit("open", null);
      self.emit("graph", metadata(g));
      self.emit("snapshot", { rev: g.rev, updated_at: g.updated_at, wait_since: g.wait_since });
      g.entries.forEach(function (e) { if (e.seq > since) self.emit("entry", e, e.seq); });
    }, 0);
  }
  FakeStream.CONNECTING = 0; FakeStream.OPEN = 1; FakeStream.CLOSED = 2;
  FakeStream.prototype.addEventListener = function (name, fn) { (this.listeners[name] = this.listeners[name] || []).push(fn); };
  FakeStream.prototype.removeEventListener = function (name, fn) {
    this.listeners[name] = (this.listeners[name] || []).filter(function (f) { return f !== fn; });
  };
  FakeStream.prototype.close = function () {
    this.readyState = 2;
    var self = this;
    streams = streams.filter(function (s) { return s !== self; });
  };
  FakeStream.prototype.emit = function (name, data, id) {
    var ev = { type: name, data: data == null ? "" : JSON.stringify(data), lastEventId: id ? String(id) : "" };
    (this.listeners[name] || []).forEach(function (fn) { fn(ev); });
  };
  function broadcast(id, name, data, eventId) {
    streams.forEach(function (s) { if (s.graphId === id) s.emit(name, data, eventId); });
  }
  var RealEventSource = window.EventSource;
  window.EventSource = function (url, opts) {
    var u = new URL(url, location.href);
    if (u.origin === location.origin && u.pathname.indexOf(API) === 0) return new FakeStream(u.pathname + u.search);
    return new RealEventSource(url, opts);
  };
  window.EventSource.CONNECTING = 0; window.EventSource.OPEN = 1; window.EventSource.CLOSED = 2;

  // ---- writes ----

  function item(g, id) { return g.snapshot.items.filter(function (it) { return it.id === id; })[0] || null; }
  function addEntry(g, e) {
    e.seq = g.entries.length ? g.entries[g.entries.length - 1].seq + 1 : 1;
    e.created_at = iso(Date.now());
    e.hidden = false;
    if (!("reply_to" in e)) e.reply_to = null;
    if (!("move" in e)) e.move = null;
    g.entries.push(e);
    save();
    broadcast(g.id, "entry", e, e.seq);
    return e;
  }
  function now(it) { return { status: it.status, stage: typeof it.stage === "number" ? it.stage : -1 }; }
  function same(a, b) { return a.status === b.status && a.stage === b.stage; }
  // The owner's fm takes a change: a new revision, a line in the item's history. It takes a
  // change only while the item is as it was when the change was asked for (fm reads the
  // journal in order), and a move only while it is the item's newest and still open
  // (protocol, "What the owner's fm does"); any other change ends an open move.
  function ownerTakes(id, itemId, to, moveSeq, by, seen) {
    setTimeout(function () {
      var g = graph(id), it = g && item(g, itemId);
      if (!it) return;
      var from = now(it), open = g.moves[itemId];
      if (!same(from, seen)) return;
      if (moveSeq != null && (!open || !open.open || open.seq !== moveSeq)) return;
      if (same(from, to)) return;
      it.status = to.status;
      it.stage = to.stage;
      if (to.status === "wait-me") {
        // fm puts a fixed line in the local graph; the question itself stays in the journal
        it.wait = (g.snapshot.lang === "ru" ? "вопрос от @" + by.login + " на хабе, см. fm show " : "question from @" +
          by.login + " on the hub, see fm show ") + itemId;
        g.wait_since[itemId] = g.entries.length ? g.entries[g.entries.length - 1].seq : 0;
      }
      else { delete g.wait_since[itemId]; if (from.status === "wait-me") delete it.wait; }
      g.rev++;
      g.updated_at = g.owner_synced_at = iso(Date.now());
      (g.history[itemId] = g.history[itemId] || []).unshift({ rev: g.rev, at: g.updated_at, from: from, to: to,
        by: by, move_seq: moveSeq });
      if (open && open.open) {
        if (open.seq === moveSeq) open.taken_rev = g.rev;
        open.open = false;
      }
      save();
      broadcast(g.id, "graph", metadata(g));
      broadcast(g.id, "snapshot", { rev: g.rev, updated_at: g.updated_at, wait_since: g.wait_since });
      parents(g).forEach(function (p) { broadcast(p.graph, "subgraph", {}); });
    }, FM_DELAY);
  }
  function postEntry(g, body) {
    var bad = function (field) { return [400, { error: { code: "invalid", message: "invalid " + field, field: field } }]; };
    if (["answer", "comment", "move"].indexOf(body.kind) < 0) return [403, { error: { code: "forbidden", message: "only answers, comments and moves from the web" } }];
    var it = body.item == null ? null : item(g, body.item);
    if (body.item != null && !it) return bad("item");
    if (body.kind !== "move") {
      if (!textOf(body.body).trim()) return bad("body");
      var e = addEntry(g, { item: it ? it.id : null, kind: body.kind, body: body.body, author: me, via: "web",
        reply_to: body.reply_to == null ? null : body.reply_to });
      if (body.kind === "answer" && it && it.status === "wait-me" && e.seq > (g.wait_since[it.id] || 0)) {
        ownerTakes(g.id, it.id, { status: "doing", stage: now(it).stage }, null, owner(g), now(it));
      }
      return [201, e];
    }
    if (!it) return bad("item");
    if (body.base_rev !== g.rev) return [409, { error: { code: "rev_conflict", message: "the graph changed", details: { rev: g.rev } } }];
    if (it.sub) return [409, { error: { code: "subgraph_status", message: "the item follows its subgraph", field: "item" } }];
    var from = now(it);
    // absent and null are "not set" (protocol, Conventions); "" is a wrong value
    var to = { status: body.status == null ? from.status : body.status, stage: body.stage == null ? from.stage : body.stage };
    if (["todo", "doing", "wait-me", "review", "done"].indexOf(to.status) < 0) return bad("status");
    if (typeof to.stage !== "number" || to.stage !== Math.floor(to.stage) || to.stage < -1 || to.stage >= g.snapshot.stages.length) return bad("stage");
    if (same(from, to)) return bad("status");
    if (to.status === "wait-me" && !textOf(body.body).trim()) return bad("body");
    var m = addEntry(g, { item: it.id, kind: "move", body: textOf(body.body).trim() ? body.body : null, author: me, via: "web",
      move: { from: from, to: to, rev: g.rev } });
    g.moves[it.id] = { seq: m.seq, open: true, taken_rev: null };
    save();
    ownerTakes(g.id, it.id, to, m.seq, me, from);
    return [201, m];
  }

  // ---- fetch ----

  function answer(status, body, headers) {
    var h = new Headers(headers || {});
    if (body !== null) h.set("Content-Type", "application/json");
    return Promise.resolve(new Response(body === null ? null : JSON.stringify(body), { status: status, headers: h }));
  }
  function route(method, u, body, init) {
    var rest = u.pathname.slice(API.length), q = u.searchParams, m;
    if (method === "GET" && rest === "me") return answer(200, { id: me.id, login: me.login, name: me.name, role: "member" });
    if (method === "GET" && rest === "graphs") return answer(200, list(q));
    if (!(m = /^graphs\/([a-z0-9]{1,64})(\/.*)?$/.exec(rest))) return answer(404, { error: { code: "not_found", message: "not in the demo" } });
    var g = graph(m[1]), sub = m[2] || "";
    if (!g) return answer(404, { error: { code: "not_found", message: "no such graph" } });
    if (method === "GET" && sub === "") return answer(200, metadata(g));
    if (method === "GET" && sub === "/snapshot") {
      var tag = '"' + g.rev + '"', inm = new Headers((init && init.headers) || {}).get("If-None-Match");
      if (inm === tag) return answer(304, null, { ETag: tag });
      return answer(200, { rev: g.rev, updated_at: g.updated_at, wait_since: g.wait_since, moves: g.moves, snapshot: g.snapshot }, { ETag: tag });
    }
    if (method === "GET" && sub === "/export") {
      // Every change of every item, oldest first, with the item's id (the history keeps them newest first).
      var changes = [];
      Object.keys(g.history).forEach(function (id) {
        g.history[id].forEach(function (h) { var c = JSON.parse(JSON.stringify(h)); c.item = id; changes.push(c); });
      });
      changes.sort(function (a, b) { return a.rev - b.rev || (a.at < b.at ? -1 : a.at > b.at ? 1 : 0); });
      return answer(200, { format: "flagman-hub-export", version: 1, graph: metadata(g),
        snapshot: { rev: g.rev, updated_at: g.updated_at, wait_since: g.wait_since, moves: g.moves, snapshot: g.snapshot },
        entries: g.entries, item_changes: changes });
    }
    if (method === "GET" && sub === "/subgraphs") return answer(200, { subgraphs: subgraphs(g) });
    if (method === "GET" && sub === "/parents") return answer(200, { parents: parents(g) });
    if (method === "GET" && sub === "/entries") {
      var since = parseInt(q.get("since"), 10) || 0, limit = Math.min(parseInt(q.get("limit"), 10) || 200, 500);
      var after = g.entries.filter(function (e) { return e.seq > since; });
      return answer(200, { entries: after.slice(0, limit), more: after.length > limit });
    }
    if (method === "GET" && (m = /^\/items\/([^/]+)\/history$/.exec(sub))) {
      return answer(200, { changes: (g.history[decodeURIComponent(m[1])] || []).slice(0, 50), more: false });
    }
    if (method === "POST" && sub === "/entries") {
      var r = postEntry(g, body || {});
      return answer(r[0], r[1]);
    }
    if (method === "PUT" && sub === "/archive") {
      if (g.owner !== DATA.me) return answer(403, { error: { code: "forbidden", message: "only the owner archives a graph" } });
      g.archived = !!(body && body.archived);
      save();
      broadcast(g.id, "graph", metadata(g));
      return answer(204, null);
    }
    return answer(403, { error: { code: "forbidden", message: "not in the demo" } });
  }
  window.fetch = function (input, init) {
    var url = typeof input === "string" ? input : input.url;
    var u = new URL(url, location.href);
    if (u.origin !== location.origin || u.pathname.indexOf(API) !== 0) return realFetch(input, init);
    var method = ((init && init.method) || "GET").toUpperCase(), body = null;
    try { body = init && init.body ? JSON.parse(init.body) : null; } catch (e) { return answer(400, { error: { code: "invalid", message: "not JSON" } }); }
    return route(method, u, body, init);
  };

  // ---- the demo's bar and what the demo has no page for ----

  var ru = (navigator.language || "").toLowerCase().indexOf("ru") === 0;
  var T = ru ? { demo: "Демо хаба", note: "Изменения остаются в этом браузере; fm владельца «синхронизируется» через несколько секунд.",
    reset: "Сначала", local: "Демо локальной страницы", none: "В демо этой страницы нет." }
    : { demo: "Hub demo", note: "Changes stay in this browser; the owner's fm \"syncs\" them in a few seconds.",
    reset: "Start over", local: "Local page demo", none: "This page is not in the demo." };
  function bar() {
    var b = document.createElement("div");
    b.id = "fm-hub-demo";
    b.setAttribute("role", "status");
    b.style.cssText = "display:flex;flex-wrap:wrap;gap:6px 14px;align-items:center;justify-content:center;" +
      "padding:7px 16px;background:#1e212d;color:#fff;font:13px/1.4 system-ui,-apple-system,'Segoe UI',sans-serif";
    var title = document.createElement("b"); title.textContent = T.demo;
    var note = document.createElement("span"); note.textContent = T.note; note.style.opacity = ".8";
    var reset = document.createElement("button"); reset.type = "button"; reset.textContent = T.reset;
    reset.style.cssText = "font:inherit;color:inherit;background:none;border:1px solid rgba(255,255,255,.4);border-radius:6px;padding:2px 10px;cursor:pointer";
    reset.addEventListener("click", function () {
      try { sessionStorage.removeItem(KEY); sessionStorage.removeItem("fm-catalog-v1"); } catch (e) { }
      location.reload();
    });
    var local = document.createElement("a"); local.href = ROOT.replace(/\/hub$/, "") + "/"; local.textContent = T.local;
    var gh = document.createElement("a"); gh.href = "https://github.com/makspost5/Flagman#team-hub"; gh.textContent = "GitHub";
    [local, gh].forEach(function (a) { a.style.color = "#9cc3ff"; });
    b.append(title, note, reset, local, gh);
    document.body.prepend(b);
  }
  if (document.body) bar(); else document.addEventListener("DOMContentLoaded", bar);
  function notInDemo(e) {
    e.preventDefault();
    e.stopImmediatePropagation();
    alert(T.none);
  }
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[href]");
    if (!a) return;
    var p = new URL(a.href, location.href).pathname;
    if (p === ROOT + "/tokens" || p === ROOT + "/device" || p === ROOT + "/signin") notInDemo(e);
  }, true);
  document.addEventListener("submit", function (e) {
    if (e.target.getAttribute("action") === ROOT + "/auth/signout") notInDemo(e);
  }, true);
})();
