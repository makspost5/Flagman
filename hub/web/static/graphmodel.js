// Rules and the layout the two graph pages share. The hub's page loads this file; the local page is one file that
// opens from disk, so it carries a copy between two marks, and a test keeps the two equal.
// Data in, plain values out: nothing here reads or changes the page.
(function () {
  "use strict";

  // A link says what it is by its address: a pull request (GitHub, GitLab, Bitbucket, Gitea, Azure),
  // a task (GitHub, GitLab, Jira, Linear), or any other link. A pull request on another host is
  // told by its label: "PR", "MR", "PR 12".
  const KINDS = [
    ["pr", /\/(?:pulls?|pull-requests|pullrequest)\/(\d+)(?:\/|$)/, "#"],
    ["pr", /\/merge_requests\/(\d+)(?:\/|$)/, "!"],
    ["task", /\/issues\/(\d+)(?:\/|$)/, "#"],
    ["task", /\/(?:browse|issues?)\/([A-Z][A-Z0-9_]*-\d+)(?:\/|$)/, ""]
  ];
  function linkInfo(link) {
    const href = link && typeof link.href === "string" ? link.href.trim() : "";
    const label = link && typeof link.label === "string" && link.label !== href ? link.label.trim() : "";
    let path = "";
    try {
      const url = new URL(href);
      if (url.protocol === "http:" || url.protocol === "https:") path = url.pathname;
    } catch (e) { path = ""; }
    for (const [kind, address, sign] of KINDS) {
      const found = address.exec(path);
      if (found) return { kind: kind, name: sign + found[1], tip: label ? label + " \u00b7 " + href : href,
        repo: sign ? path.slice(0, found.index).replace(/\/-$/, "").split("/").pop() : "" };
    }
    return { kind: path && /^(?:PR|MR)(?:\s*[#!]?\d+)?$/i.test(label) ? "pr" : "link", name: label || href, tip: href, repo: "" };
  }
  // The links of one item. Two of the same number in different repositories are told apart by the
  // repository: "api #12", "web #12".
  function linkInfos(links) {
    const infos = (links || []).map(function (l) { return linkInfo(l); });
    const twice = infos.map(function (a) {
      return !!a.repo && infos.some(function (b) { return b.kind === a.kind && b.name === a.name && b.repo && b.repo !== a.repo; });
    });
    infos.forEach(function (a, i) { if (twice[i]) a.name = a.repo + " " + a.name; });
    return infos;
  }

  const TEXT = {
    ru: {
      take: (id, key, title) => "Возьми пункт " + id + " графа" + (key && " " + key) + ": " + title,
      task: "Задача", pr: "PR", link: "Ссылка", todo: "Что сделать:", deps: "Зависит от: ",
      met: " (готово)", unmet: " (ещё не готово)", hold: "Группа ждёт: ", conflict: "Конфликт с ", wait: "Открытый вопрос: ",
      keep: "Отмечай ход в графе:", start: "начал:", next: "закончил этап:", opened: "открыл PR:",
      ask: "нужен мой ответ:", done: "готово:", url: "ССЫЛКА", question: "вопрос",
      answered: " (ответ уже есть в хабе)", folder: "ПАПКА_ЗАДАЧИ"
    },
    en: {
      take: (id, key, title) => "Take item " + id + " of the graph" + (key && " " + key) + ": " + title,
      task: "Task", pr: "PR", link: "Link", todo: "What to do:", deps: "Depends on: ",
      met: " (ready)", unmet: " (not ready yet)", hold: "Its group waits for: ", conflict: "Conflict with ", wait: "Open question: ",
      keep: "Keep the graph up to date:", start: "started:", next: "finished a stage:", opened: "opened a PR:",
      ask: "need my answer:", done: "done:", url: "URL", question: "question",
      answered: " (answered on the hub)", folder: "TASK_FOLDER"
    }
  };
  // A key or an id as one word of a command. They can come from someone else's file, and the command
  // gets pasted into a shell. Only characters no shell reads as syntax stay, with or without the
  // quotes: PowerShell takes typographic quotes for quotes, and drops the quotes around an argument
  // of fm.cmd, so cmd.exe would run what follows an "&". Anything else becomes "_": the command then
  // finds no graph or item, which is better than running something or changing another one.
  function word(text) {
    const s = String(text);
    return /^[\p{L}\p{N}._-]+$/u.test(s) ? s : '"' + s.replace(/[^\p{L}\p{M}\p{N} ._/:#@+-]/gu, "_") + '"';
  }

  // The text "Copy for the agent" gives: the item, what it needs, and the commands to report with.
  // Only the owner's own graph goes in; notes and comments of other people do not.
  // met(dep) tells whether a dependency is met, conflicts are the live ones: [{id, why}]; answered:
  // the open question has an answer on the hub; task: the name of the task folder, when it is known
  // (fm looks for a folder first, then for a key).
  function agentText(o) {
    const t = TEXT[o.lang] || TEXT.en, it = o.item, key = String((o.graph.task || {}).key || "");
    const out = [t.take(it.id, key, it.title || "")];
    const links = (it.links || []).map(function (l) { return { info: linkInfo(l), href: l && l.href }; });
    ["task", "pr", "link"].forEach(function (kind) {
      links.forEach(function (l) {
        if (l.info.kind !== kind || !l.href) return;
        out.push((kind !== "link" ? t[kind] : l.info.name === l.href ? t.link : l.info.name) + ": " + l.href);
      });
    });
    if ((it.details || []).length) out.push("", t.todo, it.details.join("\n"));
    const about = [];
    if ((it.deps || []).length) {
      about.push(t.deps + it.deps.map(function (d) { return d.id + (o.met(d) ? t.met : t.unmet); }).join(", "));
    }
    const all = frames(o.graph), mine = all.get(it.group);
    if (mine && mine.waits.length) {
      about.push(t.hold + mine.waits.map(function (id) { return all.get(id).group.title || id; }).join(", "));
    }
    (o.conflicts || []).forEach(function (c) { about.push(t.conflict + c.id + ": " + c.why); });
    if (it.wait) about.push(t.wait + it.wait + (o.answered ? t.answered : ""));
    if (about.length) out.push("", about.join("\n"));
    const fm = "fm " + word(o.task || key || t.folder) + " ", id = " " + word(it.id);
    out.push("", t.keep);
    [[t.start, "start" + id], [t.next, "next" + id], [t.opened, "set" + id + " link=" + t.url],
      [t.ask, "ask" + id + ' "' + t.question + '"'], [t.done, "done" + id]].forEach(function (row) {
      out.push("  " + row[0].padEnd(21) + fm + row[1]);
    });
    return out.join("\n");
  }

  // The items nothing is linked to: no frame, no dependency either way and no live conflict. They need no
  // place in the layers of the graph and are shown together, what needs a person first.
  // A single one stays where it is. Uses the `state` and `idx` the page has set on the items.
  const RANK = ["wait-me", "doing", "review", "ready", "blocked", "done"];
  function loneItems(graph, isLive) {
    const linked = new Set(), all = frames(graph);
    graph.items.forEach(function (it) {
      (it.deps || []).forEach(function (d) { linked.add(d.id); linked.add(it.id); });
    });
    (graph.conflicts || []).filter(isLive).forEach(function (c) { linked.add(c.a); linked.add(c.b); });
    const lone = graph.items.filter(function (it) { return !linked.has(it.id) && !all.has(it.group); });
    if (lone.length < 2) return [];
    return lone.sort(function (a, b) { return RANK.indexOf(a.state) - RANK.indexOf(b.state) || a.idx - b.idx; });
  }

  // Frames (waves): the groups with `frame: 1` that have items, by id, in the order of the groups:
  // {id, group, items, closed, waits}. The rule is the one of model.py: a frame is closed when all
  // its items are done, and it waits for the frames it names in `after` that are not closed. A frame
  // without items is not here: it holds nobody and is not drawn. fixtures/frame-states.json checks both.
  function frames(graph) {
    const all = new Map();
    (graph.groups || []).forEach(function (g) {
      if (g && typeof g.id === "string" && g.frame === 1) all.set(g.id, { id: g.id, group: g, items: [], closed: false, waits: [] });
    });
    (graph.items || []).forEach(function (it) { if (all.has(it.group)) all.get(it.group).items.push(it); });
    all.forEach(function (f, id) { if (!f.items.length) all.delete(id); });
    all.forEach(function (f) { f.closed = f.items.every(function (it) { return it.status === "done"; }); });
    all.forEach(function (f) { f.waits = after(f, all).filter(function (id) { return !all.get(id).closed; }); });
    return all;
  }
  function after(f, all) {
    const ids = Array.isArray(f.group.after) ? f.group.after : [];
    return ids.filter(function (id, i) { return all.has(id) && ids.indexOf(id) === i; });
  }
  // What the outline of a frame says. Uses the `state` the page has set on the items.
  function frameState(f) {
    const some = function (what) { return f.items.some(function (it) { return what.indexOf(it.state) >= 0; }); };
    if (f.closed) return "done";
    if (f.waits.length) return "blocked";
    return some(["wait-me"]) ? "wait-me" : some(["doing", "review", "done"]) ? "doing" : some(["ready"]) ? "ready" : "blocked";
  }

  // Where the items of a frame stand: columns along the arrows by the links inside the frame, or a
  // compact grid when nothing inside is linked. from: ids of items something outside points to; they
  // come first, next to where the arrows enter. Returns {along, across, cell: Map id -> [along, across],
  // inner: [{a, b, dep}]}. The hub does not refuse dependency cycles: they must not hang this.
  function frameCells(items, from, tb) {
    const inside = new Map(items.map(function (it, i) { return [it.id, i]; })), inner = [], cell = new Map();
    items.forEach(function (it) {
      (it.deps || []).forEach(function (d) { if (inside.has(d.id) && d.id !== it.id) inner.push({ a: d.id, b: it.id, dep: d }); });
    });
    if (!inner.length) {
      const n = items.length; // line: cards side by side on the screen
      const line = tb ? (n <= 4 ? 2 : 3) : n <= 3 ? 1 : n <= 8 ? 2 : n <= 15 ? 3 : 4;
      const across = tb ? Math.min(n, line) : Math.ceil(n / line);
      items.filter(function (it) { return from.has(it.id); }).concat(items.filter(function (it) { return !from.has(it.id); }))
        .forEach(function (it, i) { cell.set(it.id, [Math.floor(i / across), i % across]); });
      return { along: Math.ceil(n / across), across: across, cell: cell, inner: inner };
    }
    const next = new Map(), prev = new Map(), depth = new Map();
    items.forEach(function (it) { next.set(it.id, []); prev.set(it.id, []); });
    inner.forEach(function (e) { next.get(e.a).push(e.b); prev.get(e.b).push(e.a); });
    const depthOf = function (id) {
      if (!depth.has(id)) {
        depth.set(id, 0);
        depth.set(id, prev.get(id).reduce(function (m, p) { return Math.max(m, depthOf(p) + 1); }, 0));
      }
      return depth.get(id);
    };
    items.forEach(function (it) { depthOf(it.id); });
    // The longest chain takes the first row, the next one the first row that is free along its whole
    // way, so an arrow of a chain never runs under a card.
    const left = new Set(items.map(function (it) { return it.id; })), taken = new Set();
    let across = 0;
    while (left.size) {
      const memo = new Map();
      const longest = function (id) {
        if (!memo.has(id)) {
          let rest = [];
          next.get(id).forEach(function (b) {
            if (left.has(b) && depth.get(b) > depth.get(id)) { const way = longest(b); if (way.length > rest.length) rest = way; }
          });
          memo.set(id, [id].concat(rest));
        }
        return memo.get(id);
      };
      let way = [];
      left.forEach(function (id) { if (longest(id).length > way.length) way = longest(id); });
      const c0 = depth.get(way[0]), c1 = depth.get(way[way.length - 1]);
      let row = 0;
      const busy = function () { for (let c = c0; c <= c1; c++) if (taken.has(row + ":" + c)) return true; return false; };
      while (busy()) row++;
      for (let c = c0; c <= c1; c++) taken.add(row + ":" + c);
      way.forEach(function (id) { cell.set(id, [depth.get(id), row]); left.delete(id); });
      across = Math.max(across, row + 1);
    }
    return { along: Math.max.apply(null, Array.from(depth.values())) + 1, across: across, cell: cell, inner: inner };
  }

  // An open frame in flow coordinates (u along the arrows, v across them), from its own corner. An arrow
  // from outside that ends at a card behind the first column runs beside the cards, not under them: the
  // space between two rows has a line for arrows that leave, one for arrows inside and one for those that enter.
  // enter(id, off) and leave(id, off) give the way between the edge of the frame and a card.
  const PAD = 14, HEAD = 38;
  function frameBox(cells, card, tb, into, outof) {
    const last = cells.along - 1, cell = cells.cell;
    const beside = Array.from(into).some(function (id) { return cell.get(id)[0] > 0; }) ||
      Array.from(outof).some(function (id) { return cell.get(id)[0] < last; }) ||
      cells.inner.some(function (e) { return cell.get(e.b)[0] !== cell.get(e.a)[0] + 1; });
    const gu = cells.inner.length ? 46 : beside ? 28 : 10, gv = beside ? 18 : 10;
    const u0 = tb ? HEAD : PAD, v0 = tb ? PAD : HEAD, at = new Map(), taken = new Set();
    cell.forEach(function (c, id) {
      at.set(id, { u: u0 + c[0] * (card.u + gu), v: v0 + c[1] * (card.v + gv) });
      taken.add(c.join());
    });
    const box = { u: u0 + PAD + cells.along * (card.u + gu) - gu, v: v0 + PAD + cells.across * (card.v + gv) - gv, at: at };
    const mid = function (id) { return at.get(id).v + card.v / 2; };
    const TIP = 14; // room for the head of an arrow before a card
    box.enter = function (id, off) {
      const p = at.get(id), v = mid(id) + off;
      if (!cell.get(id)[0]) return [[p.u - 1, v]];
      return [[p.u - TIP, p.v - 4], [p.u - TIP, v], [p.u - 1, v]];
    };
    box.leave = function (id, off) {
      const end = at.get(id).u + card.u, v = mid(id) + off, by = at.get(id).v + card.v + 4;
      return cell.get(id)[0] === last ? [[end, v]] : [[end, v], [end + 8, v], [end + 8, by]];
    };
    // A straight arrow meets the middle of a card, the others above or below it, on the side they come from.
    const straight = function (a, b) {
      let free = b[0] > a[0] && a[1] === b[1];
      for (let c = a[0] + 1; free && c < b[0]; c++) free = !taken.has(c + "," + a[1]);
      return free;
    };
    const met = new Map();
    box.inner = cells.inner.map(function (e) {
      const a = cell.get(e.a), b = cell.get(e.b), end = at.get(e.a).u + card.u, start = at.get(e.b).u;
      const va = mid(e.a), way = function (pts) { return { a: e.a, b: e.b, dep: e.dep, pts: pts }; };
      if (straight(a, b)) return way([[end, va], [start - 1, va]]);
      const beyond = b[0] !== a[0] + 1, side = beyond || a[1] < b[1] ? -1 : 1, key = side + " " + b.join(), k = (met.get(key) || 0) + 1;
      met.set(key, k);
      const off = side * Math.min(k * 11, card.v / 2 - 8), vb = mid(e.b) + off, turn = start - gu / 2 + off * 0.6;
      if (!beyond) return way([[end, va], [turn, va], [turn, vb], [start - 1, vb]]);
      const by = at.get(e.b).v - 9;
      return way([[end, va], [end + 11, va], [end + 11, by], [start - TIP - 5, by], [start - TIP - 5, vb], [start - 1, vb]]);
    });
    return box;
  }

  // What changes when a group becomes a graph of its own (fm TASK extract): the rule of extract.py for
  // showing it beforehand, checked by the same fixtures/extract-cases.json. The moved items, the
  // dependencies that go along, the frames the group comes after, the links across the border as
  // {a, b, stage} (a waits for b), the conflicts across it, the items somebody works on. cycle: the
  // chain [{id, frame}] when the subgraph would wait for itself, which fm refuses.
  function extractPlan(graph, gid) {
    const items = graph.items || [], inner = items.filter(function (it) { return it.group === gid; });
    const moved = new Set(inner.map(function (it) { return it.id; })), all = frames(graph);
    const shared = [], stricter = [], conflicts = [];
    let inside = 0;
    items.forEach(function (it) {
      (it.deps || []).forEach(function (d) {
        const link = { a: it.id, b: d.id, stage: d.stage == null ? null : d.stage };
        if (moved.has(it.id)) { if (moved.has(d.id)) inside++; else shared.push(link); } else if (moved.has(d.id)) stricter.push(link);
      });
    });
    (graph.conflicts || []).forEach(function (c) {
      if (moved.has(c.a) !== moved.has(c.b)) conflicts.push(moved.has(c.a) ? { a: c.a, b: c.b } : { a: c.b, b: c.a });
    });
    return { moved: inner, inside: inside, waves: all.has(gid) ? after(all.get(gid), all) : [], shared: shared, stricter: stricter,
      conflicts: conflicts, cycle: wayBack(items, moved, all),
      doing: inner.filter(function (it) { return ["doing", "review", "wait-me"].indexOf(it.status) >= 0; }) };
  }
  // The shortest way that leaves the moved items and comes back to them, over dependencies and frames.
  function wayBack(items, moved, all) {
    const byId = new Map(items.map(function (it) { return [it.id, it]; })), seen = new Set(), queue = [];
    const go = function (id, frame, from) {
      const key = (frame ? "f" : "i") + id;
      if (!seen.has(key) && (frame ? all : byId).has(id)) { seen.add(key); queue.push({ id: id, frame: frame, from: from }); }
    };
    items.forEach(function (it) {
      if (moved.has(it.id)) (it.deps || []).forEach(function (d) { if (!moved.has(d.id)) go(d.id, false, { id: it.id, frame: false, from: null }); });
    });
    for (let i = 0; i < queue.length; i++) {
      let at = queue[i];
      if (!at.frame && moved.has(at.id)) {
        const chain = [];
        for (; at; at = at.from) chain.unshift({ id: at.id, frame: at.frame });
        return chain;
      }
      if (at.frame) all.get(at.id).items.forEach(function (it) { go(it.id, false, at); });
      else {
        const it = byId.get(at.id);
        (it.deps || []).forEach(function (d) { go(d.id, false, at); });
        if (all.has(it.group)) after(all.get(it.group), all).forEach(function (id) { go(id, true, at); });
      }
    }
    return null;
  }

  const MOVE = {
    ru: {
      head: "Вынести в подграф", go: "Уйдут", to: "Куда", next: "новый граф рядом с этим",
      here: "Здесь", stand: "один пункт, его статус считается по подграфу",
      inside: (n) => ["Связи между ними: " + n, "Сохранятся как есть."],
      shared: ["Станут общими", "Их будет ждать весь подграф, а в нём самом их не видно."],
      stricter: ["Станут строже", "Будут ждать весь подграф."], conflicts: ["Конфликты", "Перейдут на пункт, который останется здесь."],
      doing: ["Сейчас в работе", "Старая команда ответит, в каком графе пункт теперь."],
      waits: (a, b) => a + " ждёт " + b, group: (name) => "группу «" + name + "»",
      stop: ["Вынести нельзя", "Подграф ждал бы сам себя."],
      ask: (title, key) => "Вынеси группу «" + title + "» графа" + (key && " " + key) + " в подграф. Сначала покажи мне, что изменится:",
      then: "Когда я соглашусь, вынеси:", last: "Потом скажи, какие сессии надо предупредить о новых командах."
    },
    en: {
      head: "Move to a subgraph", go: "Moves", to: "Where", next: "a new graph next to this one",
      here: "Stays", stand: "one item, its status follows the subgraph",
      inside: (n) => ["Dependencies between them: " + n, "They stay as they are."],
      shared: ["Become common", "The whole subgraph waits for them, and it does not show them."],
      stricter: ["Become stricter", "They wait for the whole subgraph."], conflicts: ["Conflicts", "They move to the item that stays here."],
      doing: ["In progress now", "The old command answers which graph the item is in now."],
      waits: (a, b) => a + " waits for " + b, group: (name) => "group \u201c" + name + "\u201d",
      stop: ["It cannot move", "The subgraph would wait for itself."],
      ask: (title, key) => "Move the group \u201c" + title + "\u201d of the graph" + (key && " " + key) + " to a subgraph. First show me what changes:",
      then: "When I agree, move it:", last: "Then tell me which sessions need to know about the new commands."
    }
  };
  // The card "Move to a subgraph" of a group: {head, title, facts: [[name, text]], parts: [{kind, title,
  // note, rows}], text}. kind: "ok", "warn" or "stop"; text is for an agent, "" when fm would refuse.
  // o: {graph, gid, lang, task}, task as in agentText.
  function extractCard(o) {
    const t = MOVE[o.lang] || MOVE.en, p = extractPlan(o.graph, o.gid), key = String((o.graph.task || {}).key || "");
    const titles = new Map((o.graph.groups || []).map(function (g) { return [g.id, g.title || g.id]; }));
    const title = titles.get(o.gid) || o.gid, stages = o.graph.stages || [], parts = [];
    const part = function (kind, words, rows) { parts.push({ kind: kind, title: words[0], note: words[1], rows: rows }); };
    const waits = function (l) { return t.waits(l.a, l.b + (l.stage === null ? "" : "@" + (stages[l.stage] || l.stage))); };
    if (p.cycle) {
      const name = function (n) { return n.frame ? t.group(titles.get(n.id)) : n.id; };
      part("stop", t.stop, p.cycle.slice(1).map(function (n, i) { return t.waits(name(p.cycle[i]), name(n)); }));
      return { head: t.head, title: title, facts: [], parts: parts, text: "" };
    }
    if (p.inside) part("ok", t.inside(p.inside), []);
    const common = p.shared.map(waits).concat(p.waves.map(function (id) { return t.waits(title, t.group(titles.get(id))); }));
    if (common.length) part("warn", t.shared, common);
    if (p.stricter.length) part("warn", t.stricter, p.stricter.map(waits));
    if (p.conflicts.length) part("warn", t.conflicts, p.conflicts.map(function (c) { return c.a + " / " + c.b; }));
    if (p.doing.length) part("warn", t.doing, [p.doing.map(function (it) { return it.id; }).join(", ")]);
    const fm = "  fm " + word(o.task || key || (TEXT[o.lang] || TEXT.en).folder) + " extract " + word(o.gid);
    return { head: t.head, title: title, parts: parts,
      facts: [[t.go, p.moved.map(function (it) { return it.id; }).join(", ")], [t.to, t.next], [t.here, t.stand]],
      text: [t.ask(title, key), fm + " --dry-run", t.then, fm, t.last].join("\n") };
  }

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
    const down = hs.filter(function (h) { return h.v1 > h.v0; }).sort(function (p, q) { return (q.v0 - p.v0) || (q.v1 - p.v1); });
    const upw = hs.filter(function (h) { return h.v1 < h.v0; }).sort(function (p, q) { return (p.v0 - q.v0) || (p.v1 - q.v1); });
    const a = down.concat(upw), b = upw.concat(down);
    const order = crossings(b) < crossings(a) ? b : a;
    order.forEach(function (h, i) { h.t = i; });
    return order.length;
  }

  // The outline of a box, clockwise from its top left corner.
  function outline(x, y, w, h) {
    const r = 12, X = x + w, Y = y + h, q = function (cx, cy, ex, ey) { return " Q" + cx + "," + cy + " " + ex + "," + ey; };
    return "M" + (x + r) + "," + y + " H" + (X - r) + q(X, y, X, y + r) + " V" + (Y - r) + q(X, Y, X - r, Y) +
      " H" + (x + r) + q(x, Y, x, Y - r) + " V" + (y + r) + q(x, y, x + r, y) + " Z";
  }

  // The words in the title row of a frame `width` px wide. What it waits for goes by name, else by
  // number, when that fits beside the title. o: {frame, waits: their names, width, phone, tr}.
  // Returns {title, note, tip, done}: done of its items are ready, tip has everything in full.
  function frameWords(o) {
    const f = o.frame, tr = o.tr, title = f.group.title || f.id;
    const done = f.items.filter(function (it) { return it.status === "done"; }).length, count = done + " / " + f.items.length;
    const big = o.phone ? 10 : 8, small = o.phone ? 8 : 6.8; // px a letter takes
    const full = tr.waitsFor + o.waits.join(", ");
    const waits = !o.waits.length ? "" : [full, tr.waitsMore(o.waits.length), ""].find(function (s) {
      return !s || (s.length + count.length + 6) * small + title.length * big < o.width;
    });
    const note = (waits ? waits + "  ·  " : "") + count;
    const most = Math.max(6, Math.floor((o.width - note.length * small - 12) / big));
    return { title: title.length > most ? title.slice(0, most - 1) + "…" : title, note: note, done: done,
      tip: title + " — " + count + (o.waits.length ? ", " + full : "") };
  }

  // Where everything in the graph stands. In:
  //   graph, lone (the items shown elsewhere), frames (from frames()), folded (Set of frame ids),
  //   met(dep), tb (top to bottom), sizes {card, small, row}: {w, h} on the screen of an item, of an
  //   item inside a frame and of a folded frame; fit: the same sizes the picture is fitted against.
  // Out, in screen coordinates:
  //   items: Map id -> {x, y, w, h, small}; frames: [{frame, folded, x, y, w, h, d}];
  //   edges: [{a, b, dep, met, kind, d, gate}], kind "item", "inner" (within a frame), "wave" (from frame
  //   a to frame b) or "extra" (an arrow two linked waves make needless); a or b is null for a folded
  //   frame; conflicts: [{conflict, d, x, y}]; w, h, fitW, fitH; routes: the arrows as points.
  // A frame of one item is drawn as that item, so it is in items and not in frames.
  function scene(o) {
    const TB = !!o.tb, graph = o.graph;
    const flow = function (size) { return TB ? { u: size.h, v: size.w } : { u: size.w, v: size.h }; };
    const xy = function (u, v) { return TB ? v + "," + u : u + "," + v; };
    const NG = TB ? 22 : 24, LS = 12, PORT = 16;
    // PRE leaves room before the first layer for conflict arcs. A gap between layers holds one track per
    // bent arrow, TS apart and M from the layers, so it grows with the arrows; never narrower than MINGAP.
    const PRE = 46, POST = 16, PV = 16, M = 18, TS = 12, MINGAP = TB ? 48 : 64;
    const card = flow(o.sizes.card), byId = new Map(graph.items.map(function (it) { return [it.id, it]; }));

    // The units of the layout: an item, or a frame with its items. An item and a group may have the
    // same id, so the keys differ.
    const units = [], unitOf = new Map(), frameUnit = new Map(), groupAt = new Map(), hidden = new Set(o.lone);
    (graph.groups || []).forEach(function (g, i) { if (g) groupAt.set(g.id, i); });
    const rank = function (id) { return groupAt.has(id) ? groupAt.get(id) : 1e6; };
    graph.items.forEach(function (it, i) {
      if (hidden.has(it)) return;
      const f = o.frames.get(it.group);
      if (f && f.items.length > 1) {
        if (!frameUnit.has(f.id)) {
          const u = { id: "f:" + f.id, frame: f, folded: o.folded.has(f.id), idx: i, group: rank(f.id), into: new Set(), outof: new Set() };
          units.push(u); frameUnit.set(f.id, u);
        }
        unitOf.set(it.id, frameUnit.get(f.id));
      } else {
        const u = { id: "i:" + it.id, it: it, idx: i, group: rank(it.group) };
        units.push(u); unitOf.set(it.id, u);
        if (f) frameUnit.set(f.id, u);
      }
    });
    // The waves a wave comes after, over any number of steps: an arrow between their items adds nothing.
    const named = new Map(), behind = new Map();
    o.frames.forEach(function (f, id) { named.set(id, after(f, o.frames)); });
    named.forEach(function (ids, id) {
      const seen = new Set(), todo = ids.slice();
      while (todo.length) { const x = todo.pop(); if (!seen.has(x)) { seen.add(x); todo.push.apply(todo, named.get(x)); } }
      behind.set(id, seen);
    });
    const edges = [], extra = [], merged = new Map();
    graph.items.forEach(function (it) {
      (it.deps || []).forEach(function (d) {
        if (!byId.has(d.id)) return;
        const a = unitOf.get(d.id), b = unitOf.get(it.id), fa = byId.get(d.id).group, fb = it.group;
        if (a === b) return; // inside one frame
        const e = { a: a, b: b, from: a.folded ? null : d.id, to: b.folded ? null : it.id, dep: d, met: !!o.met(d), kind: "item" };
        if (o.frames.has(fa) && o.frames.has(fb) && behind.get(fb).has(fa)) { if (!a.folded && !b.folded) extra.push(e); return; }
        if (a.folded || b.folded) { // the arrows of the items inside become one
          const key = JSON.stringify([a.id, e.from, b.id, e.to]), same = merged.get(key);
          if (same) { same.met = same.met && e.met; same.dep = null; return; }
          merged.set(key, e);
        }
        if (a.frame && !a.folded) a.outof.add(d.id);
        if (b.frame && !b.folded) b.into.add(it.id);
        edges.push(e);
      });
    });
    o.frames.forEach(function (f) {
      const ids = named.get(f.id);
      ids.forEach(function (id) {
        const a = frameUnit.get(id), b = frameUnit.get(f.id);
        // A wave may name all the waves before it. The arrow from the last of them says it, unless that
        // one is closed and an earlier one is not.
        const said = ids.some(function (x) {
          const loop = behind.get(id).has(x) || behind.get(x).has(f.id); // then each would leave it to the other
          return !loop && behind.get(x).has(id) && (o.frames.get(id).closed || !o.frames.get(x).closed);
        });
        if (a !== b && !said) edges.push({ a: a, b: b, from: id, to: f.id, dep: null, met: o.frames.get(id).closed, kind: "wave" });
      });
    });

    // Layers by the depth of the links. Two items of a frame can have an item outside between them, and
    // the hub does not refuse dependency cycles: then an arrow has to run backwards. Layers left empty
    // are closed up.
    const prev = new Map(units.map(function (u) { return [u, []]; }));
    edges.forEach(function (e) { prev.get(e.b).push(e.a); });
    const depthOf = function (u) {
      if (u.depth == null && !u.open) {
        u.open = true;
        const before = prev.get(u);
        u.depth = before.length ? 1 + Math.max.apply(null, before.map(depthOf)) : 0;
      }
      return u.depth || 0;
    };
    units.forEach(depthOf);
    const used = Array.from(new Set(units.map(function (u) { return u.depth; }))).sort(function (a, b) { return a - b; });
    const L = used.map(function () { return []; });
    units.forEach(function (u) { u.depth = used.indexOf(u.depth); L[u.depth].push(u); });

    // Each layer holds units plus one narrow lane per arrow that skips that layer, so long arrows run between
    // units, never under them.
    const up = Object.create(null), dn = Object.create(null), ins = Object.create(null), outs = Object.create(null);
    const push = function (table, key, value) { (table[key] = table[key] || []).push(value); };
    edges.forEach(function (e, k) {
      let from = e.a.id;
      e.lanes = []; e.inOff = e.outOff = 0; e.back = e.a.depth >= e.b.depth;
      push(outs, e.a.id, e); push(ins, e.b.id, e);
      if (e.back) return;
      const link = function (to) { push(dn, from, to); push(up, to, from); from = to; };
      for (let l = e.a.depth + 1; l < e.b.depth; l++) {
        const lane = "~" + k + "@" + l;
        L[l].push({ id: lane, lane: true, idx: 1e6 + L[l].length });
        e.lanes.push(lane); link(lane);
      }
      link(e.b.id);
    });
    units.forEach(function (u) { if (u.frame && !u.folded) u.cells = frameCells(u.frame.items, u.into, TB); });
    const measure = function (sizes) {
      const one = flow(sizes.card), small = flow(sizes.small), row = flow(sizes.row), of = Object.create(null);
      units.forEach(function (u) {
        const n = Math.max((ins[u.id] || []).length, (outs[u.id] || []).length), ports = (n - 1) * PORT + 24;
        if (u.cells) of[u.id] = u.box = frameBox(u.cells, small, TB, u.into, u.outof);
        else of[u.id] = u.frame ? { u: row.u, v: Math.max(row.v, ports) } : { u: one.u, v: Math.max(one.v, ports) };
      });
      return of;
    };
    const spanOf = function (layer, size) {
      return layer.reduce(function (sum, x) { return sum + (x.lane ? LS : size[x.id].v); }, 0) + NG * Math.max(0, layer.length - 1);
    };
    const widest = function (size) { return Math.max.apply(null, L.map(function (layer) { return spanOf(layer, size); }).concat(0)); };
    const longest = function (size) {
      return L.map(function (layer) { return Math.max.apply(null, layer.map(function (x) { return x.lane ? 0 : size[x.id].u; })); });
    };
    const fit = o.fit && L.length ? measure(o.fit) : null; // before `size`: both leave a box on the frames
    const size = measure(o.sizes), maxSpan = widest(size), LW = longest(size);
    const pos = Object.create(null), center = Object.create(null);
    const place = function (layer) {
      let c = PV + (maxSpan - spanOf(layer, size)) / 2;
      layer.forEach(function (x) { const s = x.lane ? LS : size[x.id].v; pos[x.id] = c; center[x.id] = c + s / 2; c += s + NG; });
    };

    // Order inside layers: layer 0 by group, then down / up / down passes by the mean position of neighbours
    // in the adjacent layer.
    const mean = function (ids, dflt) {
      const v = (ids || []).filter(function (id) { return center[id] != null; }).map(function (id) { return center[id]; });
      return v.length ? v.reduce(function (s, x) { return s + x; }, 0) / v.length : dflt;
    };
    const sortBy = function (layer, nb) {
      layer.forEach(function (x) { x.bary = mean(nb[x.id], center[x.id] != null ? center[x.id] : Infinity); });
      layer.sort(function (a, b) { return (a.bary - b.bary) || (a.idx - b.idx); });
    };
    const sweep = function () {
      L.forEach(function (layer, li) { if (li > 0) sortBy(layer, up); place(layer); });
      for (let li = L.length - 2; li >= 0; li--) { sortBy(L[li], dn); place(L[li]); }
      L.forEach(function (layer, li) { if (li > 0) sortBy(layer, up); place(layer); });
    };
    // Then fewer crossings. The order decides how many arrows between two neighbouring layers must cross:
    // a pair crosses when its ends come in opposite orders. Each layer is improved by moving one node at a
    // time to its best place. That gets stuck where a better order needs several nodes to move at once (a
    // node with many inputs and all of its sources), so it restarts from shuffled orders and keeps the best.
    // The shuffle is seeded and the number of restarts fixed, so the same data always gets the same picture;
    // the time limit only guards very big graphs.
    const at = Object.create(null);
    const index = function (layer) { layer.forEach(function (x, i) { at[x.id] = i; }); };
    // The arrows of a gap in the order of their starts: each crosses those before it that end further on.
    // `ends` is a Fenwick tree over the places of the next layer, so a gap full of arrows is quick too.
    const gapCross = function (g) {
      const n = L[g + 1].length, ends = new Int32Array(n + 1);
      let all = 0, crossed = 0;
      L[g].forEach(function (x) {
        const to = dn[x.id] || [];
        to.forEach(function (y) {
          let before = 0;
          for (let i = at[y] + 1; i > 0; i -= i & -i) before += ends[i];
          crossed += all - before;
        });
        to.forEach(function (y) { for (let i = at[y] + 1; i <= n; i += i & -i) ends[i]++; });
        all += to.length;
      });
      return crossed;
    };
    const t0 = Date.now(), late = function () { return Date.now() - t0 > 400; };
    const improve = function () {
      L.forEach(index);
      let cur = 0;
      for (let g = 0; g + 1 < L.length; g++) cur += gapCross(g);
      for (let better = true; better && cur > 0 && !late();) {
        better = false;
        L.forEach(function (layer, l) {
          const local = function () { return (l > 0 ? gapCross(l - 1) : 0) + (l + 1 < L.length ? gapCross(l) : 0); };
          for (let i = 0; i < layer.length && !late(); i++) {
            const base = local(), x = layer.splice(i, 1)[0];
            let bestJ = i, bestC = base;
            for (let j = 0; j <= layer.length && !late(); j++) {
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
    if (L.length) L[0].sort(function (a, b) { return (a.group - b.group) || (a.idx - b.idx); });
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
    L.forEach(place);

    // Routes for this order: ports, one track per bent hop, gap widths, layer positions. An arrow is a
    // chain of hops, one per gap; a hop that changes v bends on its own track in the gap.
    const spread = function (list, keyFn, prop, room, most) {
      list.sort(function (p, q) { return keyFn(p) - keyFn(q); });
      const n = list.length, step = n > 1 ? Math.min(most, (room - 12) / (n - 1)) : 0;
      list.forEach(function (e, i) { e[prop] = (i - (n - 1) / 2) * step; });
    };
    // Arrows share the side of a card or of a folded frame. On an open frame the arrows of the waves
    // meet it at its title, the others end at the cards inside.
    const ports = function (table, end, other, lane, prop) {
      units.forEach(function (u) {
        const list = table[u.id]; if (!list) return;
        const key = function (e) { return center[e.lanes.length ? e.lanes[lane(e)] : e[other].id]; };
        if (!u.cells) { spread(list, key, prop, size[u.id].v, TB ? 34 : PORT); return; }
        spread(list.filter(function (e) { return e.kind === "wave"; }), key, prop, HEAD, 9);
        const inCell = new Map();
        list.forEach(function (e) { if (e.kind !== "wave") inCell.set(e[end], (inCell.get(e[end]) || []).concat(e)); });
        inCell.forEach(function (l) { spread(l, key, prop, flow(o.sizes.small).v, 12); });
      });
    };
    ports(ins, "to", "a", function (e) { return e.lanes.length - 1; }, "inOff");
    ports(outs, "from", "b", function () { return 0; }, "outOff");
    // The way of an arrow inside the unit at one of its ends, in coordinates of the whole picture but
    // for u, which counts from the unit: [[u, v], …] from the card to the edge, or from the edge to it.
    const inUnit = function (u, id, off, side) {
      if (!u.cells) return [[side === "leave" ? size[u.id].u : -1, center[u.id] + off]];
      const v = pos[u.id];
      if (id == null) {
        const busy = u.into.size || u.outof.size;
        return [[side === "leave" ? u.box.u : -1, v + (TB ? u.box.v / 2 + (busy ? 36 : 0) : HEAD / 2) + off]];
      }
      return u.box[side](id, off).map(function (p) { return [p[0], v + p[1]]; });
    };
    const gaps = L.map(function () { return []; });
    let backs = 0;
    edges.forEach(function (e) {
      const wave = e.kind === "wave";
      e.head = inUnit(e.a, wave ? null : e.from, e.outOff, "leave");
      e.tail = inUnit(e.b, wave ? null : e.to, e.inOff, "enter");
      const v0 = e.head[e.head.length - 1][1], v1 = e.tail[0][1];
      if (e.back) { e.way = backs++; e.v0 = v0; e.v1 = v1; return; }
      e.pts = [{ l: e.a.depth, v: v0 }]
        .concat(e.lanes.map(function (id, i) { return { l: e.a.depth + 1 + i, v: center[id], lane: true }; }))
        .concat([{ l: e.b.depth, v: v1 }]);
      e.hops = [];
      for (let i = 0; i + 1 < e.pts.length; i++) {
        const h = { g: e.pts[i].l, v0: e.pts[i].v, v1: e.pts[i + 1].v, t: -1 };
        e.hops.push(h); gaps[h.g].push(h);
      }
    });
    const gapN = gaps.map(function (hs) { return orderTracks(hs.filter(function (h) { return Math.abs(h.v1 - h.v0) > 0.5; })); });
    const gapW = gapN.map(function (n) { return Math.max(MINGAP, 2 * M + (n - 1) * TS); }), U = [PRE];
    for (let l = 1; l < L.length; l++) U[l] = U[l - 1] + LW[l - 1] + gapW[l - 1];
    const trackU = function (g, t) { return U[g] + LW[g] + (gapW[g] - (gapN[g] - 1) * TS) / 2 + t * TS; };
    const below = PV + maxSpan + 12; // arrows that run backwards go under all the layers
    edges.forEach(function (e) {
      const u0 = U[e.a.depth], u1 = U[e.b.depth], pts = e.head.map(function (p) { return [u0 + p[0], p[1]]; });
      if (e.back) {
        const way = below + e.way * 10, out = u0 + LW[e.a.depth] + 9;
        pts.push([out, e.v0], [out, way], [u1 - 10, way], [u1 - 10, e.v1]);
      } else {
        e.hops.forEach(function (h, i) {
          const next = e.pts[i + 1];
          if (h.t >= 0) { const tu = trackU(h.g, h.t); pts.push([tu, h.v0], [tu, h.v1]); }
          if (next.lane) pts.push([U[next.l], h.v1], [U[next.l] + LW[next.l], next.v]);
        });
      }
      e.route = pts.concat(e.tail.map(function (p) { return [u1 + p[0], p[1]]; }));
    });

    // What the page draws.
    const items = new Map(), out = { items: items, frames: [], edges: [], conflicts: [], routes: [] };
    const inFlow = new Map();
    const box = function (u, v, s) { return TB ? { x: v, y: u, w: s.v, h: s.u } : { x: u, y: v, w: s.u, h: s.v }; };
    const put = function (id, u, v, s, small) {
      inFlow.set(id, { u: u, v: v, lu: s.u, lv: s.v, bend: small ? 22 : 40 });
      items.set(id, Object.assign(box(u, v, s), { small: small }));
    };
    const show = function (e, pts, kind) {
      out.routes.push(pts);
      out.edges.push({ a: e.from == null ? null : e.from, b: e.to == null ? null : e.to, dep: e.dep, met: e.met, kind: kind, d: ortho(pts, xy, 6),
        gate: kind === "wave" && !e.met ? "M" + xy(pts[0][0] + 12, pts[0][1] - 9) + " L" + xy(pts[0][0] + 12, pts[0][1] + 9) : null });
    };
    units.forEach(function (u) {
      const u0 = U[u.depth], v0 = pos[u.id];
      if (u.it) { put(u.it.id, u0, v0, size[u.id], false); return; }
      const at = box(u0, v0, size[u.id]);
      out.frames.push(Object.assign(at, { frame: u.frame, folded: u.folded, d: outline(at.x, at.y, at.w, at.h) }));
      if (u.folded) return;
      u.frame.items.forEach(function (it) { const p = u.box.at.get(it.id); put(it.id, u0 + p.u, v0 + p.v, flow(o.sizes.small), true); });
    });
    edges.forEach(function (e) { show(e, e.route, e.kind); });
    units.forEach(function (u) {
      if (u.cells) u.box.inner.forEach(function (e) {
        show({ from: e.a, to: e.b, dep: e.dep, met: !!o.met(e.dep) }, e.pts.map(function (p) { return [U[u.depth] + p[0], pos[u.id] + p[1]]; }), "inner");
      });
    });
    extra.forEach(function (e) {
      const a = inFlow.get(e.from), b = inFlow.get(e.to), u0 = a.u + a.lu, u1 = b.u - 1, bend = Math.max(40, (u1 - u0) / 3);
      out.edges.push({ a: e.from, b: e.to, dep: e.dep, met: e.met, kind: "extra", gate: null,
        d: "M" + xy(u0, a.v + a.lv / 2) + " C" + xy(u0 + bend, a.v + a.lv / 2) + " " + xy(u1 - bend, b.v + b.lv / 2) + " " + xy(u1, b.v + b.lv / 2) });
    });
    (graph.conflicts || []).forEach(function (c) {
      const a = inFlow.get(c.a), b = inFlow.get(c.b); if (!a || !b) return;
      const f = a.u < b.u ? a : b, g = f === a ? b : a, mark = function (u, v) { return TB ? { x: v - 6, y: u + 4 } : { x: u - 6, y: v + 4 }; };
      let d, m;
      if (f.u + f.lu <= g.u) {
        // One after the other: a straight line between the facing sides of the two boxes, the mark in the
        // middle. Its ends sit near the ends of those sides, clear of the arrow ports in the middle.
        const E = TB ? 8 : 5, dv = g.v - f.v, upw = dv < 0, fv = upw ? E : f.lv - E;
        const gv = Math.abs(dv) < Math.min(f.lv, g.lv) ? Math.min(fv, g.lv - E) : (upw ? g.lv - E : E);
        const s = [f.u + f.lu, f.v + fv], t = [g.u, g.v + gv];
        d = "M" + xy(s[0], s[1]) + " L" + xy(t[0], t[1]);
        m = mark((s[0] + t[0]) / 2, (s[1] + t[1]) / 2);
      } else {
        // Side by side: an arc on the near side, outside the boxes.
        const va = a.v + a.lv / 2, vb = b.v + b.lv / 2, near = f.u - Math.min(a.bend, b.bend);
        d = "M" + xy(a.u, va) + " C" + xy(near, va) + " " + xy(near, vb) + " " + xy(b.u, vb);
        m = mark(f.u - (f.u - near) * 0.75, (va + vb) / 2);
      }
      out.conflicts.push(Object.assign({ conflict: c, d: d }, m));
    });
    const under = backs ? backs * 10 + 6 : 0;
    const lu = L.length ? U[L.length - 1] + LW[L.length - 1] + POST : 0, lv = L.length ? maxSpan + 2 * PV + under : 0;
    const wide = fit ? lu + longest(fit).reduce(function (s, x, i) { return s + x - LW[i]; }, 0) : lu;
    const high = fit ? widest(fit) + 2 * PV + under : lv;
    out.w = TB ? lv : lu; out.h = TB ? lu : lv; out.fitW = TB ? high : wide; out.fitH = TB ? wide : high;
    return out;
  }

  window.fmGraph = { linkInfo: linkInfo, linkInfos: linkInfos, agentText: agentText, loneItems: loneItems,
    frames: frames, frameState: frameState, frameWords: frameWords, extractPlan: extractPlan, extractCard: extractCard, scene: scene };
})();
