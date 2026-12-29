import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { Check, ChevronDown, Search, X } from "lucide-react";
import { useSearchMatcher } from "../i18n";

type SearchableOption = {
  value: string;
  label: string;
  description?: string;
  searchTerms?: string;
};

export function SearchableSelect({
  value, options, onChange, label, searchPlaceholder, emptyMessage, closeLabel,
}: {
  value: string;
  options: SearchableOption[];
  onChange: (value: string) => void;
  label: string;
  searchPlaceholder: string;
  emptyMessage: string;
  closeLabel: string;
}) {
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const matches = useSearchMatcher(query);
  const filtered = options.filter((option) =>
    matches(`${option.label} ${option.description ?? ""} ${option.searchTerms ?? ""}`),
  );
  const position = useCallback(() => {
    if (!trigger.current || !menu.current) return;
    const anchor = trigger.current.getBoundingClientRect();
    const popup = menu.current.getBoundingClientRect();
    const left = anchor.left >= popup.width + 12
      ? anchor.left - popup.width - 4 : anchor.right - popup.width;
    menu.current.style.left = `${Math.max(8, Math.min(innerWidth - popup.width - 8, left))}px`;
    menu.current.style.top = `${Math.max(8, Math.min(innerHeight - popup.height - 8, anchor.bottom - popup.height))}px`;
  }, []);
  useLayoutEffect(() => {
    if (open) position();
  }, [open, query, position]);
  useEffect(() => {
    if (!open) return;
    search.current?.focus();
    window.addEventListener("resize", position);
    window.addEventListener("scroll", position, true);
    return () => {
      window.removeEventListener("resize", position);
      window.removeEventListener("scroll", position, true);
    };
  }, [open, position]);
  const close = () => {
    menu.current?.hidePopover();
    setOpen(false);
    trigger.current?.focus();
  };
  const show = () => {
    menu.current?.showPopover();
    position();
    setOpen(true);
  };
  return (
    <div className="select searchable-select">
      <button
        ref={trigger}
        type="button"
        className="select-trigger"
        popoverTarget={id}
        aria-label={label}
        aria-haspopup="listbox"
        aria-controls={`${id}-list`}
        aria-expanded={open}
        onClick={(e) => {
          e.preventDefault();
          if (menu.current?.matches(":popover-open")) close();
          else show();
        }}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            show();
          }
        }}
      >
        <span>{options.find((option) => option.value === value)?.label || label}</span>
        <ChevronDown size={13} />
      </button>
      <div
        ref={menu}
        id={id}
        className="searchable-select-menu"
        popover="auto"
        onToggle={(e) => {
          setOpen(e.newState === "open");
          if (e.newState === "closed") setQuery("");
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            close();
          }
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
          if (e.target === search.current && ["Home", "End"].includes(e.key)) return;
          e.preventDefault();
          const items = Array.from(menu.current?.querySelectorAll<HTMLButtonElement>('[role="option"]') || []);
          if (!items.length) return;
          const current = items.indexOf(document.activeElement as HTMLButtonElement);
          const next = e.key === "Home" ? 0 : e.key === "End" ? items.length - 1
            : current === -1 ? (e.key === "ArrowUp" ? items.length - 1 : 0)
            : (current + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
          items[next]?.focus();
        }}
      >
        <div className="searchable-select-search">
          <Search size={14} aria-hidden="true" />
          <input
            ref={search}
            type="search"
            aria-label={searchPlaceholder}
            placeholder={searchPlaceholder}
            autoComplete="off"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <button type="button" aria-label={closeLabel} onClick={close}><X size={14} /></button>
        </div>
        <div id={`${id}-list`} className="searchable-select-options" role="listbox" aria-label={label}>
          {filtered.map((option) => (
            <button
              key={option.value}
              type="button"
              role="option"
              aria-selected={option.value === value}
              onClick={() => { onChange(option.value); close(); }}
            >
              <span>{option.label}</span>
              {option.description && <span className="searchable-select-description">{option.description}</span>}
              {option.value === value && <span className="searchable-select-check"><Check size={14} /></span>}
            </button>
          ))}
          {!filtered.length && <p className="searchable-select-empty" role="status">{emptyMessage}</p>}
        </div>
      </div>
    </div>
  );
}
