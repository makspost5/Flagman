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
    // The graph's address on the hub: the people the file is for cannot open it.
    if (out.graph) delete out.graph.url;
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

  // scriptTags finds the script elements with a src in the page's own markup (graph.html, or
  // the demo's copy of it; never text from people): [{from, to, src}], to past the end tag and
  // its newline.
  function scriptTags(html) {
    const out = [], lower = html.toLowerCase();
    let at = 0;
    for (;;) {
      const from = lower.indexOf("<script", at);
      if (from < 0) return out;
      const open = lower.indexOf(">", from);
      const close = open < 0 ? -1 : lower.indexOf("</script", open);
      const end = close < 0 ? -1 : lower.indexOf(">", close);
      if (end < 0) return out;
      const src = / src="([^"]+)"/.exec(html.slice(from, open));
      let to = end + 1;
      if (html.charAt(to) === "\n") to++;
      if (src) out.push({ from: from, to: to, src: src[1] });
      at = to;
    }
  }
  const STYLE = /<link rel="stylesheet" href="([^"]+)">/g;
  const ICON = /<link rel="icon" href="([^"]+)"([^>]*)>/;
  // Scripts the snapshot leaves out: the demo's, and this one (nothing is shared from a snapshot).
  const DEMO = /(?:^|\/)(?:hub-data|demo_hub|share)\.js$/;

  // buildPage writes the snapshot page. src: {html, files, icon, runtime}: the page's source,
  // the text of every stylesheet and script by the path the page names, the favicon as a data:
  // URL and snapshot.js. data: the data block. Scripts go to the end of the body (inline
  // scripts cannot wait like defer ones), after the data and snapshot.js.
  function buildPage(src, data) {
    const html = String(src.html), scripts = [];
    let page = "", last = 0;
    scriptTags(html).forEach(function (tag) {
      page += html.slice(last, tag.from);
      last = tag.to;
      if (!DEMO.test(tag.src)) scripts.push(tag.src);
    });
    page += html.slice(last);
    // The page's own markup: the favicon (also the header's mark) goes in as data, links to the
    // hub's other pages lead nowhere, and the stylesheets go in last (their text is not markup).
    const icon = ICON.exec(page);
    if (icon) page = page.split('src="' + icon[1] + '"').join('src="' + src.icon + '"');
    page = page.replace(ICON, function (m, path, rest) { return '<link rel="icon" href="' + src.icon + '"' + rest + ">"; });
    const styles = [];
    page = page.replace(STYLE, function (m, path) { styles.push(path); return "\u0000style" + (styles.length - 1) + "\u0000"; });
    page = page.replace(/ href="(?!data:|#|https?:)[^"]*"/g, ' href="#"');
    page = page.replace(/\u0000style(\d+)\u0000/g, function (m, i) { return inlineStyle(src.files[styles[+i]] || ""); });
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
      const paths = scriptTags(html).map(function (tag) { return tag.src; }).filter(function (p) { return !DEMO.test(p); });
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

  // ---- the picture ----

  // The SVG properties the drawing gets from the page's CSS; the picture carries them inline,
  // since an SVG drawn as an image sees no stylesheet.
  const PROPS = ["fill", "fill-opacity", "stroke", "stroke-width", "stroke-opacity", "stroke-dasharray",
    "stroke-linecap", "stroke-linejoin", "opacity", "font-family", "font-size", "font-weight", "font-style",
    "text-anchor", "dominant-baseline", "visibility", "display", "paint-order", "letter-spacing"];
  const HEAD = 64, PAD = 16, MAX = 8192, MIN_W = 520;

  function stamp(ms) {
    const t = new Date(ms), pad = function (n) { return (n < 10 ? "0" : "") + n; };
    return t.getFullYear() + "-" + pad(t.getMonth() + 1) + "-" + pad(t.getDate()) + " " + pad(t.getHours()) + ":" + pad(t.getMinutes());
  }
  function fitText(ctx, text, room) {
    if (ctx.measureText(text).width <= room) return text;
    let s = text;
    while (s.length > 1 && ctx.measureText(s + "…").width > room) s = s.slice(0, -1);
    return s + "…";
  }

  // picture draws the whole graph (not only the part in view) under a header with the title,
  // the progress and the time, at twice the size for sharp text, the longer side at most
  // 8192 px. head: {title, key, done, total, taken, lang}.
  function picture(svg, head) {
    const box = svg.getBBox();
    const W = Math.max(box.width + 2 * PAD, MIN_W), H = box.height + 2 * PAD;
    const clone = svg.cloneNode(true);
    const from = svg.querySelectorAll("*"), to = clone.querySelectorAll("*");
    for (let i = 0; i < from.length && i < to.length; i++) {
      const cs = getComputedStyle(from[i]);
      let css = "";
      PROPS.forEach(function (p) { const v = cs.getPropertyValue(p); if (v) css += p + ":" + v + ";"; });
      to[i].style.cssText = css;
    }
    const x0 = box.x - (W - box.width) / 2, y0 = box.y - PAD;
    clone.querySelectorAll(".frameFold, .frameMove").forEach(function (b) { b.remove(); }); // nothing to press in a picture
    clone.setAttribute("viewBox", x0 + " " + y0 + " " + W + " " + H);
    clone.setAttribute("width", String(W));
    clone.setAttribute("height", String(H));
    clone.style.cssText = "font-family:" + getComputedStyle(svg).fontFamily;
    const xml = new XMLSerializer().serializeToString(clone);
    const page = getComputedStyle(document.body), rootCss = getComputedStyle(document.documentElement);
    const bg = page.backgroundColor && page.backgroundColor !== "rgba(0, 0, 0, 0)" ? page.backgroundColor : "#ffffff";
    const fg = page.color || "#111111", font = page.fontFamily || "sans-serif";
    const accent = (rootCss.getPropertyValue("--done") || "").trim() || "#2e9d5b";
    const muted = (rootCss.getPropertyValue("--muted") || "").trim() || "#777777";
    const scale = Math.min(2, MAX / Math.max(W, H + HEAD));
    return new Promise(function (resolve, reject) {
      const img = new Image();
      img.addEventListener("load", function () {
        const canvas = document.createElement("canvas");
        canvas.width = Math.floor(W * scale);
        canvas.height = Math.floor((H + HEAD) * scale);
        const ctx = canvas.getContext("2d");
        ctx.scale(scale, scale);
        ctx.fillStyle = bg;
        ctx.fillRect(0, 0, W, H + HEAD);
        ctx.textBaseline = "alphabetic";
        ctx.fillStyle = muted;
        ctx.font = "13px " + font;
        ctx.textAlign = "right";
        ctx.fillText("Flagman", W - PAD, 26);
        ctx.fillText(stamp(head.taken), W - PAD, 48);
        ctx.textAlign = "left";
        ctx.fillStyle = fg;
        ctx.font = "600 17px " + font;
        ctx.fillText(fitText(ctx, (head.key ? head.key + " · " : "") + (head.title || ""), W - 2 * PAD - 150), PAD, 26);
        ctx.font = "13px " + font;
        const count = head.done + " / " + head.total;
        ctx.fillText(count, PAD, 48);
        const bx = PAD + ctx.measureText(count).width + 10, bw = 140;
        ctx.fillStyle = muted;
        ctx.globalAlpha = 0.25;
        ctx.fillRect(bx, 40, bw, 8);
        ctx.globalAlpha = 1;
        ctx.fillStyle = accent;
        ctx.fillRect(bx, 40, head.total ? bw * head.done / head.total : 0, 8);
        ctx.drawImage(img, 0, HEAD, W, H);
        resolve(canvas);
      });
      img.addEventListener("error", function () { reject(new Error("the graph could not be drawn")); });
      img.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(xml);
    });
  }

  function canCopy() {
    return !!(window.isSecureContext && navigator.clipboard && navigator.clipboard.write && window.ClipboardItem);
  }

  // ---- the dialog ----

  const T = {
    en: {
      title: "Share a snapshot of this graph",
      lead: "For people without access to this hub: a picture and a page, as of now.",
      include: "Include:", notes: "Notes", history: "Item history", details: "Item details",
      copy: "Copy picture", picture: "Download picture", page: "Download page", close: "Close",
      copied: "Copied: paste it into a message.", working: "Preparing…", failed: "Could not prepare the snapshot: "
    },
    ru: {
      title: "Поделиться снимком графа",
      lead: "Для тех, у кого нет доступа к этому хабу: картинка и страница на этот момент.",
      include: "Включить:", notes: "Заметки", history: "История пунктов", details: "Подробности пунктов",
      copy: "Копировать картинку", picture: "Скачать картинку", page: "Скачать страницу", close: "Закрыть",
      copied: "Скопировано: вставьте в сообщение.", working: "Готовлю…", failed: "Не удалось подготовить снимок: "
    }
  };

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text) e.textContent = text;
    return e;
  }
  function save(blob, name) {
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = name;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(function () { URL.revokeObjectURL(a.href); }, 60000);
  }
  function getJSON(url) {
    return fetch(url, { credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" } }).then(function (r) {
      if (!r.ok) throw new Error(r.status + " " + r.statusText);
      return r.json();
    });
  }
  function fileName(head, ms) {
    const key = String(head.key || "graph").replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "") || "graph";
    return key + "-" + stamp(ms).slice(0, 10);
  }

  // attach wires the page's Share button. page: {graphId, root, pageURL, lang(), head(), svg(),
  // hasSubs(), showGraph() -> a function that puts the page's view back, or nothing}.
  function attach(page) {
    const button = document.getElementById("share");
    if (!button) return;
    let dialog = null, ui = null, canvas = null, restore = null;
    function build() {
      dialog = el("dialog", "shareDialog");
      dialog.setAttribute("aria-labelledby", "shareTitle");
      const bar = el("div", "shareBar"), heading = el("h2"), close = el("button", "shareClose", "×");
      heading.id = "shareTitle";
      close.type = "button";
      close.addEventListener("click", function () { putBack(); dialog.close(); });
      bar.append(heading, close);
      const lead = el("p", "muted"), preview = el("div", "sharePreview");
      const parts = el("fieldset", "shareParts"), legend = el("legend");
      parts.append(legend);
      const boxes = {};
      ["notes", "history", "details"].forEach(function (k) {
        const label = el("label"), box = el("input"), text = el("span");
        box.type = "checkbox";
        box.checked = true;
        boxes[k] = box;
        label.append(box, text);
        parts.append(label);
        boxes[k].text = text;
      });
      const actions = el("div", "shareActions");
      const copy = el("button"), pic = el("button"), html = el("button", "primary");
      [copy, pic, html].forEach(function (b) { b.type = "button"; });
      copy.hidden = !canCopy();
      actions.append(copy, pic, html);
      const status = el("p", "shareStatus");
      status.setAttribute("role", "status");
      dialog.append(bar, lead, preview, parts, actions, status);
      // Esc and the browser close the dialog too; the close event may come late or not at all.
      dialog.addEventListener("cancel", putBack);
      dialog.addEventListener("close", function () { if (!dialog.open) putBack(); });
      document.body.append(dialog);
      ui = { heading: heading, close: close, lead: lead, preview: preview, legend: legend, boxes: boxes,
        copy: copy, pic: pic, html: html, status: status };
      copy.addEventListener("click", function () {
        busy(true);
        // Safari takes the item only when it is made in the click itself, with the picture to come.
        navigator.clipboard.write([new window.ClipboardItem({ "image/png": pictureBlob() })])
          .then(function () { busy(false); say(tr().copied); }, fail);
      });
      pic.addEventListener("click", function () {
        busy(true);
        pictureBlob().then(function (blob) { busy(false); say(""); save(blob, fileName(page.head(), Date.now()) + ".png"); }, fail);
      });
      html.addEventListener("click", function () {
        busy(true);
        say(tr().working);
        const api = page.root + "/api/v1/graphs/" + encodeURIComponent(page.graphId);
        const chosen = { notes: boxes.notes.checked, history: boxes.history.checked, details: boxes.details.checked };
        const taken = Date.now(), head = page.head();
        Promise.all([
          collect(page.pageURL),
          getJSON(api + "/export"),
          page.hasSubs() ? getJSON(api + "/subgraphs").then(function (d) { return d.subgraphs || []; }) : Promise.resolve([])
        ]).then(function (got) {
          const data = { format: "flagman-share", version: 1, taken: new Date(taken).toISOString(), lang: page.lang(),
            export: filterExport(got[1], chosen), subgraphs: filterSubgraphs(got[2]) };
          const out = buildPage(got[0], data);
          busy(false);
          say("");
          save(new Blob([out], { type: "text/html;charset=utf-8" }), fileName(head, taken) + ".html");
        }, fail);
      });
    }
    // Puts the page's view back as it was before the dialog showed the graph; once.
    function putBack() { if (restore) { const r = restore; restore = null; r(); } }
    function tr() { return T[page.lang()] || T.en; }
    function say(text) { ui.status.textContent = text; ui.status.classList.remove("error"); }
    function fail(e) {
      busy(false);
      ui.status.textContent = tr().failed + (e && e.message ? e.message : String(e));
      ui.status.classList.add("error");
    }
    function busy(on) { [ui.copy, ui.pic, ui.html].forEach(function (b) { b.disabled = on; }); }
    function label() {
      const t = tr();
      ui.heading.textContent = t.title;
      ui.close.title = t.close;
      ui.close.setAttribute("aria-label", t.close);
      ui.lead.textContent = t.lead;
      ui.legend.textContent = t.include;
      ui.boxes.notes.text.textContent = t.notes;
      ui.boxes.history.text.textContent = t.history;
      ui.boxes.details.text.textContent = t.details;
      ui.copy.textContent = t.copy;
      ui.pic.textContent = t.picture;
      ui.html.textContent = t.page;
    }
    function drawPreview() {
      canvas = null;
      ui.preview.replaceChildren();
      // A hidden graph (the List tab) has no size to draw: show it while the dialog is open.
      if (page.showGraph && !restore) restore = page.showGraph() || null;
      const svg = page.svg();
      if (!svg) return Promise.reject(new Error("no graph yet"));
      const head = page.head();
      head.taken = Date.now();
      return picture(svg, head).then(function (c) { canvas = c; ui.preview.append(c); return c; });
    }
    function pictureBlob() {
      const ready = canvas ? Promise.resolve(canvas) : drawPreview();
      return ready.then(function (c) {
        return new Promise(function (resolve, reject) {
          c.toBlob(function (b) { if (b) resolve(b); else reject(new Error("no picture")); }, "image/png");
        });
      });
    }
    button.hidden = false;
    button.addEventListener("click", function () {
      if (!dialog) build();
      label();
      say("");
      busy(false);
      dialog.showModal();
      drawPreview().catch(fail);
    });
  }

  window.fmShare = {
    filterExport: filterExport, filterSubgraphs: filterSubgraphs, buildPage: buildPage, collect: collect,
    picture: picture, canCopy: canCopy, attach: attach
  };
})();
