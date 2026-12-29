import { useRef, useLayoutEffect } from "react";
import { useT } from "../../../i18n";
import { followAvatarMotion, type AvatarActivity } from "./avatar-motion";
import "./avatar-motion.css";
export const BOT_COLORS = [
  { value: "red", label: "Red", swatch: "#f02d48" },
  { value: "orange", label: "Orange", swatch: "#f97316" },
  { value: "amber", label: "Amber", swatch: "#ed9b0f" },
  { value: "yellow", label: "Yellow", swatch: "#ded240" },
  { value: "green", label: "Green", swatch: "#4cc36a" },
  { value: "teal", label: "Teal", swatch: "#4cb7a5" },
  { value: "blue", label: "Blue", swatch: "#5285ff" },
  { value: "purple", label: "Purple", swatch: "#9254ff" },
  { value: "pink", label: "Pink", swatch: "#ed2ca0" },
  { value: "brown", label: "Brown", swatch: "#a36d3b" },
  { value: "gray", label: "Gray", swatch: "#969696" },
  { value: "black", label: "Black", swatch: "#171717" },
] as const;

function AvatarFigure({ botId, activity }: { botId: string; activity?: AvatarActivity }) {
  const figure = useRef<SVGGElement>(null);
  useLayoutEffect(() => followAvatarMotion(figure.current!, botId, activity), [botId, activity]);
  return (
    <g ref={figure} className="avatar-figure">
      <path d="M32 18.2
        C35.9 18.2 37.4 16.7 38 12.8 C38.7 8.7 40.7 6.8 44 6.8
        C48.5 6.8 51.5 10.6 50.1 14.6 C49.2 17.4 46.8 19.2 46.9 21.8
        C47 24.1 49.9 27.2 51.4 29.5 C52.7 31.4 55.4 32 57.4 34.4
        C60.3 37.5 60.4 40.3 58.4 42.4 C57 43.9 54.9 44.1 52.7 43.4
        C52.3 46.3 51.5 49.2 50 51.4 C50.1 55.9 47.8 57.3 43.2 57.3
        C39.1 57.3 37.4 57.1 35.9 54.9 C34.9 53.3 33.6 53.1 32 53.1
        C30.4 53.1 29.1 53.3 28.1 54.9 C26.6 57.1 24.9 57.3 20.8 57.3
        C16.2 57.3 13.9 55.9 14 51.4 C12.5 49.2 11.7 46.3 11.3 43.4
        C9.1 44.1 7 43.9 5.6 42.4 C3.6 40.3 3.7 37.5 6.6 34.4
        C8.6 32 11.3 31.4 12.6 29.5 C14.1 27.2 17 24.1 17.1 21.8
        C17.2 19.2 14.8 17.4 13.9 14.6 C12.5 10.6 15.5 6.8 20 6.8
        C23.3 6.8 25.3 8.7 26 12.8 C26.6 16.7 28.1 18.2 32 18.2Z" />
      <g className="avatar-gaze">
        <g className="avatar-eyes" fill="white">
          <ellipse cx="24.6" cy="31.8" rx="3.15" ry="4.3" />
          <ellipse cx="39.4" cy="31.8" rx="3.15" ry="4.3" />
        </g>
      </g>
    </g>
  );
}

export function Avatar({ bot, size = 36, activity }: { bot: { id: string; color?: string; avatar?: string }; size?: number; activity?: AvatarActivity }) {
  if (bot.avatar?.startsWith("data:image/webp;base64,")) {
    return <img className="avatar bot-avatar" src={bot.avatar} alt="" width={size} height={size} draggable={false} />;
  }
  return (
    <svg
      className="avatar bot-avatar"
      viewBox="0 0 64 64"
      data-color={bot.color}
      data-activity={activity}
      fill={BOT_COLORS.find((color) => color.value === bot.color)?.swatch ?? "#9254ff"}
      aria-hidden="true"
      width={size}
      height={size}
    >
      <AvatarFigure botId={bot.id} activity={activity} />
    </svg>
  );
}
export function AvatarColors({
  value,
  onChange,
  disabled = false,
}: {
  value: string;
  onChange: (color: string) => void;
  disabled?: boolean;
}) {
  const t = useT();
  return (
    <div className="color-options" role="group" aria-label={t("Avatar color")}>
      {BOT_COLORS.map((color) => (
        <button
          type="button"
          aria-label={t(color.label)}
          title={t(color.label)}
          aria-pressed={value === color.value}
          key={color.value}
          className="color-option"
          style={{ background: color.swatch }}
          disabled={disabled}
          onClick={() => onChange(color.value)}
        />
      ))}
    </div>
  );
}
