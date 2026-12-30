// Wall-clock helpers. The API returns every time twice: as a UTC instant and
// as the event-local wall time with its offset ("2027-03-28T09:00:00+02:00").
// The schedule is laid out by wall time in the *event's* zone, never the
// browser's, so a Berlin event looks the same from Tokyo. Wall strings are
// sliced, not parsed through Date, which would silently convert to the
// browser's zone.

export type Wall = string; // "YYYY-MM-DDTHH:MM"

export const wallOf = (local: string): Wall => local.slice(0, 16);
export const dateOf = (w: string) => w.slice(0, 10);
export const minutesOf = (w: string) => Number(w.slice(11, 13)) * 60 + Number(w.slice(14, 16));

/** Calendar arithmetic on a plain date, done in UTC so no zone can shift it. */
export function addDays(date: string, n: number): string {
  const d = new Date(date + "T00:00:00Z");
  d.setUTCDate(d.getUTCDate() + n);
  return d.toISOString().slice(0, 10);
}

export function mondayOf(date: string): string {
  const dow = new Date(date + "T00:00:00Z").getUTCDay(); // 0 = Sunday
  return addDays(date, -((dow + 6) % 7));
}

/** A wall time `mins` minutes after midnight of `date` (may roll into the next day). */
export function wallAt(date: string, mins: number): Wall {
  const day = Math.floor(mins / 1440);
  const m = ((mins % 1440) + 1440) % 1440;
  return `${addDays(date, day)}T${String(Math.floor(m / 60)).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;
}

/** Minutes between two wall times (calendar arithmetic, not elapsed time across DST). */
export function wallDiff(a: Wall, b: Wall): number {
  const day = (Date.parse(dateOf(b) + "T00:00:00Z") - Date.parse(dateOf(a) + "T00:00:00Z")) / 86_400_000;
  return day * 1440 + minutesOf(b) - minutesOf(a);
}

/**
 * The UTC range to request for a local week. Offsets run from -12h to +14h, so
 * widening by a day on each side always covers the week; the client then
 * keeps sessions by their local date.
 */
export function weekRange(monday: string) {
  return { from: addDays(monday, -1) + "T00:00:00Z", to: addDays(monday, 8) + "T00:00:00Z" };
}

export const dayLabel = (date: string) =>
  new Date(date + "T00:00:00Z").toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric", timeZone: "UTC" });

export const fmtHM = (mins: number) => `${String(Math.floor(mins / 60) % 24).padStart(2, "0")}:${String(mins % 60).padStart(2, "0")}`;
