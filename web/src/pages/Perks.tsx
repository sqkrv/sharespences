import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Perk, type PerkQuota } from "../api/client";
import { BackButton, BankBadge, Btn, Card, ErrMsg, Section, Spinner } from "../components/ui";
import { todayISO } from "../lib";
import { currentOf, dayAfter, dayMonth, holderName, perkEmoji, yearFrom } from "../perks";
import { PerkForm } from "./PerkForm";

// PV-01 «Привилегии — обзор» (docs/specs/perks.md): a row per perk, grouped by
// держатель. The big number is this month's balance and «−» takes one off with
// an undo toast. Everything rarer is on the perk's own screen.

function PerkRow({ perk, quotas, today, busy, onSpend }: {
  perk: Perk;
  quotas: PerkQuota[];
  today: string;
  busy: boolean;
  onSpend: (quotaID: number) => void;
}) {
  const month = currentOf(quotas, "month", today);
  const year = currentOf(quotas, "year", today);
  const main = month ?? year;
  const from = yearFrom(perk, year);
  const emoji = perkEmoji(perk.name);

  let sub = "Лимит не задан";
  if (main && main.remaining <= 0) sub = `Обновится ${dayMonth(dayAfter(main.window_end))}`;
  else if (month && year) sub = `За год осталось ${year.remaining}`;
  else if (from) sub = `Год с ${dayMonth(from)}`;
  else if (main) sub = `До ${dayMonth(main.window_end)}`;

  return (
    <div className="flex items-center gap-2.5 border-t border-brd px-3.5 first:border-t-0" data-sid="PV-01.b">
      <Link to={`/perks/${perk.id}`} className="flex min-h-[62px] min-w-0 flex-1 items-center gap-3 py-2">
        <BankBadge name={perk.bank_name ?? ""} size={34} />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-2 text-[15px] font-bold">
            {emoji && <span aria-hidden="true">{emoji}</span>}
            <span className="truncate">{perk.name}</span>
          </span>
          <span className="block truncate text-[12px] font-medium text-tx3">{sub}</span>
        </span>
        {main && (
          <span className="flex-none text-[13px] font-medium text-tx3">
            <b className={`text-[21px] font-extrabold ${main.remaining > 0 ? "text-tx" : "text-tx4"}`}>{main.remaining}</b> из{" "}
            {main.limit}
          </span>
        )}
      </Link>
      {main && main.remaining > 0 && (year?.remaining ?? 1) > 0 && (
        <button
          type="button"
          disabled={busy}
          onClick={() => onSpend(main.id)}
          aria-label={`Списать: ${perk.name}, ${holderName(perk.client_label)}`}
          className="flex h-10 w-10 flex-none items-center justify-center rounded-full bg-acc/15 text-[20px] font-bold text-accl transition active:scale-95 disabled:opacity-40"
          data-sid="PV-01.u"
        >
          −
        </button>
      )}
    </div>
  );
}

