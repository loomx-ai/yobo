import React, { useRef, useEffect } from "react";
import { X } from "lucide-react";
import { useT } from "../i18n";
import { IconButton } from "./icon-button";
export function Modal({
  title,
  onClose,
  children,
  wide = false,
  headerless = false,
  className = "",
  closeOnBackdrop = true,
}: {
  title: string;
  onClose: () => void;
  children: React.ReactNode;
  wide?: boolean;
  headerless?: boolean;
  className?: string;
  closeOnBackdrop?: boolean;
}) {
  const t = useT();
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const trigger = document.activeElement;
    const dialog = ref.current;
    dialog?.showModal();
    return () => {
      dialog?.close();
      if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus({ preventScroll: true });
    };
  }, []);
  return (
    <dialog
      ref={ref}
      aria-label={title}
      className={["modal", wide && "wide", className].filter(Boolean).join(" ")}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClick={(e) => {
        if (closeOnBackdrop && e.target === ref.current) onClose();
      }}
    >
      {!headerless && (
        <header>
          <h2>{title}</h2>
          <IconButton icon={X} label={t("Close")} onClick={onClose} />
        </header>
      )}
      {children}
    </dialog>
  );
}
