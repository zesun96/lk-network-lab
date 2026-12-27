// Playwright discards the entire profile on exit. Keep only the operator's
// language selection, without exporting cookies or a browser storage snapshot.
const fs = require("node:fs");
const path = require("node:path");

module.exports = async function rememberLanguage(
  page,
  origin,
  file = path.resolve(__dirname, "../state/launcher-language.txt"),
) {
  const key = "lk.ui.language";
  const supported = (value) => value === "en" || value === "zh-CN";
  let language;
  try {
    language = fs.readFileSync(file, "utf8").trim();
    if (supported(language))
      await page.addInitScript(
        ({ origin, key, language }) => {
          if (location.origin !== origin || window !== top) return;
          try {
            if (localStorage.getItem(key) === null)
              localStorage.setItem(key, language);
          } catch {
            // Storage may be disabled in managed browsers.
          }
        },
        { origin, key, language },
      );
  } catch {
    // A new installation uses the page default.
  }
  let session;
  try {
    session = await page.context().newCDPSession(page);
    await session.send("DOMStorage.enable");
  } catch {
    // Some managed browsers disable the DevTools storage domain.
    return;
  }
  function changed({ storageId, key: name, newValue }) {
    if (
      !storageId.isLocalStorage ||
      storageId.securityOrigin !== origin ||
      name !== key ||
      !supported(newValue) ||
      newValue === language
    )
      return;
    try {
      fs.writeFileSync(file, newValue, { mode: 0o600 });
      language = newValue;
    } catch {
      // A read-only workspace still supports in-session language changes.
    }
  }
  session.on("DOMStorage.domStorageItemAdded", changed);
  session.on("DOMStorage.domStorageItemUpdated", changed);
};