export default function Perks() {
  const qc = useQueryClient();
  const [creating, setCreating] = useState(false);
  // «−» is instant, so the safety net is an offer to take it back.
  const [undo, setUndo] = useState<number | null>(null);

  // «Сегодня» приходит с клиента: серверные сутки — UTC, и новый месяц должен
  // открыться по местному дню.
  const today = todayISO();
  const overview = useQuery({
    queryKey: ["perks", "overview", today],
    queryFn: async () => unwrap(await api.GET("/api/v1/perks/overview", { params: { query: { on: today } } })) ?? [],
  });
  const perks = useQuery({
    queryKey: ["perks", "list"],
    queryFn: async () => unwrap(await api.GET("/api/v1/perks")) ?? [],
  });

  const spend = useMutation({
    mutationFn: async (quotaID: number) =>
      unwrap(
        await api.POST("/api/v1/perks/quotas/{id}/events", {
          params: { path: { id: quotaID } },
          body: { kind: "use", qty: 1, event_date: todayISO() },
        }),
      ),
    onSuccess: async (e) => {
      setUndo(e.id);
      await qc.invalidateQueries({ queryKey: ["perks"] });
    },
  });
  const undoSpend = useMutation({
    mutationFn: async (id: number) => unwrap(await api.DELETE("/api/v1/perks/events/{id}", { params: { path: { id } } })),
    onSuccess: async () => {
      setUndo(null);
      await qc.invalidateQueries({ queryKey: ["perks"] });
    },
  });
  useEffect(() => {
    if (undo == null) return;
    const t = setTimeout(() => setUndo(null), 6000);
    return () => clearTimeout(t);
  }, [undo]);

  const quotasOf = new Map(
    (overview.data ?? []).flatMap((c) =>
      (c.perks ?? []).map((p) => [p.perk_id, (p.quotas ?? []).flatMap((q) => [q, ...(q.children ?? [])])] as const),
    ),
  );
  // «Я» first, then the others by name.
  const groups = new Map<string, Perk[]>();
  for (const p of perks.data ?? []) {
    const who = holderName(p.client_label);
    groups.set(who, [...(groups.get(who) ?? []), p]);
  }
  const holders = [...groups].sort(([a], [b]) => (a === "Я" ? -1 : b === "Я" ? 1 : a.localeCompare(b, "ru")));
  const loaded = overview.data != null && perks.data != null;

  return (
    <>
      <div className="flex items-center gap-2.5">
        <BackButton fallback="/services" />
        <h1 className="min-w-0 flex-1 text-[25px] font-extrabold tracking-tight">Привилегии</h1>
        <button
          type="button"
          onClick={() => setCreating(true)}
          className="flex h-9 w-9 flex-none items-center justify-center rounded-xl bg-acc/15 text-lg font-bold text-accl"
          aria-label="Новая привилегия"
        >
          +
        </button>
      </div>

      {(overview.isPending || perks.isPending) && <Spinner />}
      <ErrMsg error={overview.error ?? perks.error ?? spend.error ?? undoSpend.error} />

      {loaded && holders.length === 0 && (
        <Card className="p-5 text-center" data-sid="PV-01.empty">
          <p className="text-[30px] leading-none">🎟️</p>
          <p className="mt-2.5 text-base font-extrabold">Пока пусто</p>
          <p className="mt-1.5 text-[13px] font-medium leading-relaxed text-tx3">
            Такси, бизнес-залы, преференции: всё, что банк даёт несколько раз в месяц или в год.
          </p>
          <Btn className="mt-3.5 w-full" onClick={() => setCreating(true)}>
            Добавить привилегию
          </Btn>
        </Card>
      )}

      {loaded &&
        holders.map(([who, list]) => (
          <Section key={who} data-sid="PV-01.a">
            <h2 className="mx-0.5 mb-2 text-[15px] font-extrabold">{who}</h2>
            <Card className="overflow-hidden">
              {list.map((p) => (
                <PerkRow
                  key={p.id}
                  perk={p}
                  quotas={quotasOf.get(p.id) ?? []}
                  today={today}
                  busy={spend.isPending}
                  onSpend={(id) => spend.mutate(id)}
                />
              ))}
            </Card>
          </Section>
        ))}

      {undo != null && (
        <div role="status" className="fixed inset-x-0 bottom-24 z-40 flex justify-center px-4">
          <div className="flex w-full max-w-md items-center gap-3 rounded-2xl border border-brd2 bg-srf py-1 pl-4 pr-1.5 shadow-[0_16px_40px_-18px_rgba(0,0,0,.7)]">
            <span className="min-w-0 flex-1 text-[14px] font-semibold">Списано 1</span>
            <button
              type="button"
              className="min-h-10 flex-none px-3 text-[14px] font-bold text-accl"
              disabled={undoSpend.isPending}
              onClick={() => undoSpend.mutate(undo)}
            >
              Вернуть
            </button>
          </div>
        </div>
      )}

      {creating && <PerkForm onClose={() => setCreating(false)} onDone={() => setCreating(false)} />}
    </>
  );
}
