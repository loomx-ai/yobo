import { useState, useEffect } from "react";
export const SIDEBAR_COLLAPSED = 88;
export const SIDEBAR_MIN = 200;
export const SIDEBAR_MAX = 400;
export const SIDEBAR_DEFAULT = 280;
export const DETAILS_MIN = 280;
const DETAILS_MAX = 640;
export const DETAILS_DEFAULT = 360;
export function detailsWidth(value: number, max = DETAILS_MAX) {
  return Math.min(max, Math.max(DETAILS_MIN, Number.isFinite(value) ? value : DETAILS_DEFAULT));
}

export function sidebarWidth(value: number) {
  if (!Number.isFinite(value)) return SIDEBAR_DEFAULT;
  return value < 160 ? SIDEBAR_COLLAPSED : Math.min(SIDEBAR_MAX, Math.max(SIDEBAR_MIN, value));
}

export function usePanels() {
  const [navWidth, setNavWidth] = useState(() =>
    sidebarWidth(Number(localStorage.getItem("yobo-sidebar-width") ?? SIDEBAR_DEFAULT)),
  );
  const [resizingNav, setResizingNav] = useState(false);
  const collapsedNav = navWidth === SIDEBAR_COLLAPSED;
  const [panelWidth, setPanelWidth] = useState(() =>
    detailsWidth(Number(localStorage.getItem("yobo-details-width") ?? DETAILS_DEFAULT)),
  );
  const [viewportWidth, setViewportWidth] = useState(window.innerWidth);
  const [resizingDetails, setResizingDetails] = useState(false);
  const panelMax = Math.min(
    viewportWidth,
    DETAILS_MAX,
    viewportWidth <= 1100 ? viewportWidth : Math.max(DETAILS_MIN, viewportWidth - navWidth - 360),
  );
  const visiblePanelWidth = detailsWidth(panelWidth, panelMax);
  useEffect(() => {
    const resize = () => setViewportWidth(window.innerWidth);
    window.addEventListener("resize", resize);
    return () => window.removeEventListener("resize", resize);
  }, []);
  useEffect(() => {
    if (!resizingDetails) localStorage.setItem("yobo-details-width", String(panelWidth));
  }, [panelWidth, resizingDetails]);
  useEffect(() => {
    if (!resizingNav) localStorage.setItem("yobo-sidebar-width", String(navWidth));
  }, [navWidth, resizingNav]);
  return {
    navWidth,
    setNavWidth,
    resizingNav,
    setResizingNav,
    collapsedNav,
    panelWidth,
    setPanelWidth,
    resizingDetails,
    setResizingDetails,
    panelMax,
    visiblePanelWidth,
  };
}
