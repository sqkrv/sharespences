import type { Perk, PerkQuota, PerkTariff } from "./api/client";
import { isoDate, monthNameOf, MONTHS_GEN, MONTHS_SHORT } from "./lib";

// Привилегии display helpers shared by PV-01…PV-03 (docs/specs/perks.md).

type Period = Pick<PerkQuota, "window_start" | "window_end" | "level">;

const EMOJI: [RegExp, string][] = [
  [/такси/i, "🚕"],
  [/бизнес-?\s?зал|проход/i, "✈️"],
  [/ресторан/i, "🍽️"],
  [/преференц/i, "🎁"],
];

// The kind of a perk, read off its name. An unknown one gets no icon: the
// bank's logo is already in the row.
export function perkEmoji(name: string): string | undefined {
  return EMOJI.find(([re]) => re.test(name))?.[1];
}

function parts(iso: string): [number, number, number] {
  const [y, m, d] = iso.split("-").map(Number);
  return [y, m - 1, d];
}

export function dayAfter(iso: string): string {
  const [y, m, d] = parts(iso);
  return isoDate(new Date(y, m, d + 1));
}

// «1 января»
export function dayMonth(iso: string): string {
  const [, m, d] = parts(iso);
  return `${d} ${MONTHS_GEN[m]}`;
}

const cap = (s: string) => s.replace(/^./, (c) => c.toUpperCase());

// «Декабрь», «Декабрь 2026» away from this year, «2026 год»; dates when the
// period does not follow the calendar.
export function periodTitle(q: Period, today: string): string {
  const [y, m, d] = parts(q.window_start);
  const [ey, em, ed] = parts(q.window_end);
  const year = y === parts(today)[0] ? "" : ` ${y}`;
  if (q.level === "month") {
    if (d === 1 && m === em && dayAfter(q.window_end).endsWith("-01")) return cap(monthNameOf(q.window_start)) + year;
    return `${d} ${MONTHS_SHORT[m]} – ${ed} ${MONTHS_SHORT[em]}${year}`;
  }
  if (m === 0 && d === 1 && em === 11 && ed === 31 && y === ey) return `${y} год`;
  return `${d} ${MONTHS_SHORT[m]} ${y} – ${ed} ${MONTHS_SHORT[em]} ${ey}`;
}

// «Такси» и «Рестораны»
export function quoted(names: string[]): string {
  return names.map((n) => `«${n}»`).join(", ").replace(/, (?=[^,]*$)/, " и ");
}

// The running period of a level. Two can overlap while a start day moves; the
// later one is current.
export function currentOf<Q extends Period>(quotas: Q[], level: Q["level"], today: string): Q | undefined {
  return quotas
    .filter((q) => q.level === level && q.window_start <= today && today <= q.window_end)
    .sort((a, b) => a.window_start.localeCompare(b.window_start))
    .at(-1);
}

export function holderName(label?: string | null): string {
  return label || "Я";
}

// When the year starts counting, if the bank does not show it yet.
export function yearFrom(perk: Pick<Perk, "schedule"> | undefined, year: unknown): string | undefined {
  return year ? undefined : perk?.schedule.year_from;
}

// «Премиум, остатки от 1 млн ₽»
export function tariffTitle(t: PerkTariff): string {
  return t.condition ? `${t.level}, ${t.condition.replace(/^./, (c) => c.toLowerCase())}` : t.level;
}

// «1 в месяц, 10 в год»
export function tariffLimits({ schedule: s }: PerkTariff): string {
  return [s.month_limit && `${s.month_limit} в месяц`, s.year_limit && `${s.year_limit} в год`].filter(Boolean).join(", ");
}
