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
    dialog.append(close, heading, name, langLabel, langs, themeLabel, themes, tokens, device, form);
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
      onLanguage(lang);
    }
    function sync() {
      paintTheme(read(themeKey));
      paint(read(langKey));
    }
    const quick = document.getElementById("theme");
    if (quick) quick.addEventListener("click", function () { theme(root.dataset.theme === "dark" ? "light" : "dark"); });
    system.addEventListener("change", function () { paintTheme(read(themeKey)); });
    window.addEventListener("storage", function (e) {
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
