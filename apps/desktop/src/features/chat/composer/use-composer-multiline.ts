import { useLayoutEffect, useState, type RefObject } from "react";

export function useComposerMultiline(root: RefObject<HTMLDivElement | null> | null, text: string, hasApproval: boolean) {
  const [multiline, setMultiline] = useState(false);
  useLayoutEffect(() => {
    const composer = root?.current;
    const editor = composer?.querySelector<HTMLDivElement>(".mention-editor");
    if (!composer || !editor) return;
    const measure = () => {
      if (text.includes("\n")) {
        setMultiline(true);
        return;
      }
      const style = getComputedStyle(composer);
      const addWidth = composer.querySelector(".composer-add")?.getBoundingClientRect().width || 0;
      const sendWidth = composer.querySelector(".composer-toolbar")?.getBoundingClientRect().width || 0;
      const approvalWidth = hasApproval ? addWidth : 0;
      const width = composer.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
        - addWidth - sendWidth - approvalWidth - parseFloat(style.columnGap) * (hasApproval ? 3 : 2);
      if (width <= 0) return;
      // Measure at the compact width even when expanded, so wrapping cannot make the layout oscillate.
      const mirror = editor.cloneNode(true) as HTMLDivElement;
      mirror.removeAttribute("contenteditable");
      mirror.removeAttribute("id");
      mirror.setAttribute("aria-hidden", "true");
      Object.assign(mirror.style, {
        position: "absolute", left: "-10000px", top: "0", visibility: "hidden", pointerEvents: "none",
        width: `${width}px`, minHeight: "0", height: "auto", maxHeight: "none", padding: "3px 0", overflow: "visible",
      });
      composer.append(mirror);
      const lineHeight = parseFloat(getComputedStyle(editor).lineHeight);
      const wrapped = mirror.getBoundingClientRect().height > lineHeight * 1.5;
      mirror.remove();
      setMultiline(wrapped);
    };
    measure();
    const resize = new ResizeObserver(measure);
    resize.observe(composer);
    const mutations = new MutationObserver(measure);
    mutations.observe(editor, { childList: true, subtree: true, characterData: true });
    return () => { resize.disconnect(); mutations.disconnect(); };
  }, [root, text, hasApproval]);
  return multiline;
}
