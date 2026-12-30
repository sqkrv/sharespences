import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Perk as PerkInfo, type PerkHistoryQuota } from "../api/client";
import { BackButton, BankBadge, Btn, Card, Chip, ErrMsg, Section, Spinner } from "../components/ui";
import { Sheet } from "../components/Sheet";
import { todayISO } from "../lib";
import { currentOf, dayAfter, dayMonth, periodTitle, quoted, yearFrom } from "../perks";
import { PerkForm } from "./PerkForm";

// PV-02 «Привилегия» and PV-03 «История» (docs/specs/perks.md).
//
// The perk screen is numbers with steppers. Changing a month moves its year by
// the same difference, changing the year moves nothing else, and the server
// writes the ledger rows behind both. The history lists those rows.

const REMAINING = ["perks", "remaining"];

function historyKey(id: number, today: string) {
  return ["perks", "history", id, today];
}

export function usePerkHistory(id: number) {
  const today = todayISO();
  return useQuery({
    queryKey: historyKey(id, today),
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/perks/{id}/quotas", { params: { path: { id }, query: { on: today } } })),
  });
}

type History = NonNullable<ReturnType<typeof usePerkHistory>["data"]>;

// Taps go out one after another and the number changes at once; the server's
// answer is read back after the last of them.
function useSetRemaining(id: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: REMAINING,
    scope: { id: `perk-remaining-${id}` },
    mutationFn: async ({ q, left }: { q: PerkHistoryQuota; left: number }) =>
      unwrap(
        await api.PUT("/api/v1/perks/quotas/{id}/remaining", {
          params: { path: { id: q.id } },
          body: { remaining: left, on: todayISO() },
        }),
      ),
    onMutate: async ({ q, left }) => {
      const key = historyKey(id, todayISO());
      await qc.cancelQueries({ queryKey: key });
      qc.setQueryData<History>(key, (h) => {
        const was = h?.quotas?.find((o) => o.id === q.id)?.remaining;
        if (!h || was == null) return h;
        return {
          ...h,
          quotas: h.quotas!.map((o) =>
            o.id === q.id
              ? { ...o, remaining: left }
              : o.id === q.parent_quota_id
                ? { ...o, remaining: o.remaining + left - was }
                : o,
          ),
        };
      });
    },
    onSettled: () => {
      if (qc.isMutating({ mutationKey: REMAINING }) === 1) return qc.invalidateQueries({ queryKey: ["perks"] });
    },
  });
}

// The count can go below zero when more uses are recorded than the limit allows.
// The first «+» then lands on 0, the lowest number a bank can show.
function StepRow({ title, sub, q, onSet }: { title: string; sub: string; q: PerkHistoryQuota; onSet: (left: number) => void }) {
  const btn = "flex h-10 w-11 items-center justify-center text-[19px] font-bold text-accl active:bg-acc/15 disabled:opacity-30";
  return (
    <div className="flex min-h-[62px] items-center gap-3 border-t border-brd px-3.5 py-2 first:border-t-0">
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[15px] font-bold">{title}</span>
        <span className="block truncate text-[12px] font-medium text-tx3">{sub}</span>
      </span>
      <b className="flex-none text-[21px] font-extrabold" aria-live="polite">
        {q.remaining}
      </b>
      <span className="flex flex-none divide-x divide-brd2 overflow-hidden rounded-full bg-acc/15">
        <button type="button" className={btn} aria-label={`${title}: меньше`} disabled={q.remaining <= 0} onClick={() => onSet(q.remaining - 1)}>
          −
        </button>
        <button type="button" className={btn} aria-label={`${title}: больше`} disabled={q.remaining >= q.limit} onClick={() => onSet(Math.max(0, q.remaining + 1))}>
          +
        </button>
      </span>
    </div>
  );
}

function PeriodRow({ q, today, onOpen }: { q: PerkHistoryQuota; today: string; onOpen: () => void }) {
  return (
    <button
      type="button"
      onClick={onOpen}
      className="flex min-h-[52px] w-full items-center gap-3 border-t border-brd px-3.5 text-left first:border-t-0"
    >
      <span className="min-w-0 flex-1 truncate text-[15px] font-semibold">{periodTitle(q, today)}</span>
      <span className="flex-none text-[13px] font-medium text-tx3">
        <b className="text-[18px] font-extrabold text-tx">{q.remaining}</b> из {q.limit}
      </span>
      <span className="flex-none text-[13px] font-bold text-tx4">›</span>
    </button>
  );
}

