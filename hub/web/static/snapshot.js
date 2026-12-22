// A snapshot page: the graph page saved to one file with the graph's data inside, for people
// without access to the hub. It runs before the page's own scripts: it reads the data block
// (id fm-snapshot-data, written by share.js) and answers the page's API calls from it, so the
// page renders as on the hub, read-only and without any network. Writes are refused, the live
// stream never connects, and times are as of the moment the snapshot was taken.
(function () {
  "use strict";
  var block = document.getElementById("fm-snapshot-data");
  var data = null;
  try { data = JSON.parse(block ? block.textContent : "null"); } catch (e) { data = null; }
  if (!data || data.format !== "flagman-share" || !data.export || !data.export.graph) return;
  var doc = data.export;
  var graph = doc.graph;
  var inner = doc.snapshot && doc.snapshot.snapshot;
  var taken = Date.parse(data.taken);
  window.FM_SNAPSHOT = {
    graph: graph.id,
    taken: isNaN(taken) ? Date.now() : taken,
    title: (inner && inner.task && inner.task.title) || graph.id
  };
  document.documentElement.dataset.root = "";
  if (data.lang === "en" || data.lang === "ru") document.documentElement.lang = data.lang;

  var entries = Array.isArray(doc.entries) ? doc.entries : [];
  var changes = Array.isArray(doc.item_changes) ? doc.item_changes : [];
  var subgraphs = Array.isArray(data.subgraphs) ? data.subgraphs : [];
  var me = { id: "snapshot", login: "", name: "", role: "member" };

  function answer(status, body) {
    return Promise.resolve(new Response(JSON.stringify(body), {
      status: status, headers: { "Content-Type": "application/json" }
    }));
  }
  function refuse(status, code) { return answer(status, { error: { code: code, message: code } }); }

  function route(method, url) {
    if (method !== "GET") return refuse(403, "forbidden");
    var path = url.pathname;
    if (path === "/api/v1/me") return answer(200, me);
    var base = "/api/v1/graphs/" + encodeURIComponent(graph.id);
    if (path.indexOf(base) !== 0) return refuse(404, "not_found");
    var sub = path.slice(base.length);
    if (sub === "" || sub === "/") return answer(200, graph);
    if (sub === "/snapshot") return answer(200, doc.snapshot);
    if (sub === "/entries") {
      var since = parseInt(url.searchParams.get("since"), 10) || 0;
      var limit = parseInt(url.searchParams.get("limit"), 10) || 500;
      var after = entries.filter(function (e) { return e.seq > since; });
      return answer(200, { entries: after.slice(0, limit), more: after.length > limit });
    }
    if (sub === "/subgraphs") return answer(200, { subgraphs: subgraphs });
    if (sub === "/parents") return answer(200, { parents: [] });
    var m = /^\/items\/([^/]+)\/history$/.exec(sub);
    if (m) {
      var id = decodeURIComponent(m[1]);
      var mine = changes.filter(function (c) { return c.item === id; }).reverse().map(function (c) {
        var copy = {};
        Object.keys(c).forEach(function (k) { if (k !== "item") copy[k] = c[k]; });
        return copy;
      });
      return answer(200, { changes: mine, more: false });
    }
    return refuse(404, "not_found");
  }

  var realFetch = window.fetch ? window.fetch.bind(window) : null;
  window.fetch = function (input, init) {
    var method = ((init && init.method) || (input && input.method) || "GET").toUpperCase();
    var url;
    try { url = new URL(typeof input === "string" ? input : input.url, location.href); } catch (e) { url = null; }
    if (url && url.pathname.indexOf("/api/v1/") >= 0) {
      // file:// paths carry the folder first; the API part is what the page asked for.
      url = new URL(url.pathname.slice(url.pathname.indexOf("/api/v1/")) + url.search, "file:///");
      return route(method, url);
    }
    if (realFetch) return realFetch(input, init);
    return Promise.reject(new TypeError("no network in a snapshot"));
  };

  // The live stream: never opens, never fails; the page has everything already.
  function Stream() { this.readyState = 0; }
  Stream.CONNECTING = 0; Stream.OPEN = 1; Stream.CLOSED = 2;
  Stream.prototype.addEventListener = function () { };
  Stream.prototype.removeEventListener = function () { };
  Stream.prototype.close = function () { this.readyState = 2; };
  window.EventSource = Stream;
})();
