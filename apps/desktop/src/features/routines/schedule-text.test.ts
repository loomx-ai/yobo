import chinese from "../../../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import type { RoutineSchedule } from "../../../../shared/schema.ts";
import { translator, type Locale } from "../../i18n.ts";
import { scheduleText } from "./schedule-text.ts";

const now = new Date("2026-11-02T00:00:00Z");
function text(schedule: RoutineSchedule, locale: Locale = "zh-CN", reference = now) {
  return scheduleText(schedule, locale, translator(locale), reference).split(" · ")[0];
}
const weekly: RoutineSchedule = { kind: "calendar", weekdays: [4], time: "16:00", timeZone: "Asia/Shanghai" };
const once: RoutineSchedule = { kind: "once", onceAt: "2026-11-05T08:00:00Z", timeZone: "Asia/Shanghai" };

test("recurring schedules explicitly say every week, day, weekday or interval", () => {
  assert.equal(text(weekly), `${chinese["Every Thursday simplified"]} 16:00`);
  assert.equal(text(weekly, "zh-TW"), `${chinese["Every Thursday traditional"]} 16:00`);
  assert.equal(text(weekly, "en"), "Every Thursday at 16:00");
  assert.equal(text({ ...weekly, weekdays: [1, 4] }), `${chinese["Every Monday"]}、${chinese["Thursday"]} 16:00`);
  assert.equal(text({ ...weekly, weekdays: [1, 2, 3, 4, 5] }), `${chinese["Monday through Friday"]} 16:00`);
  assert.equal(text({ ...weekly, weekdays: [0, 1, 2, 3, 4, 5, 6] }), `${chinese["Every day"]} 16:00`);
  assert.equal(text({ kind: "interval", everyMinutes: 30, timeZone: "Asia/Shanghai" }), `${chinese["Every"]} 30 ${chinese["Minutes"]}`);
});

test("workday schedules name their pinned holiday calendar", () => {
  const cn = { ...weekly, weekdays: [5], workdaysOnly: true, holidayRegion: "CN" };
  assert.match(scheduleText(cn, "zh-CN", translator("zh-CN")), new RegExp(String.raw`^${chinese["Every Friday"]} 16:00 · ${chinese["China workdays simplified"]}（${chinese["Exclude holidays simplified"]}）`));
  assert.match(scheduleText({ ...cn, weekdays: [0, 1, 2, 3, 4, 5, 6] }, "zh-CN", translator("zh-CN")), new RegExp(String.raw`^${chinese["Workdays"]} 16:00 · ${chinese["China workdays simplified"]}（${chinese["Exclude holidays simplified"]}）`));
  assert.match(scheduleText({ ...cn, holidayRegion: "US" }, "en", translator("en")), /^Every Friday at 16:00 · US workdays \(federal holidays excluded\)/);
  assert.match(scheduleText(cn, "zh-TW", translator("zh-TW")), new RegExp(String.raw`${chinese["China workdays traditional"]}（${chinese["Exclude holidays traditional"]}）`));
  assert.match(scheduleText(cn, "en", translator("en")), /^Every Friday at 16:00 · China workdays \(holidays excluded\)/);
});

test("one-time tasks distinguish this week and next week from weekly recurrence", () => {
  assert.equal(text(once), `${chinese["This Thursday simplified"]} 16:00（${chinese["Once only"]}）`);
  assert.equal(text(once, "zh-TW"), `${chinese["This Thursday traditional"]} 16:00（${chinese["Once only traditional"]}）`);
  assert.equal(text(once, "en"), "This Thursday at 16:00 (once)");
  assert.equal(text({ ...once, onceAt: "2026-11-12T08:00:00Z" }), `${chinese["Next Thursday"]} 16:00（${chinese["Once only"]}）`);
  assert.equal(text({ ...once, onceAt: "2026-11-12T08:00:00Z" }, "en"), "Next Thursday at 16:00 (once)");
});

test("one-time dates outside this and next week retain a concrete date and year", () => {
  for (const date of ["2026-10-29", "2026-11-19", "2027-11-04"]) {
    const result = text({ ...once, onceAt: date + "T08:00:00Z" });
    assert.match(result, new RegExp(date.slice(0, 4)));
    assert.match(result, new RegExp(String.raw`16:00（${chinese["Once only"]}）$`));
    assert.doesNotMatch(result, new RegExp(String.raw`${chinese["This week"]}|${chinese["Next week"]}`));
  }
});

test("week boundaries use the task time zone, with Monday starting a week", () => {
  const reference = new Date("2026-11-08T16:30:00Z"); // Monday in Shanghai, Sunday in UTC.
  const monday = { ...once, onceAt: "2026-11-09T08:00:00Z" };
  assert.equal(text(monday, "zh-CN", reference), `${chinese["This Monday"]} 16:00（${chinese["Once only"]}）`);
  assert.equal(text({ ...monday, timeZone: "UTC" }, "en", reference), "Next Monday at 08:00 (once)");
  assert.equal(text({ ...once, onceAt: "2026-11-08T08:00:00Z" }), `${chinese["This Sunday"]} 16:00（${chinese["Once only"]}）`);
});

test("relative weeks survive year boundaries and daylight saving changes", () => {
  assert.equal(text({ ...once, onceAt: "2027-01-03T08:00:00Z" }, "zh-CN", new Date("2026-12-28T00:00:00Z")), `${chinese["This Sunday"]} 16:00（${chinese["Once only"]}）`);
  assert.equal(text({ ...once, onceAt: "2026-03-08T20:00:00Z", timeZone: "America/New_York" }, "en", new Date("2026-03-07T12:00:00Z")), "This Sunday at 16:00 (once)");
});
