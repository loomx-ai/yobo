import { useId, useLayoutEffect, useRef, type ReactNode } from "react";
import { ChevronDown, Check } from "lucide-react";
export function Select({
  value,
  options,
  onChange,
  label,
  compact = false,
  disabled = false,
}: {
  value: string;
  options: { value: string; label: string; description?: string; icon?: ReactNode; disabled?: boolean }[];
  onChange: (v: string) => void;
  label: string;
  compact?: boolean;
  disabled?: boolean;
}) {
  const id = useId();
  const menu = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const selected = options.find((o) => o.value === value);
  useLayoutEffect(() => {
    if (disabled) menu.current?.hidePopover();
  }, [disabled]);
  const close = () => {
    menu.current?.hidePopover();
    trigger.current?.focus();
  };
  return (
    <div className={compact ? "select compact" : "select"}>
      <button
        ref={trigger}
        type="button"
        className="select-trigger"
        disabled={disabled}
        popoverTarget={id}
        aria-label={label}
        aria-describedby={selected?.label && selected.label !== label ? `${id}-value` : undefined}
        aria-haspopup="listbox"
        onKeyDown={(e) => {
          if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
          e.preventDefault();
          if (!menu.current?.matches(":popover-open")) e.currentTarget.click();
        }}
      >
        <span className="select-label">
          {selected?.icon}
          <span id={`${id}-value`}>{selected?.label || label}</span>
        </span>
        <ChevronDown size={13} />
      </button>
      <div
        ref={menu}
        id={id}
        className="select-menu"
        popover="auto"
        role="listbox"
        aria-label={label}
        onToggle={(e) => {
          if (e.newState !== "open") return;
          const popup = e.currentTarget;
          (popup.querySelector<HTMLButtonElement>('[aria-selected="true"]:not(:disabled)') ??
            popup.querySelector<HTMLButtonElement>('[role="option"]:not(:disabled)'))?.focus();
        }}
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget) && e.relatedTarget !== trigger.current) {
            e.currentTarget.hidePopover();
          }
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            close();
            return;
          }
          if (e.key === "Enter" && e.target instanceof HTMLButtonElement) {
            e.preventDefault();
            e.target.click();
            return;
          }
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
          e.preventDefault();
          const items = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>('[role="option"]:not(:disabled)'));
          const current = items.indexOf(document.activeElement as HTMLButtonElement);
          const next = e.key === "Home" ? 0 : e.key === "End" ? items.length - 1
            : (current + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
          items[next]?.focus();
        }}
      >
        {options.map((o) => (
          <button
            type="button"
            key={o.value}
            role="option"
            aria-selected={o.value === value}
            disabled={o.disabled}
            tabIndex={-1}
            onClick={() => {
              onChange(o.value);
              close();
            }}
          >
            <span className="select-label">
              {o.icon}
              <span>
                {o.label}
                {o.description && <small>{o.description}</small>}
              </span>
            </span>
            {o.value === value && <Check size={15} />}
          </button>
        ))}
      </div>
    </div>
  );
}
