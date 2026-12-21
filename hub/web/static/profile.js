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
  function parseView(raw) {
    let v;
    try { v = JSON.parse(raw); } catch (e) { return defaults; }
    if (!v || typeof v !== "object" || Array.isArray(v)) return defaults;
    for (const key of Object.keys(v)) {
      if (!sections.some(([name, values]) => name === key && values.includes(v[key]))) return defaults;
    }
    return { ...defaults, ...v };
  }

  // The graph and the fixed-scale preview use the same dimensions.
  window.fmCardSize = function (cards, fill, vertical) {
    const delta = cards === "s" ? -1 : cards === "l" ? 1 : 0;
    return {
      width: vertical ? 194 + 34 * delta : 212 + 36 * delta,
      height: 78 + 14 * delta + (fill === "brief" ? -18 : fill === "full" ? 18 : 0)
    };
  };

  // Prefer the title. On large cards, use any remaining lines for the item's summary.
  window.fmCardLines = function (title, summary, width, height, cards, fill, vertical) {
    const large = cards === "l", full = fill === "full", brief = fill === "brief";
    const count = (full ? 2 : 1) + (large ? 1 : 0);
    const lines = [];
    function wrap(text, cls, limit) {
      const chars = Array.from(String(text || "").trim().replace(/\s+/g, " "));
      while (chars.length && lines.length < count) {
        const last = lines.length === count - 1;
        let cut = chars.length;
        if (cut > limit) {
          const space = chars.lastIndexOf(" ", limit);
          cut = last ? limit - 1 : space > 0 ? space : limit;
        }
        let line = chars.splice(0, cut).join("");
        if (chars[0] === " ") chars.shift();
        if (last && chars.length) line += "…";
        lines.push({ cls, text: line });
      }
    }
    const limit = count === 1 ? (vertical ? 23 : 25) : Math.floor((width - 24) / (large ? 8.5 : 7.5));
    wrap(title, "ntitle", limit);
    if (large && !brief && lines.length < count) wrap(summary, "nsummary", Math.floor((width - 24) / 7));
    const step = large && !full ? 21 : 20;
    const center = height / 2 + (brief ? 14 : large ? 4 : 3);
    lines.forEach((line, i) => { line.y = center + (i - (lines.length - 1) / 2) * step; });
    return lines;
  };

  function drawSample(svg, view) {
    const ru = root.lang === "ru";
    const { width, height } = window.fmCardSize(view.cards, view.fill, false);
    const x = (368 - width) / 2, y = (140 - height) / 2;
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
    const top = y + (view.cards === "l" ? 19 : 18);
    label("nid", top, "B2", false, width * .4);
    const title = ru ? "Проверка заказа перед отправкой" : "Check the order before shipping";
    const summary = ru ? "Адрес подтверждён" : "Address confirmed";
    for (const line of window.fmCardLines(title, summary, width, height, view.cards, view.fill, false)) {
      label(line.cls, y + line.y, line.text, false, width - 24);
    }
    if (brief) return;
    label("nmeta", top, "web · 02", true, width * .48);
    for (let i = 0; i < 5; i++) {
      add("rect", i < 2 ? "sd on" : "sd", { x: x + 12 + i * 11, y: y + height - 16, width: 8, height: 4, rx: 2 });
    }
    const status = (ru ? "В работе" : "In progress") + (full ? (ru ? " · 2 ч" : " · 2 h") : "");
    label("nmeta nstate", y + height - 11, status, true, width * .54);
  }

  window.setupProfile = function (me, onLanguage) {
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
    preview.setAttribute("viewBox", "0 0 368 140");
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
    main.append(name, langLabel, langs, open, tokens, device, form);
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
    trigger.textContent = Array.from((me.name || "").trim() || me.login || "?")[0].toUpperCase();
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