function Who({ perk }: { perk: PerkInfo }) {
  return (
    <div className="flex items-center gap-2.5">
      <BankBadge name={perk.bank_name ?? ""} size={30} />
      <span className="min-w-0 truncate text-[15px] font-bold">{perk.bank_name}</span>
      {perk.client_label && <Chip>{perk.client_label}</Chip>}
    </div>
  );
}

// A period that has ended, opened to correct it. A year also lists its months.
function PastSheet({ id, quotas, today, onOpen, onClose, onSet, error }: {
  id: number;
  quotas: PerkHistoryQuota[];
  today: string;
  onOpen: (id: number) => void;
  onClose: () => void;
  onSet: (q: PerkHistoryQuota, left: number) => void;
  error: unknown;
}) {
  const q = quotas.find((o) => o.id === id);
  if (!q) return null;
  const year = quotas.find((o) => o.id === q.parent_quota_id);
  const months = quotas.filter((o) => o.parent_quota_id === id && o.window_start <= today);
  return (
    <Sheet onClose={onClose} title={periodTitle(q, today)} sid="PV-02.m">
      <Card className="overflow-hidden !bg-srf2">
        <StepRow title="Осталось" sub={`из ${q.limit}`} q={q} onSet={(left) => onSet(q, left)} />
        {year && (
          <div className="flex min-h-[52px] items-center gap-3 border-t border-brd px-3.5">
            <span className="min-w-0 flex-1 truncate text-[15px] font-semibold">За {periodTitle(year, today)}</span>
            <span className="flex-none text-[13px] font-medium text-tx3">
              <b className="text-[18px] font-extrabold text-tx">{year.remaining}</b> из {year.limit}
            </span>
          </div>
        )}
      </Card>
      {q.level === "month" && (
        <p className="mt-2 px-0.5 text-[12px] font-medium text-tx3">
          {year ? "Забытое списание вычтется из этого месяца и из года. " : ""}Текущий месяц не изменится.
        </p>
      )}
      {months.length > 0 && (
        <>
          <h2 className="mx-0.5 mb-2 mt-4 text-[15px] font-extrabold">Месяцы</h2>
          <Card className="overflow-hidden !bg-srf2">
            {months.map((m) => (
              <PeriodRow key={m.id} q={m} today={today} onOpen={() => onOpen(m.id)} />
            ))}
          </Card>
        </>
      )}
      <ErrMsg error={error} />
      <Btn variant="soft" className="mt-4 w-full" onClick={onClose}>
        Готово
      </Btn>
    </Sheet>
  );
}

const SHOWN = 3;

