import { useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { ApiError, UserError, api, unwrap, type Tier } from "../api/client";
import { useBanks, useClients, usePrograms, useTierMap } from "../hooks";
import { BackButton, BankBadge, Btn, Card, ErrMsg, Field, Input, Select, Spinner } from "../components/ui";
import { monthKey, normalizeTitle, plural, todayISO } from "../lib";

// CB-10 «Новый банк»: every bank a person has is ticked at once, each with
// the bank's ordinary tariff already set, and the next screen is the first
// bank's month. The same screen opens right after registration, where it asks
// «Какие карты у тебя есть?» and can be put off.

// The banks shown before searching. Anything else is behind «Найти другой банк».
const COMMON = ["Т-Банк", "Альфа-Банк", "ВТБ", "СберБанк", "Ozon Банк", "Яндекс Пэй", "Газпромбанк"];

// What a client most likely has when nothing is said: no subscription, and
// the lowest cap among those tariffs. An absent cap means unlimited.
function ordinaryTier(tiers: Tier[]): Tier | undefined {
  const cap = (t: Tier) => (t.cap_value ? parseFloat(t.cap_value) : Infinity);
  const free = tiers.filter((t) => !t.is_paid_subscription);
  return [...(free.length > 0 ? free : tiers)].sort((a, b) => (cap(a) === cap(b) ? a.id - b.id : cap(a) - cap(b)))[0];
}

export default function BankNew() {
  const [params] = useSearchParams();
  const location = useLocation();
  const requestTo = (location.state as { requestTo?: string } | null)?.requestTo;
  const banks = useBanks();
  const programs = usePrograms();
  const tierMap = useTierMap();
  const clients = useClients();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const asked = params.get("bank") ? Number(params.get("bank")) : null;
  const [picked, setPicked] = useState<number[]>(asked != null ? [asked] : []);
  const [tierChoice, setTierChoice] = useState<Record<number, number | null>>({});
  const [holder, setHolder] = useState("");
  const [searching, setSearching] = useState(false);
  const [query, setQuery] = useState("");

  const first = clients.data?.length === 0;

  const list = useMemo(() => {
    const all = banks.data ?? [];
    const q = normalizeTitle(query);
    if (searching) return all.filter((b) => !q || normalizeTitle(b.name).includes(q));
    const common = COMMON.map((n) => all.find((b) => b.name === n)).filter((b) => b != null);
    const extra = all.filter((b) => picked.includes(b.id) && !common.includes(b));
    return common.length > 0 ? [...common, ...extra] : all;
  }, [banks.data, query, searching, picked]);

  const tiersOf = (bankID: number) =>
    [...(tierMap.data?.values() ?? [])].filter((ti) => ti.program.bank_id === bankID).map((ti) => ti.tier);
  const tierOf = (bankID: number) =>
    bankID in tierChoice ? tierChoice[bankID] : (ordinaryTier(tiersOf(bankID))?.id ?? null);

  // «Кешбэк неизвестен» is a statement about the catalog, so it needs the
  // catalog to have answered.
  const unknownProgram = (bankID: number) => programs.data != null && !programs.data.some((p) => p.bank_id === bankID);

  // Banks written by an earlier attempt that failed part-way: they are not
  // sent again.
  const done = useRef<Record<string, number>>({});
  const create = useMutation({
    mutationFn: async () => {
      const label = holder.trim();
      const ids: number[] = [];
      for (const bankID of picked) {
        const key = `${bankID}|${label}`;
        const tierID = tierOf(bankID);
        try {
          done.current[key] ??= unwrap(
            await api.POST("/api/v1/bank-clients", {
              body: { bank_id: bankID, ...(label ? { label } : {}), ...(tierID != null ? { program_tier_id: tierID } : {}) },
            }),
          ).id;
        } catch (e) {
          if (picked.length > 1 && e instanceof ApiError) {
            throw new UserError(`${banks.data?.find((b) => b.id === bankID)?.name}: ${e.message}`);
          }
          throw e;
        }
        ids.push(done.current[key]);
      }
      return ids;
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["overview"] });
      qc.invalidateQueries({ queryKey: ["clients"] });
    },
    // Straight into the first bank's month: a bank without its categories is
    // a grey row in the feed. The others wait there on one card. replace: the
    // spent form must not be what «назад» returns to.
    onSuccess: (ids) => navigate(`/periods/new?client=${ids[0]}&month=${monthKey(todayISO())}`, { replace: true }),
  });

  if (banks.isPending || clients.isPending) return <Spinner />;
  // The catalog IS this screen, so its failure is reported instead of an
  // empty list.
  if (banks.data == null) return <ErrMsg error={banks.error} />;

  const toggle = (id: number) => setPicked((p) => (p.includes(id) ? p.filter((x) => x !== id) : [...p, id]));

  return (
    <>
      {first ? (
        <div className="flex justify-end">
          <button type="button" className="px-1 py-1.5 text-sm font-semibold text-accl" onClick={() => navigate("/", { replace: true })}>
            Позже
          </button>
        </div>
      ) : (
        <div className="flex items-center gap-2.5">
          <BackButton fallback="/banks" />
          <h1 className="min-w-0 flex-1 text-xl font-extrabold tracking-tight">Новый банк</h1>
        </div>
      )}

      {requestTo && (
        <Card className="flex items-center gap-3 px-3.5 py-3" data-sid="CB-10.b">
          <span className="flex h-9 w-9 flex-none items-center justify-center rounded-full bg-acc/20 text-sm font-extrabold text-accl">
            {[...requestTo][0].toUpperCase()}
          </span>
          <span className="min-w-0 flex-1">
            <span className="block text-sm font-bold">Заявка отправлена</span>
            <span className="block truncate text-[11px] font-medium text-tx4">{requestTo}, ждём ответа</span>
          </span>
        </Card>
      )}

      {first && (
        <div className="px-0.5">
          <h1 className="text-[24px] leading-tight font-extrabold tracking-tight">
            {requestTo ? "А какие карты у тебя?" : "Какие карты у тебя есть?"}
          </h1>
          <p className="mt-1 text-[13px] font-medium text-tx3">Отметь все банки сразу.</p>
        </div>
      )}

      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          create.mutate();
        }}
      >
        {searching && (
          <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Название банка" autoFocus aria-label="Название банка" />
        )}
        <Card className="divide-y divide-brd/70 overflow-hidden" data-sid="CB-10.a">
          {list.length === 0 && <p className="px-3 py-4 text-center text-xs font-medium text-tx4">Такого банка пока нет</p>}
          {list.map((b) => {
            const active = picked.includes(b.id);
            const tiers = tiersOf(b.id);
            return (
              <div key={b.id}>
                <button
                  type="button"
                  role="checkbox"
                  aria-checked={active}
                  onClick={() => toggle(b.id)}
                  className="flex w-full items-center gap-3 px-3.5 py-3 text-left"
                >
                  <BankBadge name={b.name} size={28} color={b.color_hex} />
                  <span className="min-w-0 flex-1 truncate text-sm font-bold">{b.name}</span>
                  <span
                    className={`flex h-[22px] w-[22px] flex-none items-center justify-center rounded-full text-[12px] font-extrabold text-white ${active ? "bg-acc" : "border-[1.5px] border-dash"}`}
                  >
                    {active && "✓"}
                  </span>
                </button>
                {active && tiers.length > 0 && (
                  <label className="-mt-1 flex items-center gap-2 pr-3.5 pb-3 pl-[54px] text-[12px] font-medium text-tx3">
                    Тариф
                    <span className="min-w-0 flex-1">
                      <Select
                        className="!py-1.5 text-[12px]"
                        value={tierOf(b.id) ?? ""}
                        onChange={(e) => setTierChoice((t) => ({ ...t, [b.id]: e.target.value ? Number(e.target.value) : null }))}
                      >
                        {tiers.map((t) => (
                          <option key={t.id} value={t.id}>
                            {t.name}
                          </option>
                        ))}
                        <option value="">не знаю</option>
                      </Select>
                    </span>
                  </label>
                )}
                {active && unknownProgram(b.id) && (
                  <p className="-mt-1 pr-3.5 pb-3 pl-[54px] text-[11px] leading-snug font-medium text-tx4">
                    Правил кешбэка этого банка у нас ещё нет. Категории и лимит можно вписать вручную.
                  </p>
                )}
              </div>
            );
          })}
        </Card>
        {!searching && (
          <button type="button" className="w-full py-1 text-center text-sm font-semibold text-accl" onClick={() => setSearching(true)}>
            Найти другой банк
          </button>
        )}

        {/* The first cards are one's own; whose card it is becomes a question
            only when there may be a second person. */}
        {!first && (
          <Field label="Чья карта">
            <Input value={holder} onChange={(e) => setHolder(e.target.value)} placeholder="Я" />
          </Field>
        )}

        <div className="sticky bottom-[calc(max(env(safe-area-inset-bottom),10px)+70px)] z-10">
          <Btn type="submit" className="w-full !py-3" disabled={picked.length === 0 || tierMap.isPending || create.isPending}>
            {picked.length === 0 ? "Отметь хотя бы один банк" : `Продолжить, ${picked.length} ${plural(picked.length, "банк", "банка", "банков")}`}
          </Btn>
        </div>
        {picked.length > 0 && <p className="px-0.5 text-[11px] font-medium text-tx4">Тариф можно сменить потом.</p>}
        <ErrMsg error={create.error} />
      </form>
    </>
  );
}
