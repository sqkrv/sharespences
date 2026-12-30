import { useMemo, useState } from "react";
import { useClients, usePeriods } from "../hooks";
import { BankBadge, Chevron, Chip } from "./ui";
import { Sheet } from "./Sheet";
import { MONTHS_NOM, fmtMonthYear, midMonthISO, monthKey, monthNameOf, pad2, todayISO } from "../lib";

// The feed header's month chip (W-01), redesigned as a bottom sheet: one row
// per month, each carrying the user's bank clients as logos — bright = the
// month's menu is entered (offer rows exist), dim = not. ANY month up to next
// month stays selectable — backfilling needs months with no data yet
// (2026-07-15). The quarter case falls out of period coverage: an МКБ period
// spanning июль–сентябрь lights МКБ in all three rows.
//
// `compact` is for a header that has a name of its own: the year is said only
// where the month's name is not enough, and a month other than the current one
// is coloured, because nothing else there says which month is shown.
export function MonthPicker({
  value,
  onChange,
  compact = false,
}: {
  value: string; // mid-month ISO the overview API's ?date= accepts
  onChange: (iso: string) => void;
  compact?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [year, setYear] = useState(() => Number(value.slice(0, 4)));
  const clients = useClients();
  const periods = usePeriods();

  const selectedKey = monthKey(value);
  const currentKey = monthKey(todayISO());
  const now = new Date();
  const next = new Date(now.getFullYear(), now.getMonth() + 1, 1);
  const maxKey = `${next.getFullYear()}-${pad2(next.getMonth() + 1)}`;

  // client id → months its periods cover with a non-empty menu.
  const filled = useMemo(() => {
    const m = new Map<number, Set<string>>();
    for (const p of periods.data ?? []) {
      if (!p.offer_count) continue;
      let d = new Date(Number(p.period_start.slice(0, 4)), Number(p.period_start.slice(5, 7)) - 1, 1);
      const end = new Date(Number(p.period_end.slice(0, 4)), Number(p.period_end.slice(5, 7)) - 1, 1);
      const set = m.get(p.bank_client_id) ?? new Set<string>();
      while (d <= end) {
        set.add(`${d.getFullYear()}-${pad2(d.getMonth() + 1)}`);
        d = new Date(d.getFullYear(), d.getMonth() + 1, 1);
      }
      m.set(p.bank_client_id, set);
    }
    return m;
  }, [periods.data]);

  const dataYears = [...filled.values()].flatMap((s) => [...s]).map((k) => Number(k.slice(0, 4)));
  const minYear = Math.min(now.getFullYear() - 1, Number(selectedKey.slice(0, 4)), ...dataYears);
  const maxYear = Math.max(next.getFullYear(), Number(selectedKey.slice(0, 4)));

  const roster = clients.data ?? [];
  // A bank with two держателя shows its logo twice — the corner initial
  // (Я/М) says whose client each one is; single-client banks stay clean
  // (design v2, 2026-08-07).
  const bankCount = new Map<number, number>();
  for (const c of roster) bankCount.set(c.bank_id, (bankCount.get(c.bank_id) ?? 0) + 1);
  const initialOf = (label?: string | null) => (label?.trim() || "Я")[0].toUpperCase();

  return (
    <>
      <button
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        data-sid="W-01"
        onClick={() => {
          setYear(Number(value.slice(0, 4)));
          setOpen(true);
        }}
        className={`flex flex-none items-center gap-1.5 rounded-[11px] px-2.5 py-1.5 text-[13px] font-bold ${
          compact && selectedKey !== currentKey ? "bg-acc/20 text-accl ring-1 ring-acc/50 ring-inset" : "bg-inset text-tx"
        }`}
      >
        {compact && (selectedKey === maxKey || selectedKey.slice(0, 4) === currentKey.slice(0, 4)) ? <span className="capitalize">{monthNameOf(value)}</span> : fmtMonthYear(new Date(Number(value.slice(0, 4)), Number(value.slice(5, 7)) - 1))}
        <Chevron open={open} />
      </button>

      {open && (
        <Sheet onClose={() => setOpen(false)} title="Месяц" sid="W-01">
          <div className="mb-2 flex items-center justify-between">
            <button
              type="button"
              disabled={year <= minYear}
              onClick={() => setYear(year - 1)}
              className="flex h-7 w-7 items-center justify-center rounded-lg border border-brd2 bg-srf2 text-tx3 disabled:opacity-30"
            >
              ‹
            </button>
            <span className="text-sm font-bold">{year}</span>
            <button
              type="button"
              disabled={year >= maxYear}
              onClick={() => setYear(year + 1)}
              className="flex h-7 w-7 items-center justify-center rounded-lg border border-brd2 bg-srf2 text-tx3 disabled:opacity-30"
            >
              ›
            </button>
          </div>
          <div className="space-y-1.5">
            {MONTHS_NOM.map((name, m) => {
              const key = `${year}-${pad2(m + 1)}`;
              const isFuture = key > maxKey; // beyond next month → not real data yet
              const isNext = key === maxKey;
              const isSelected = key === selectedKey;
              const fills = roster.map((c) => filled.get(c.id)?.has(key) ?? false);
              const filledCount = fills.filter(Boolean).length;
              const cls = isSelected
                ? "border border-acc shadow-[0_10px_26px_-14px_rgba(139,111,255,.5)]"
                : isNext && filledCount === 0
                  ? "border border-dashed border-dash bg-srf/60"
                  : "border border-brd bg-srf";
              return (
                <button
                  key={key}
                  type="button"
                  disabled={isFuture && !isNext}
                  onClick={() => {
                    onChange(midMonthISO(year, m));
                    setOpen(false);
                  }}
                  className={`flex w-full flex-wrap items-center gap-2.5 rounded-[13px] px-3 py-2.5 text-left disabled:opacity-35 ${cls}`}
                >
                  <span className="flex-none text-[13.5px] font-semibold text-tx2 capitalize">
                    {name}
                    {key === currentKey && (
                      <span className="ml-1.5 align-[2px]">
                        <Chip tone="friend">сейчас</Chip>
                      </span>
                    )}
                  </span>
                  {roster.length > 0 && !isFuture && (
                    // The strip takes the slack and wraps inside it. A roster
                    // of sixteen клиентов is wider than any phone, and while
                    // the name was the flexible half the logos ran straight
                    // over it (the name has nothing to truncate into).
                    <span className="flex min-w-0 flex-1 flex-wrap justify-end gap-1.5">
                      {roster.map((c, i) => (
                        <span key={c.id} className={`relative ${fills[i] ? "" : "opacity-25 saturate-[.3]"}`}>
                          <BankBadge name={c.bank_name ?? ""} size={16} />
                          {(bankCount.get(c.bank_id) ?? 0) > 1 && (
                            <span className="absolute -right-1 -bottom-1 flex h-2.5 w-2.5 items-center justify-center rounded-[4px] bg-dash text-[6.5px] font-extrabold text-tx">
                              {initialOf(c.label)}
                            </span>
                          )}
                        </span>
                      ))}
                    </span>
                  )}
                  {roster.length > 0 && !isFuture && !(isNext && filledCount === 0) && (
                    <span className="ml-auto flex-none text-[10.5px] font-semibold text-tx4">
                      {filledCount} из {roster.length}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
          <p className="mt-2 px-0.5 text-[10px] leading-snug font-medium text-tx4">
            Логотип — клиент банка, не банк: два держателя — банк дважды, с инициалом в углу. Яркий — категории добавлены, погасший — нет. Любой месяц до следующего можно открыть и заполнить.
          </p>
        </Sheet>
      )}
    </>
  );
}
