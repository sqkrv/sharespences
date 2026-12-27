import { useState } from "react";
import { createPortal } from "react-dom";
import type { Program, Schemas } from "../api/client";
import { usePrograms } from "../hooks";
import { dayWords, groupDigits } from "../lib";
import { Sheet } from "./Sheet";
import { BankBadge, Pct } from "./ui";

// What a bank's points are worth (W-06): a note under the percent in the card
// lists, a line on the bank's own screen (CB-03), and the sheet both open. The
// value belongs to the way the points are spent, so the sheet lists every way
// with its own rate. Nothing here converts a percent or a total, and ranking
// never reads it.

type PointsUse = Schemas["PointsUseDTO"];

const KIND_RU: Record<PointsUse["kind"], string> = { discount: "Скидка на покупки", rubles: "В рубли" };

type Rated = { rub_per_point: string };

// «0,5–1 ₽», or «1 ₽» when every rate is the same.
function rateRange(rows: Rated[]): string {
  const rates = rows.map((r) => r.rub_per_point).sort((a, b) => Number(a) - Number(b));
  const [low, high] = [rates[0], rates[rates.length - 1]];
  return `${low === high ? "" : `${groupDigits(low)}–`}${groupDigits(high)} ₽`;
}

// СберСпасибо calls its points бонусы.
const pointWord = (p: Program) => (p.points_label?.startsWith("бонус") ? "бонус" : "балл");

function Facts({ rows }: { rows: [string, React.ReactNode][] }) {
  return (
    <dl className="space-y-1.5">
      {rows
        .filter(([, value]) => value)
        .map(([label, value]) => (
          <div key={label} className="flex items-baseline gap-2">
            <dt className="w-[76px] flex-none text-[10px] font-medium tracking-[.06em] text-tx4 uppercase">{label}</dt>
            <dd className="min-w-0 flex-1 text-[12.5px] leading-snug font-semibold text-tx2">{value}</dd>
          </div>
        ))}
    </dl>
  );
}

// One way to spend the points: its rate at a glance, the terms on tap. Several
// rows when the rate depends on the tariff; the terms are the same in each.
function UseRow({ rows, startOpen }: { rows: PointsUse[]; startOpen: boolean }) {
  const [open, setOpen] = useState(startOpen);
  const u = rows[0];
  const gist =
    (rows.length > 1 && "зависит от подписки") || u.condition || (u.minimum && `минимум ${u.minimum}`) || u.spending_limit || u.note;
  const head = (
    <>
      <span className="min-w-0 flex-1">
        <span className="block text-[13px] leading-snug font-bold">{u.title}</span>
        {!open && gist && <span className="block truncate text-[11px] font-medium text-tx3">{gist}</span>}
      </span>
      <span className="flex-none text-[15px] font-extrabold tracking-tight whitespace-nowrap text-mint">{rateRange(rows)}</span>
    </>
  );
  if (!gist) return <div className="flex items-center gap-2.5 border-t border-brd2 py-2.5 pr-[35px] pl-3 first:border-t-0">{head}</div>;
  return (
    <div className="border-t border-brd2 first:border-t-0">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2.5 px-3 py-2.5 text-left">
        {head}
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="var(--t-accl)" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" className={`flex-none ${open ? "rotate-180" : ""}`}>
          <path d="M5 9l7 7 7-7" />
        </svg>
      </button>
      {open && (
        <div className="space-y-2.5 px-3 pb-3">
          {rows.length > 1 && (
            <dl className="space-y-1">
              {rows.map((r) => (
                <div key={r.tariff} className="flex items-baseline gap-3 text-[12.5px] leading-snug font-semibold">
                  <dt className="min-w-0 flex-1 text-tx2">{r.tariff}</dt>
                  <dd className="flex-none text-mint">{rateRange([r])}</dd>
                </div>
              ))}
            </dl>
          )}
          <Facts
            rows={[
              ["Условие", u.condition],
              ["Минимум", u.minimum],
              ["Лимит", u.spending_limit],
              ["Детали", u.note],
            ]}
          />
        </div>
      )}
    </div>
  );
}

