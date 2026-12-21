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
      window.dispatchEvent(new CustomEvent("fm-view", { detail: window.fmView() }));
    }
    reset.addEventListener("click", function () {
      try { localStorage.removeItem(viewKey); } catch (e) { /* private browsing */ }
      applyView(defaults);
    });
    dialog.append(close, heading, name, langLabel, langs, themeLabel, themes, panel, tokens, device, form);
    document.body.append(dialog);
    trigger.hidden = false;
    trigger.textContent = Array.from((me.name || "").trim() || me.login || "?")[0].toUpperCase();
    trigger.addEventListener("click", function () { dialog.showModal(); });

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
      trigger.title = heading.textContent = ru ? "Настройки пользователя" : "User settings";
      trigger.setAttribute("aria-label", trigger.title);
      close.setAttribute("aria-label", ru ? "Закрыть" : "Close");
      langLabel.textContent = ru ? "Язык интерфейса" : "Language";
      themeLabel.textContent = ru ? "Оформление" : "Appearance";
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
