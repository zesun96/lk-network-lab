// English is the source language. Only explicitly marked interface text is
// translated. Names, form values, identifiers and logs stay as supplied.
const languageKey = "lk.ui.language";
function initialLanguage() {
  if (typeof window === "undefined") return "en";
  const requested = new URLSearchParams(location.search).get("lang");
  if (requested === "zh" || requested === "zh-CN") return "zh-CN";
  if (requested === "en") return "en";
  try {
    return localStorage.getItem(languageKey) === "zh-CN" ? "zh-CN" : "en";
  } catch {
    return "en";
  }
}

export function createTranslator(chinese) {
  let language = initialLanguage();
  const locale = () => language;
  const t = (source, values = {}) => {
    const message =
      language === "zh-CN" && Object.hasOwn(chinese, source)
        ? chinese[source]
        : source;
    return message.replace(/\{(\w+)\}/g, (part, key) =>
      Object.hasOwn(values, key) ? String(values[key]) : part,
    );
  };
  function bindLanguage(onChange) {
    const select = document.getElementById("language");
    const bindings = [];
    // Capture only the original text nodes, never their dynamic replacements.
    for (const el of document.querySelectorAll("[data-i18n]")) {
      for (const node of el.childNodes) {
        if (node.nodeType !== Node.TEXT_NODE) continue;
        const initial = node.data;
        const key = initial.trim().replace(/\s+/g, " ");
        if (!Object.hasOwn(chinese, key)) continue;
        bindings.push(() => {
          if (node.parentNode === el)
            node.data = initial.replace(initial.trim(), () => t(key));
        });
      }
      for (const attr of ["title", "placeholder", "aria-label", "alt"]) {
        const key = el.getAttribute(attr);
        if (key && Object.hasOwn(chinese, key))
          bindings.push(() => el.setAttribute(attr, t(key)));
      }
    }
    function render(value) {
      language = value;
      document.documentElement.lang = value;
      select.value = value;
      for (const update of bindings) update();
    }
    select.addEventListener("change", () => {
      const value = select.value === "zh-CN" ? "zh-CN" : "en";
      try {
        localStorage.setItem(languageKey, value);
      } catch {
        // Storage may be disabled. Keep this tab working.
      }
      const url = new URL(location.href);
      if (url.searchParams.has("lang")) {
        url.searchParams.set("lang", value);
        history.replaceState(null, "", url);
      }
      render(value);
      onChange();
    });
    render(language);
  }
  function labels(entries) {
    const result = {};
    for (const [key, message] of Object.entries(entries)) {
      Object.defineProperty(result, key, {
        enumerable: true,
        get: () => t(message),
      });
    }
    return result;
  }
  return { t, locale, bindLanguage, labels };
}
