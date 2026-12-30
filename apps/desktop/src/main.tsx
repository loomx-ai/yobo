import { createRoot } from "react-dom/client";
import { App } from "./app/App";
import { getDesktop, initializeDesktopSession } from "./platform/desktop";
import { stageMigrationDraft } from "./features/devices/migration";
import "@fontsource-variable/geist";
import "./style.css";

// Chromium treats Shift alone as keyboard input for :focus-visible.
const root = document.documentElement;
root.toggleAttribute("data-inset-titlebar", getDesktop()?.platform === "darwin");
const appRoot = document.getElementById("root")!;
window.addEventListener("pointerdown", () => root.setAttribute("data-pointer-input", ""), true);
window.addEventListener("keydown", ({ key, altKey, ctrlKey, metaKey }) => {
  if (key !== "Shift" && !altKey && !ctrlKey && !metaKey) root.removeAttribute("data-pointer-input");
}, true);

const scrollbarAreas = ".bot-list, .transcript";
const scrollbarTimers = new WeakMap<Element, number>();
function showScrollbar(area: Element) {
  area.setAttribute("data-scrollbar-visible", "");
  window.clearTimeout(scrollbarTimers.get(area));
  scrollbarTimers.set(area, window.setTimeout(() => area.removeAttribute("data-scrollbar-visible"), 900));
}
appRoot.addEventListener("scroll", ({ target }) => {
  if (target instanceof Element && target.matches(scrollbarAreas)) showScrollbar(target);
}, { capture: true, passive: true });
appRoot.addEventListener("pointerover", ({ target, relatedTarget }) => {
  const area = target instanceof Element ? target.closest(scrollbarAreas) : null;
  if (area && !(relatedTarget instanceof Node && area.contains(relatedTarget))) showScrollbar(area);
}, { passive: true });

async function start() {
  initializeDesktopSession();
  const restored = await getDesktop()?.updates?.resume().catch(() => undefined);
  if (restored) {
    if (restored.botId) localStorage.setItem("yobo-bot", restored.botId);
    if (restored.address && restored.draft) stageMigrationDraft(restored.address, restored.draft);
    sessionStorage.setItem("yobo-updated", restored.version);
  }
  createRoot(appRoot).render(<App />);
}
void start();
