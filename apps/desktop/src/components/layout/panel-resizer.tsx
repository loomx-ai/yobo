import React, { useRef, useState, useEffect } from "react";
import { useT } from "../../i18n";
export function PanelResizer({
  className,
  side,
  label,
  controls,
  value,
  min,
  max,
  valueText,
  disabled = false,
  onResize,
  onResizingChange,
  onReset,
  onKeyDown,
}: {
  className: string;
  side: "left" | "right";
  label: string;
  controls: string;
  value: number;
  min: number;
  max: number;
  valueText?: string;
  disabled?: boolean;
  onResize: (value: number) => void;
  onResizingChange: (resizing: boolean) => void;
  onReset: () => void;
  onKeyDown?: React.KeyboardEventHandler<HTMLDivElement>;
}) {
  const t = useT();
  const drag = useRef<{ x: number; value: number } | null>(null);
  const [dragging, setDragging] = useState(false);
  const direction = side === "left" ? -1 : 1;
  const finish = () => {
    drag.current = null;
    setDragging(false);
    onResizingChange(false);
  };
  useEffect(() => {
    if (!disabled) return;
    drag.current = null;
    setDragging(false);
    onResizingChange(false);
  }, [disabled, onResizingChange]);
  return (
    <div
      className={`panel-resizer ${className}`}
      data-side={side}
      data-dragging={dragging}
      role="separator"
      tabIndex={disabled ? -1 : 0}
      aria-label={label}
      aria-orientation="vertical"
      aria-controls={controls}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={value}
      aria-valuetext={valueText || t("{value} pixels", { value })}
      title={t("Drag to {label}; double-click to reset", { label })}
      onPointerDown={(e) => {
        if (disabled || e.button !== 0) return;
        e.preventDefault();
        drag.current = { x: e.clientX, value };
        e.currentTarget.setPointerCapture(e.pointerId);
        setDragging(true);
        onResizingChange(true);
      }}
      onPointerMove={(e) => {
        if (!drag.current) return;
        onResize(drag.current.value + (e.clientX - drag.current.x) * direction);
      }}
      onPointerUp={(e) => {
        if (e.currentTarget.hasPointerCapture(e.pointerId))
          e.currentTarget.releasePointerCapture(e.pointerId);
        finish();
      }}
      onPointerCancel={finish}
      onLostPointerCapture={finish}
      onDoubleClick={onReset}
      onKeyDown={
        onKeyDown ||
        ((e) => {
          let next: number;
          if (e.key === "ArrowLeft") next = value - 16 * direction;
          else if (e.key === "ArrowRight") next = value + 16 * direction;
          else if (e.key === "Home") next = min;
          else if (e.key === "End") next = max;
          else return;
          e.preventDefault();
          onResize(next);
        })
      }
    />
  );
}
