// Share a graph with people who have no access to the hub: a snapshot page, one HTML file with
// the page's own styles and scripts and the graph's data inside, which opens from disk without
// any network (snapshot.js answers the page's calls from the data). The file is built as a
// string and downloaded; it is never parsed into this page.
(function () {
  "use strict";
  // The folder of this script: snapshot.js lies next to it.
  const HERE = document.currentScript ? document.currentScript.src : location.href;

  const CSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:";

  function copy(x) { return x == null ? x : JSON.parse(JSON.stringify(x)); }
  // Drops every "email" key, at any depth.
  function noEmail(x) {
    if (Array.isArray(x)) { x.forEach(noEmail); return x; }
    if (x && typeof x === "object") {
      Object.keys(x).forEach(function (k) { if (k === "email") delete x[k]; else noEmail(x[k]); });
    }
    return x;
  }

  // filterExport returns a copy of an export document (GET .../export) with only the parts the
  // person chose. Hidden entries and hide records never go; without notes, only what the page
  // needs to show answers and moves stays, without text.
  function filterExport(doc, parts) {
    const out = noEmail(copy(doc));
    let entries = (out.entries || []).filter(function (e) { return e && !e.hidden && e.kind !== "hide"; });
    if (!parts.notes) {
      entries = entries.filter(function (e) {
        return (e.kind === "answer" && e.via === "web") || e.kind === "move";
      }).map(function (e) { e.body = null; return e; });
    }
    out.entries = entries;
    const inner = out.snapshot && out.snapshot.snapshot;
    if (!parts.history) {
      out.item_changes = [];
      if (inner) inner.history = [];
    }
    if (!parts.details && inner && Array.isArray(inner.items)) {
      inner.items.forEach(function (it) { delete it.details; delete it.links; });
    }
    return out;
  }

  // The summaries of linked graphs, without their addresses on the hub.
  function filterSubgraphs(list) {
    return noEmail(copy(list || [])).map(function (s) {
      delete s.url; delete s.rev; delete s.updated_at;
      return s;
    });
  }

  function json(x) {
    return JSON.stringify(x).replace(/</g, "\\u003c").replace(/>/g, "\\u003e").replace(/&/g, "\\u0026")
      .replace(/\u2028/g, "\\u2028").replace(/\u2029/g, "\\u2029");
  }
  function inlineScript(text) { return "<script>" + String(text).replace(/<\/(script)/gi, "<\\/$1") + "</script>\n"; }
  function inlineStyle(text) { return "<style>" + String(text).replace(/<\/(style)/gi, "<\\/$1") + "</style>"; }

  const SCRIPT = /<script src="([^"]+)"(?: defer)?><\/script>\n?/g;
  const STYLE = /<link rel="stylesheet" href="([^"]+)">/g;
  const ICON = /<link rel="icon" href="([^"]+)"([^>]*)>/;
  const DEMO = /(?:^|\/)(?:hub-data|demo_hub)\.js$/;

  // buildPage writes the snapshot page. src: {html, files, icon, runtime}: the page's source,
  // the text of every stylesheet and script by the path the page names, the favicon as a data:
  // URL and snapshot.js. data: the data block. Scripts go to the end of the body (inline
  // scripts cannot wait like defer ones), after the data and snapshot.js.
  function buildPage(src, data) {
    const scripts = [];
    let page = String(src.html).replace(SCRIPT, function (m, path) {
      if (!DEMO.test(path)) scripts.push(path);
      return "";
    });
    page = page.replace(STYLE, function (m, path) { return inlineStyle(src.files[path] || ""); });
    page = page.replace(ICON, function (m, path, rest) { return '<link rel="icon" href="' + src.icon + '"' + rest + ">"; });
    page = page.replace(/<head>/i, '<head>\n<meta http-equiv="Content-Security-Policy" content="' + CSP + '">');
    let tail = '<script type="application/json" id="fm-snapshot-data">' + json(data) + "</script>\n" +
      inlineScript(src.runtime);
    scripts.forEach(function (path) { tail += inlineScript(src.files[path] || ""); });
    const end = page.lastIndexOf("</body>");
    return end < 0 ? page + tail : page.slice(0, end) + tail + page.slice(end);
  }

  function text(url) {
    return fetch(url, { credentials: "same-origin", cache: "no-store" }).then(function (r) {
      if (!r.ok) throw new Error(r.status + " " + url);
      return r.text();
    });
  }

  // collect fetches the page's own source and everything it names, resolved against pageURL.
  function collect(pageURL) {
    return text(pageURL).then(function (html) {
      const paths = [];
      html.replace(SCRIPT, function (m, p) { if (!DEMO.test(p)) paths.push(p); return m; });
      html.replace(STYLE, function (m, p) { paths.push(p); return m; });
      const icon = ICON.exec(html);
      const files = {};
      return Promise.all(paths.map(function (p) {
        return text(new URL(p, pageURL).href).then(function (t) { files[p] = t; });
      }).concat([
        text(new URL("snapshot.js", HERE).href),
        icon ? text(new URL(icon[1], pageURL).href) : Promise.resolve("")
      ])).then(function (got) {
        const svg = got[got.length - 1];
        return { html: html, files: files, runtime: got[got.length - 2],
          icon: "data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg) };
      });
    });
  }

  window.fmShare = { filterExport: filterExport, filterSubgraphs: filterSubgraphs, buildPage: buildPage, collect: collect };
})();
