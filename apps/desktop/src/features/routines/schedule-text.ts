import type { RoutineSchedule } from "../../../../shared/schema";
import type { translator } from "../../i18n";

function dayInZone(date: Date, timeZone: string) {
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone, year: "numeric", month: "numeric", day: "numeric",
  }).formatToParts(date);
  const values = Object.fromEntries(parts.map(({ type, value }) => [type, value]));
  return Date.UTC(Number(values.year), Number(values.month) - 1, Number(values.day)) / 86_400_000;
}

export function scheduleText(schedule: RoutineSchedule, locale: string, t: ReturnType<typeof translator>, now = new Date()) {
  if (schedule.kind === "interval") return t("Every {minutes} minutes", { minutes: schedule.everyMinutes! });
  const zone = schedule.timeZone;
  const zoneSuffix = zone === Intl.DateTimeFormat().resolvedOptions().timeZone ? "" : " · " + zone;
  const weekday = (timeZone: string) => new Intl.DateTimeFormat(locale, {
    weekday: locale.startsWith("zh") ? "short" : "long", timeZone,
  });
  if (schedule.kind === "once") {
    const date = new Date(schedule.onceAt!);
    const today = dayInZone(now, zone);
    const weekStart = today - (new Date(today * 86_400_000).getUTCDay() + 6) % 7;
    const daysFromWeekStart = dayInZone(date, zone) - weekStart;
    if (daysFromWeekStart >= 0 && daysFromWeekStart < 14) {
      return t(daysFromWeekStart < 7 ? "This {day} at {time} (once)" : "Next {day} at {time} (once)", {
        day: weekday(zone).format(date),
        time: date.toLocaleTimeString(locale, { timeZone: zone, hour: "2-digit", minute: "2-digit", hour12: false }),
      }) + zoneSuffix;
    }
    return t("{date} (once)", { date: date.toLocaleString(locale, {
      timeZone: zone, dateStyle: "medium", timeStyle: "short",
    }) }) + zoneSuffix;
  }
  const days = schedule.weekdays || [];
  const time = schedule.time!;
  const holidaySuffix = schedule.workdaysOnly ? " · " + t(schedule.holidayRegion === "CN"
    ? "China workdays (holidays excluded)" : "US workdays (federal holidays excluded)") : "";
  if (days.length === 7) return t(schedule.workdaysOnly ? "Business days at {time}" : "Daily at {time}", { time }) + holidaySuffix + zoneSuffix;
  if (days.length === 5 && !days.includes(0) && !days.includes(6)) return t("Weekdays at {time}", { time }) + holidaySuffix + zoneSuffix;
  const names = days.map((day) => weekday("UTC").format(Date.UTC(2023, 0, 1 + day))); // Jan 1 was a Sunday.
  return t("Every {days} at {time}", {
    days: names.join(locale.startsWith("zh") ? "、" : ", "), time,
  }) + holidaySuffix + zoneSuffix;
}
