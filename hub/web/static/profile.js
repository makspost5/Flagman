// The same account menu on the hub's pages. Preferences stay in this browser.
"use strict";
(function () {
  // Where the hub's pages live: "" on the hub; a copy served under a folder (the live demo)
  // sets data-root on <html>.
  const ROOT = document.documentElement.dataset.root || "";
  const root = document.documentElement;
  const system = matchMedia("(prefers-color-scheme: dark)");
  const read = function (key) { try { return localStorage.getItem(key); } catch (e) { return null; } };
  const save = function (key, value) { try { localStorage.setItem(key, value); } catch (e) { /* private browsing */ } };
  const browser = /^ru\b/i.test(navigator.language) ? "ru" : "en";

  function element(tag, text, cls) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    if (cls) node.className = cls;
    return node;
  }
  function link(path, text) {
    const a = element("a", text);
    a.href = path;
    return a;
  }

  // Covers the settings menu and the sign-out form on the sign-in page.
  document.addEventListener("submit", function (e) {
    if (e.target.getAttribute("action") !== ROOT + "/auth/signout") return;
    try {
      sessionStorage.removeItem("fm-catalog-v1");
      for (const key of Object.keys(sessionStorage)) {
        if (key.startsWith("fm-draft-")) sessionStorage.removeItem(key);
      }
    } catch (e) { /* storage disabled */ }
  });

  const defaults = { contrast: "normal", palette: "standard", font: "m", cards: "m", arrows: "normal", fill: "normal" };
  const sections = [
    ["contrast", ["soft", "normal", "high"], ["Контраст", "Мягкий", "Обычный", "Высокий"], ["Contrast", "Soft", "Normal", "High"]],
    ["palette", ["standard", "muted", "cvd"], ["Гамма", "Стандарт", "Сдержанная", "Сине-жёлтая"], ["Palette", "Standard", "Muted", "Blue–yellow"]],
    ["font", ["s", "m", "l"], ["Шрифт", "Мелкий", "Средний", "Крупный"], ["Font size", "Small", "Medium", "Large"]],
    ["cards", ["s", "m", "l"], ["Карточки", "Малые", "Средние", "Большие"], ["Cards", "Small", "Medium", "Large"]],
    ["arrows", ["thin", "normal", "thick"], ["Стрелки", "Тонкие", "Обычные", "Толстые"], ["Arrows", "Thin", "Normal", "Thick"]],
    ["fill", ["brief", "normal", "full"], ["Наполнение", "Кратко", "Обычно", "Подробно"], ["Card details", "Brief", "Normal", "Full"]]
  ];
  // A choice this version does not know falls back to its default; the others stay.
  function parseView(raw) {
    let v;
    try { v = JSON.parse(raw); } catch (e) { v = null; }
    const view = { ...defaults };
    for (const [key, values] of sections) {
      if (v && values.includes(v[key])) view[key] = v[key];
    }
    return view;
  }

  // Fonts come from the stylesheet, so card sizes and line breaks follow what is on screen.
  const pen = document.createElement("canvas").getContext("2d");
  let probe;
  function cardFonts(cards) {
    if (!probe) {
      const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
      svg.setAttribute("class", "diagram");
      for (const cls of ["ntitle", "nsummary", "nmeta nstate"]) {
        svg.append(document.createElementNS(svg.namespaceURI, "text"));
        svg.lastChild.setAttribute("class", cls);
      }
      probe = element("div", "", "fontProbe");
      probe.append(svg);
      document.body.append(probe);
    }
    probe.dataset.cards = cards;
    return Array.from(probe.firstChild.children, function (text) {
      const style = getComputedStyle(text);
      return { size: parseFloat(style.fontSize), font: style.fontWeight + " " + style.fontSize + " " + style.fontFamily };
    });
  }

  // Measures status labels without a layout, also while the graph is hidden.
  window.fmLabelWidth = function (cards) {
    const font = cardFonts(cards)[2].font;
    return function (text) { pen.font = font; return pen.measureText(text).width; };
  };

  // The size of a card and the baselines of its text, shared by the graph and the preview.
  // cards: the current choice, or "l" to compare with the largest card. fill: how much a card
  // shows, or "lone" for an item nothing is linked to: two lines of title and no bottom row.
  window.fmCard = function (cards, fill, vertical) {
    const delta = cards === "s" ? -1 : cards === "l" ? 1 : 0;
    const large = cards === "l", full = fill === "full", lone = fill === "lone", brief = lone || fill === "brief";
    const [title, note] = cardFonts(cards);
    const count = lone ? 2 : (full ? 2 : 1) + (large ? 1 : 0), step = title.size * 1.25;
    const width = vertical ? 194 + 34 * delta : 212 + 36 * delta;
    const top = Math.round(note.size + 7);
    const foot = brief ? 7 : 14 + note.size * .75; // the row of stages and status under the title
    // Larger type needs a taller card, or the lines run into each other.
    const height = Math.max(78 + 14 * delta + (brief ? -18 : full ? 18 : 0), Math.ceil(top + 4 + count * step + foot));

    // The title first; on a large card the lines left over take the item's summary.
    function lines(titleText, summary, boxHeight) {
      const out = [], limit = width - 24;
      function wrap(text, cls, font) {
        pen.font = font;
        const fits = t => pen.measureText(t).width <= limit;
        let chars = Array.from(String(text || "").trim().replace(/\s+/g, " ").slice(0, 400));
        while (chars.length && out.length < count) {
          const last = out.length === count - 1;
          if (fits(chars.join(""))) { out.push({ cls, text: chars.join("") }); return; }
          let lo = 1, hi = chars.length;
          while (lo < hi) {
            const mid = (lo + hi + 1) >> 1;
            if (fits(chars.slice(0, mid).join("") + (last ? "…" : ""))) lo = mid; else hi = mid - 1;
          }
          const space = last || chars[lo] === " " ? -1 : chars.lastIndexOf(" ", lo);
          const cut = space > 0 ? space : lo;
          out.push({ cls, text: chars.slice(0, cut).join("").trimEnd() + (last ? "…" : "") });
          chars = chars.slice(chars[cut] === " " ? cut + 1 : cut);
        }
      }
      wrap(titleText, "ntitle", title.font);
      if (large && !brief) wrap(summary, "nsummary", note.font);
      const free = boxHeight - foot - top - 4 - out.length * step;
      out.forEach((line, i) => { line.y = top + 4 + free / 2 + (i + .78) * step; });
      return out;
    }
    return { width, height, top, lines };
  };

  // The markers take less room on a small card and next to a status with its time.
  window.fmStageStep = (width, count, full) => Math.min(12, width * (full || width < 180 ? .25 : .36) / count);

  function drawSample(svg, view) {
    const ru = root.lang === "ru";
    const card = window.fmCard(view.cards, view.fill, false), { width, height } = card;
    const x = (368 - width) / 2, y = (140 - height) / 2;
    const room = Math.max(140, height + 12); // the tallest card on a phone
    svg.setAttribute("viewBox", "0 " + (140 - room) / 2 + " 368 " + room);
    svg.replaceChildren();
    function add(tag, cls, attrs, text) {
      const node = document.createElementNS(svg.namespaceURI, tag);
      node.setAttribute("class", cls);
      for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
      if (text) node.textContent = text;
      svg.append(node);
      return node;
    }
    function arrow(from, to, kind) {
      add("path", "edge " + kind, { d: "M" + from + " 70 H" + (to - 5) });
      add("path", "head " + kind, { d: "M" + to + " 70 l-8 -5 v10 z" });
    }
    add("circle", "sampleDone", { cx: 23, cy: 70, r: 11 });
    add("path", "sampleTick", { d: "M18 70 l4 4 7 -8" });
    arrow(34, x - 2, "met");
    arrow(x + width + 1, 333, "unmet");
    add("circle", "sampleWait", { cx: 345, cy: 70, r: 10 });
    add("rect", "box", { x, y, width, height, rx: 8 });
    add("rect", "tint", { x, y, width, height, rx: 8 });
    function label(cls, line, text, right, limit) {
      const node = add("text", cls, { x: right ? x + width - 12 : x + 12, y: line, "text-anchor": right ? "end" : "start" }, text);
      if (node.getComputedTextLength() > limit) {
        node.setAttribute("textLength", limit);
        node.setAttribute("lengthAdjust", "spacingAndGlyphs");
      }
    }
    const full = view.fill === "full", brief = view.fill === "brief";
    const top = y + card.top;
    label("nid", top, "B2", false, width * .4);
    const title = ru ? "Проверка заказа перед отправкой" : "Check the order before shipping";
    const summary = ru ? "Адрес подтверждён" : "Address confirmed";
    for (const line of card.lines(title, summary, height)) {
      label(line.cls, y + line.y, line.text, false, width - 24);
    }
    if (brief) return;
    label("nmeta", top, "web · 02", true, width * .48);
    const step = window.fmStageStep(width, 5, full);
    for (let i = 0; i < 5; i++) {
      add("rect", i < 2 ? "sd on" : "sd", { x: x + 12 + i * step, y: y + height - 16, width: step * .78, height: 4, rx: 2 });
    }
    const status = (ru ? "В работе" : "In progress") + (full ? (ru ? " · 2 ч" : " · 2 h") : "");
    label("nmeta nstate", y + height - 11, status, true, width - 32 - 5 * step);
  }

  // mode.snapshot: a snapshot page (snapshot.js) has no account; the menu keeps the language
  // and the appearance only.
  window.setupProfile = function (me, onLanguage, mode) {
    const snapshot = !!(mode && mode.snapshot);
    const langKey = "fm-lang:" + me.id;
    const themeKey = "fm-theme:" + me.id;
    const trigger = document.getElementById("profile");
    const dialog = element("dialog", "", "preferences");
    dialog.id = "preferences";
    dialog.setAttribute("aria-labelledby", "profileTitle");
    const heading = element("h2");
    heading.id = "profileTitle";
    const close = element("button", "×", "profileClose");
    close.addEventListener("click", function () { dialog.close(); });
    const langLabel = element("span"), themeLabel = element("span");
    const langs = element("div", "", "choices"), themes = element("div", "", "choices");
    function option(group, value, choose) {
      const button = element("button", value);
      button.addEventListener("click", function () { choose(value); });
      group.append(button);
      return button;
    }
    langLabel.id = "languageLabel";
    themeLabel.id = "themeLabel";
    langs.setAttribute("role", "group");
    langs.setAttribute("aria-labelledby", langLabel.id);
    themes.setAttribute("role", "group");
    themes.setAttribute("aria-labelledby", themeLabel.id);
    const name = element("div", "", "profileName");
    name.append(element("strong", me.name || me.login), element("span", "@" + me.login));
    const tokens = link(ROOT + "/tokens"), device = link(ROOT + "/device");
    const form = element("form");
    form.method = "post";
    form.setAttribute("action", ROOT + "/auth/signout");
    const out = element("button");
    out.type = "submit";
    form.append(out);
    const viewKey = "fm-view:" + me.id;
    let current = defaults;
    window.fmView = () => ({ ...current });
    const main = element("div", "", "profileMain");
    const open = element("button", "", "openAppearance");
    const back = element("button", "←", "backProfile");
    const appearance = element("div", "", "appearance");
    const preview = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    preview.setAttribute("class", "diagram viewSample");
    preview.setAttribute("aria-hidden", "true");
    const options = element("div", "", "appearanceOptions");
    const panel = element("section", "", "graphView");
    const header = element("div", "", "viewHeader");
    const title = element("h3"), reset = element("button", "", "resetView");
    header.append(title, reset);
    panel.append(header);
    const rows = sections.map(function ([key, values, ru, en]) {
      const label = element("span"), group = element("div", "", "choices");
      label.id = "view-" + key;
      group.dataset.viewKey = key;
      group.setAttribute("role", "group");
      group.setAttribute("aria-labelledby", label.id);
      const buttons = values.map(function (value) {
        const button = option(group, value, function () {
          const next = { ...current, [key]: value };
          save(viewKey, JSON.stringify(next));
          applyView(next);
        });
        button.value = value;
        return button;
      });
      panel.append(label, group);
      return { key, label, buttons, ru, en };
    });
    function applyView(next) {
      current = next;
      for (const row of rows) {
        const value = next[row.key];
        root.dataset[row.key === "font" ? "gfont" : row.key] = value;
        row.buttons.forEach(b => b.setAttribute("aria-pressed", String(b.value === value)));
      }
      if (dialog.open && !appearance.hidden) drawSample(preview, current);
      window.dispatchEvent(new CustomEvent("fm-view", { detail: window.fmView() }));
    }
    reset.addEventListener("click", function () {
      try { localStorage.removeItem(viewKey); } catch (e) { /* private browsing */ }
      applyView(defaults);
    });
    const bar = element("div", "", "profileBar");
    bar.append(back, heading, close);
    if (snapshot) main.append(langLabel, langs, open);
    else main.append(name, langLabel, langs, open, tokens, device, form);
    options.append(themeLabel, themes, panel);
    appearance.append(preview, options);
    dialog.append(bar, main, appearance);
    function showAppearance(show) {
      main.hidden = show;
      appearance.hidden = back.hidden = !show;
      dialog.classList.toggle("editing", show);
      heading.textContent = show ? open.textContent : trigger.title;
      dialog.scrollTop = options.scrollTop = 0;
      if (show) drawSample(preview, current);
    }
    open.addEventListener("click", function () { showAppearance(true); back.focus(); });
    back.addEventListener("click", function () { showAppearance(false); open.focus(); });
    window.addEventListener("resize", function () {
      if (dialog.open && !appearance.hidden) drawSample(preview, current);
    });
    document.body.append(dialog);
    trigger.hidden = false;
    trigger.textContent = snapshot ? "Aa" : Array.from((me.name || "").trim() || me.login || "?")[0].toUpperCase();
    trigger.addEventListener("click", function () { showAppearance(false); dialog.showModal(); });

    const language = function (v) { save(langKey, v); paint(v); };
    const ruButton = option(langs, "ru", language), enButton = option(langs, "en", language);
    ruButton.lang = "ru";
    enButton.lang = "en";
    ruButton.textContent = "Русский";
    enButton.textContent = "English";
    const theme = function (v) { save(themeKey, v); paintTheme(v); };
    const light = option(themes, "light", theme), dark = option(themes, "dark", theme);
    function paintTheme(v) {
      const isDark = v === "dark" || (v !== "light" && system.matches);
      root.dataset.theme = isDark ? "dark" : "light";
      light.setAttribute("aria-pressed", String(!isDark));
      dark.setAttribute("aria-pressed", String(isDark));
    }
    function paint(v) {
      const lang = v === "ru" || v === "en" ? v : browser;
      const ru = lang === "ru";
      root.lang = lang;
      trigger.title = ru ? "Настройки пользователя" : "User settings";
      open.textContent = ru ? "Внешний вид" : "Appearance";
      back.setAttribute("aria-label", ru ? "Назад" : "Back");
      heading.textContent = dialog.open && !appearance.hidden ? open.textContent : trigger.title;
      trigger.setAttribute("aria-label", trigger.title);
      close.setAttribute("aria-label", ru ? "Закрыть" : "Close");
      langLabel.textContent = ru ? "Язык интерфейса" : "Language";
      themeLabel.textContent = ru ? "Тема" : "Theme";
      light.textContent = ru ? "Светлое" : "Light";
      dark.textContent = ru ? "Тёмное" : "Dark";
      ruButton.setAttribute("aria-pressed", String(ru));
      enButton.setAttribute("aria-pressed", String(!ru));
      tokens.textContent = ru ? "Мои входы fm" : "My fm sign-ins";
      device.textContent = ru ? "Подключить устройство" : "Connect a device";
      out.textContent = ru ? "Выйти" : "Sign out";
      title.textContent = ru ? "Вид графа" : "Graph view";
      reset.textContent = ru ? "Сбросить" : "Reset";
      for (const row of rows) {
        const labels = ru ? row.ru : row.en;
        row.label.textContent = labels[0];
        row.buttons.forEach((b, i) => { b.textContent = labels[i + 1]; });
      }
      if (dialog.open && !appearance.hidden) drawSample(preview, current);
      onLanguage(lang);
    }
    function sync() {
      applyView(parseView(read(viewKey)));
      paintTheme(read(themeKey));
      paint(read(langKey));
    }
    const quick = document.getElementById("theme");
    if (quick) quick.addEventListener("click", function () { theme(root.dataset.theme === "dark" ? "light" : "dark"); });
    system.addEventListener("change", function () { paintTheme(read(themeKey)); });
    window.addEventListener("storage", function (e) {
      if (e.key === viewKey || e.key === null) applyView(parseView(read(viewKey)));
      if (e.key === langKey || e.key === null) paint(read(langKey));
      if (e.key === themeKey || e.key === null) paintTheme(read(themeKey));
    });
    window.addEventListener("pageshow", function (e) { if (e.persisted) sync(); });
    sync();
  };

  // Authentication forms work without JavaScript. Only translate fixed interface text.
  function translate(lang) {
    root.lang = lang;
    document.querySelectorAll("[data-ru]").forEach(function (el) {
      if (!el.hasAttribute("data-en")) el.dataset.en = el.textContent;
      el.textContent = lang === "ru" ? el.dataset.ru : el.dataset.en;
    });
  }
  translate(browser);
  const authPage = document.querySelector("main.signin");
  if (authPage) {
    fetch(ROOT + "/api/v1/me", { cache: "no-store", credentials: "same-origin" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (me) { if (me) window.setupProfile(me, translate); })
      .catch(function () { /* keep the original form available */ });
  }
})();
