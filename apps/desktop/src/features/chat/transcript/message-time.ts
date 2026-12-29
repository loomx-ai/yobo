function localDay(date: Date) {
  return Date.UTC(date.getFullYear(), date.getMonth(), date.getDate()) / 86_400_000;
}

export function startsTimeGroup(created: string, previous?: string) {
  const date = new Date(created);
  if (!Number.isFinite(date.getTime())) return false;
  if (!previous) return true;
  const prev = new Date(previous);
  return localDay(prev) !== localDay(date) || date.getTime() - prev.getTime() >= 15 * 60_000;
}

export function chatTimeFormat(locale: string) {
  const clock = new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "2-digit", second: "2-digit" });
  const groupClock = new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "2-digit" });
  const calendar = new Intl.DateTimeFormat(locale, { weekday: "short", month: "short", day: "numeric" });
  const monthDay = new Intl.DateTimeFormat(locale, { month: "short", day: "numeric" });
  const fullDate = new Intl.DateTimeFormat(locale, { year: "numeric", month: "short", day: "numeric" });
  return {
    clock(date: Date, t: (key: "Yesterday" | "Day before yesterday") => string, now = new Date()) {
      const time = clock.format(date);
      const daysAgo = localDay(now) - localDay(date);
      if (daysAgo === 0) return time;
      if (daysAgo === 1) return `${t("Yesterday")} ${time}`;
      if (daysAgo === 2) return `${t("Day before yesterday")} ${time}`;
      const format = date.getFullYear() === now.getFullYear() ? monthDay : fullDate;
      return `${format.format(date)} ${time}`;
    },
    groupClock: groupClock.format,
    day(date: Date, t: (key: "Today" | "Yesterday") => string) {
      const daysAgo = localDay(new Date()) - localDay(date);
      return daysAgo === 0 ? t("Today") : daysAgo === 1 ? t("Yesterday") : calendar.format(date);
    },
  };
}
