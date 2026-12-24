// Rules the two graph pages share. The hub's page loads this file; the local page is one file that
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
      met: " (готово)", unmet: " (ещё не готово)", conflict: "Конфликт с ", wait: "Открытый вопрос: ",
      keep: "Отмечай ход в графе:", start: "начал:", next: "закончил этап:", opened: "открыл PR:",
      ask: "нужен мой ответ:", done: "готово:", url: "ССЫЛКА", question: "вопрос",
      answered: " (ответ уже есть в хабе)", folder: "ПАПКА_ЗАДАЧИ"
    },
    en: {
      take: (id, key, title) => "Take item " + id + " of the graph" + (key && " " + key) + ": " + title,
      task: "Task", pr: "PR", link: "Link", todo: "What to do:", deps: "Depends on: ",
      met: " (ready)", unmet: " (not ready yet)", conflict: "Conflict with ", wait: "Open question: ",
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

  // The items nothing is linked to: no dependency either way and no live conflict. They need no
  // place in the layers of the graph and are shown together, what needs a person first.
  // A single one stays where it is. Uses the `state` and `idx` the page has set on the items.
  const RANK = ["wait-me", "doing", "review", "ready", "blocked", "done"];
  function loneItems(graph, isLive) {
    const linked = new Set();
    graph.items.forEach(function (it) {
      (it.deps || []).forEach(function (d) { linked.add(d.id); linked.add(it.id); });
    });
    (graph.conflicts || []).filter(isLive).forEach(function (c) { linked.add(c.a); linked.add(c.b); });
    const lone = graph.items.filter(function (it) { return !linked.has(it.id); });
    if (lone.length < 2) return [];
    return lone.sort(function (a, b) { return RANK.indexOf(a.state) - RANK.indexOf(b.state) || a.idx - b.idx; });
  }

  window.fmGraph = { linkInfo: linkInfo, linkInfos: linkInfos, agentText: agentText, loneItems: loneItems };
})();