export default function Perk() {
  const id = Number(useParams().perkId);
  const today = todayISO();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const history = usePerkHistory(id);
  const set = useSetRemaining(id);
  const saving = useIsMutating({ mutationKey: REMAINING }) > 0;
  const [open, setOpen] = useState<number | null>(null);
  const [editing, setEditing] = useState(false);
  const [all, setAll] = useState(false);

  const drop = useMutation({
    mutationFn: async () =>
      unwrap(await api.DELETE("/api/v1/perks/{id}", { params: { path: { id }, query: { with_history: true } } })),
    onSuccess: () => {
      navigate("/perks", { replace: true });
      qc.removeQueries({ queryKey: ["perks", "history", id] });
      return qc.invalidateQueries({ queryKey: ["perks"] });
    },
  });

  const perk = history.data?.perk;
  // Newest first; a period opened ahead of time waits for its day.
  const quotas = [...(history.data?.quotas ?? [])]
    .filter((q) => q.window_start <= today)
    .sort((a, b) => b.window_start.localeCompare(a.window_start));
  const month = currentOf(quotas, "month", today);
  const year = currentOf(quotas, "year", today);
  const pastMonths = quotas.filter((q) => q.level === "month" && q.id !== month?.id);
  const pastYears = quotas.filter((q) => q.level === "year" && q.id !== year?.id);
  const from = yearFrom(perk, year);
  const put = (q: PerkHistoryQuota, left: number) => set.mutate({ q, left });

  return (
    <>
      <div className="flex items-center gap-2.5">
        <BackButton fallback="/perks" />
        <h1 className="min-w-0 flex-1 truncate text-[25px] font-extrabold tracking-tight">{perk?.name ?? "Привилегия"}</h1>
        {perk && (
          <button
            type="button"
            onClick={() => setEditing(true)}
            className="flex h-9 w-9 flex-none items-center justify-center rounded-xl bg-acc/15 text-lg font-bold text-accl"
            aria-label="Изменить или удалить"
          >
            ⋯
          </button>
        )}
      </div>

      {history.isPending && <Spinner />}
      <ErrMsg error={history.error ?? set.error} />

      {perk && (
        <>
          <Who perk={perk} />
          {perk.note && <p className="px-0.5 text-[13px] font-medium text-tx3">{perk.note}</p>}

          {month || year ? (
            <Section data-sid="PV-02.h">
              <h2 className="mx-0.5 mb-2 text-[15px] font-extrabold">Сколько осталось</h2>
              <Card className="overflow-hidden">
                {month && (
                  <StepRow title={periodTitle(month, today)} sub={`из ${month.limit}`} q={month} onSet={(n) => put(month, n)} />
                )}
                {year && (
                  <StepRow
                    title={periodTitle(year, today)}
                    sub={month ? `из ${year.limit}, считается сам` : `из ${year.limit}`}
                    q={year}
                    onSet={(n) => put(year, n)}
                  />
                )}
              </Card>
              {month?.shared_with && (
                <p className="mt-2 px-0.5 text-[12px] font-medium text-tx3">
                  Месяц общий с {quoted(month.shared_with)}, год у каждой привилегии свой.
                </p>
              )}
              {from && (
                <p className="mt-2 px-0.5 text-[12px] font-medium text-tx3">
                  Счёт за год начнётся {dayMonth(from)}. Если узнаешь остаток раньше, впиши его через ⋯.
                </p>
              )}
              {month && !month.parent_quota_id && !from && !year && (
                <p className="mt-2 px-0.5 text-[12px] font-medium text-tx3">Обновится {dayMonth(dayAfter(month.window_end))}.</p>
              )}
            </Section>
          ) : (
            <Card className="p-4">
              <p className="text-[15px] font-bold">Сейчас ничего не считается</p>
              <p className="mt-1 text-[13px] font-medium text-tx3">Укажи лимит, и новые месяцы и годы будут открываться сами.</p>
              <Btn className="mt-3 w-full" onClick={() => setEditing(true)}>
                Указать лимит
              </Btn>
            </Card>
          )}

          {pastMonths.length > 0 && (
            <Section data-sid="PV-02.c">
              <h2 className="mx-0.5 mb-2 text-[15px] font-extrabold">Прошлые месяцы</h2>
              <Card className="overflow-hidden">
                {pastMonths.slice(0, all ? undefined : SHOWN).map((q) => (
                  <PeriodRow key={q.id} q={q} today={today} onOpen={() => setOpen(q.id)} />
                ))}
                {!all && pastMonths.length > SHOWN && (
                  <button
                    type="button"
                    onClick={() => setAll(true)}
                    className="min-h-[46px] w-full border-t border-brd text-[13.5px] font-bold text-accl"
                  >
                    Показать все
                  </button>
                )}
              </Card>
            </Section>
          )}
          {pastYears.length > 0 && (
            <Section data-sid="PV-02.y">
              <h2 className="mx-0.5 mb-2 text-[15px] font-extrabold">Прошлые годы</h2>
              <Card className="overflow-hidden">
                {pastYears.map((q) => (
                  <PeriodRow key={q.id} q={q} today={today} onOpen={() => setOpen(q.id)} />
                ))}
              </Card>
            </Section>
          )}

          <Card>
            <Link to={`/perks/${id}/history`} className="flex min-h-[52px] items-center gap-3 px-3.5">
              <span className="flex-1 text-[15px] font-semibold">История</span>
              <span className="text-[13px] font-medium text-tx3">все записи</span>
              <span className="text-[13px] font-bold text-tx4">›</span>
            </Link>
          </Card>
        </>
      )}

      {open != null && (
        <PastSheet
          id={open}
          quotas={quotas}
          today={today}
          onOpen={setOpen}
          onClose={() => setOpen(null)}
          onSet={put}
          error={set.error}
        />
      )}
      {editing && perk && (
        <PerkForm perk={perk} yearKnown={year != null} onClose={() => setEditing(false)} onDone={() => setEditing(false)}>
          <Btn
            variant="danger"
            className="mt-2 w-full"
            disabled={drop.isPending || saving}
            onClick={() => confirm(`Удалить «${perk.name}» вместе со всей историей? Это не восстановить.`) && drop.mutate()}
          >
            Удалить привилегию
          </Btn>
          <ErrMsg error={drop.error} />
        </PerkForm>
      )}
    </>
  );
}

// ---------------------------------------------------------------- history

type Row = {
  key: string;
  date: string;
  order: number;
  title: string;
  note?: string;
  value: string;
  drop?: { kind: "event" | "snapshot"; id: number };
};

const signed = (n: number) => (n > 0 ? `+${n}` : `−${Math.abs(n)}`);