function PointsSheet({ program: p, onClose }: { program: Program; onClose: () => void }) {
  const uses = p.points_uses ?? [];
  const kinds = [...new Set(uses.map((u) => u.kind))];
  const titles = [...new Set(uses.map((u) => u.title))];
  // Out of the list: a row's stacking context would hold it under the navbar.
  return createPortal(
    <Sheet onClose={onClose} title={`Сколько стоит ${pointWord(p)}`} sid="W-06.c">
      <div className="space-y-3 pb-1">
        <div className="flex items-center gap-2.5">
          <BankBadge name={p.bank_name ?? ""} size={30} />
          <div className="min-w-0">
            <p className="text-[14px] leading-tight font-bold">{p.bank_name}</p>
            <p className="text-[11.5px] font-semibold text-pts">{p.points_label}</p>
          </div>
        </div>
        {kinds.map((kind) => (
          <div key={kind} className="space-y-1.5">
            <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">{KIND_RU[kind]}</p>
            <div className="rounded-2xl border border-brd2 bg-srf2">
              {titles
                .map((title) => uses.filter((u) => u.kind === kind && u.title === title))
                .filter((rows) => rows.length > 0)
                .map((rows) => (
                  <UseRow key={rows[0].title} rows={rows} startOpen={titles.length === 1} />
                ))}
            </div>
          </div>
        ))}
        <div className="space-y-3 px-0.5 pt-1">
          <Facts
            rows={[
              ["Сгорают", p.points_expiry],
              ["Актуально", p.points_checked_on && `на ${dayWords(p.points_checked_on)}`],
            ]}
          />
          {p.points_rules_url && (
            <a href={p.points_rules_url} target="_blank" rel="noreferrer" className="inline-block text-[12px] font-semibold text-accl">
              Правила банка ›
            </a>
          )}
        </div>
      </div>
    </Sheet>,
    document.body,
  );
}

function usePointsProgram(bank: string): Program | undefined {
  const programs = usePrograms();
  const p = (programs.data ?? []).find((x) => x.bank_name === bank);
  return p?.points_uses?.length ? p : undefined;
}

type RateEntry = { bank_name: string; percent?: string | null; currency_kind?: string; friend_name?: string };

// «балл 0,5–1 ₽»: the range over every way, on a row that is the user's own
// and pays points.
export function PointsRate({ entry: e }: { entry: RateEntry }) {
  const program = usePointsProgram(e.bank_name);
  const p = e.currency_kind === "points" && !e.friend_name ? program : undefined;
  const [open, setOpen] = useState(false);
  if (!p) return null;
  return (
    <>
      {/* Above the row's own tap area; the padding is the finger's, not the eye's. */}
      <button
        type="button"
        data-sid="W-06.a"
        onClick={() => setOpen(true)}
        className="relative z-20 -mr-2 -mb-2.5 -ml-4 pt-1 pr-2 pb-2.5 pl-4 text-[10.5px] font-semibold whitespace-nowrap text-accl"
      >
        {pointWord(p)} {rateRange(p.points_uses ?? [])}
      </button>
      {open && <PointsSheet program={p} onClose={() => setOpen(false)} />}
    </>
  );
}

// The percent of a card-list row, with what a point is worth under it.
export function PctRate({
  entry: e,
  unpicked,
  className = "",
}: {
  entry: RateEntry;
  unpicked?: boolean;
  className?: string;
}) {
  return (
    <span className="flex flex-none flex-col items-end leading-tight">
      <Pct percent={e.percent} currency={e.currency_kind} unpicked={unpicked} className={className} />
      <PointsRate entry={e} />
    </span>
  );
}

// The rate in one line, for the bank's own screen.
export function PointsLine({ bank, className = "" }: { bank: string; className?: string }) {
  const p = usePointsProgram(bank);
  const [open, setOpen] = useState(false);
  if (!p?.points_summary) return null;
  return (
    <>
      <button
        type="button"
        data-sid="W-06.b"
        onClick={() => setOpen(true)}
        className={`flex w-full items-center gap-2 text-left text-[12px] leading-snug font-semibold text-accl ${className}`}
      >
        <span className="min-w-0 flex-1">{p.points_summary}</span>
        <span className="flex-none">›</span>
      </button>
      {open && <PointsSheet program={p} onClose={() => setOpen(false)} />}
    </>
  );
}