function rowsOf(h: History, today: string): Row[] {
  const levels = new Map((h.quotas ?? []).map((q) => [q.id, q]));
  // The year's own entries say so; a month's need no label.
  const where = (quotaID: number) => (levels.get(quotaID)?.level === "year" ? ", за год" : "");
  const rows: Row[] = [];
  for (const q of h.quotas ?? []) {
    if (q.window_start > today) continue;
    rows.push({
      key: `q${q.id}`,
      date: q.window_start,
      order: q.level === "year" ? -2 : -1,
      title: q.level === "year" ? "Новый год" : "Новый месяц",
      value: String(q.initial_size),
    });
  }
  for (const e of h.events ?? []) {
    const [title, value] = {
      use: ["Списание", signed(-e.qty)],
      grant: ["Подарок", signed(e.qty)],
      resize: ["Новый лимит", String(e.qty)],
      adjust: ["Исправлено по банку", signed(e.qty)],
    }[e.kind];
    rows.push({
      key: `e${e.id}`, date: e.event_date, order: e.id, title: title + where(e.quota_id), note: e.note, value,
      drop: { kind: "event", id: e.id },
    });
  }
  for (const s of h.snapshots ?? []) {
    rows.push({
      key: `s${s.id}`, date: s.observed_on, order: 0, title: "Остаток в банке" + where(s.quota_id), note: s.note,
      value: String(s.remaining), drop: { kind: "snapshot", id: s.id },
    });
  }
  return rows.sort((a, b) => b.date.localeCompare(a.date) || b.order - a.order);
}

export function PerkHistory() {
  const id = Number(useParams().perkId);
  const today = todayISO();
  const qc = useQueryClient();
  const history = usePerkHistory(id);
  const drop = useMutation({
    mutationFn: async (d: NonNullable<Row["drop"]>) => {
      const params = { params: { path: { id: d.id } } };
      return d.kind === "event"
        ? unwrap(await api.DELETE("/api/v1/perks/events/{id}", params))
        : unwrap(await api.DELETE("/api/v1/perks/snapshots/{id}", params));
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ["perks"] }),
  });

  const months: [string, Row[]][] = [];
  for (const r of history.data ? rowsOf(history.data, today) : []) {
    const title = periodTitle(
      { level: "month", window_start: `${r.date.slice(0, 7)}-01`, window_end: lastDay(r.date) },
      today,
    );
    if (months.at(-1)?.[0] !== title) months.push([title, []]);
    months.at(-1)![1].push(r);
  }

  return (
    <>
      <div className="flex items-center gap-2.5">
        <BackButton fallback={`/perks/${id}`} />
        <h1 className="min-w-0 flex-1 truncate text-[25px] font-extrabold tracking-tight">История</h1>
      </div>
      {history.isPending && <Spinner />}
      <ErrMsg error={history.error ?? drop.error} />
      {history.data && <Who perk={history.data.perk} />}
      {months.map(([title, rows]) => (
        <Section key={title} data-sid="PV-03.b">
          <h2 className="mx-0.5 mb-2 text-[15px] font-extrabold">{title}</h2>
          <Card className="overflow-hidden">
            {rows.map((r) => (
              <div key={r.key} className="flex min-h-[56px] items-center gap-3 border-t border-brd px-3.5 py-2 first:border-t-0">
                <span className="min-w-0 flex-1">
                  <span className="block text-[14.5px] font-semibold">{r.title}</span>
                  <span className="block text-[12px] font-medium text-tx3">{dayMonth(r.date)}</span>
                  {r.note && <span className="block text-[12px] font-medium text-tx3">{r.note}</span>}
                </span>
                <b className="flex-none text-[16px] font-bold">{r.value}</b>
                {r.drop ? (
                  <button
                    type="button"
                    aria-label={`Удалить: ${r.title}, ${dayMonth(r.date)}`}
                    disabled={drop.isPending}
                    onClick={() => confirm(`Удалить запись «${r.title}» от ${dayMonth(r.date)}?`) && drop.mutate(r.drop!)}
                    className="-mr-2 flex h-10 w-8 flex-none items-center justify-center text-[15px] font-bold text-tx4"
                  >
                    ×
                  </button>
                ) : (
                  <span className="-mr-2 w-8 flex-none" />
                )}
              </div>
            ))}
          </Card>
        </Section>
      ))}
    </>
  );
}

function lastDay(iso: string): string {
  const [y, m] = iso.split("-").map(Number);
  return `${iso.slice(0, 7)}-${new Date(y, m, 0).getDate()}`;
}
