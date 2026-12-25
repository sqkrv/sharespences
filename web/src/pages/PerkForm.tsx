import { useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Perk, type PerkTariff } from "../api/client";
import { BankBadge, Btn, Card, ErrMsg, Field, Input, Select } from "../components/ui";
import { Sheet } from "../components/Sheet";
import { useBanks, useClients } from "../hooks";
import { MONTHS_GEN, MONTHS_NOM, pad2, todayISO } from "../lib";
import { dayMonth, holderName, perkEmoji, quoted, tariffLimits, tariffTitle } from "../perks";

const DAYS = Array.from({ length: 28 }, (_, i) => i + 1);

const num = (s: string) => (s === "" ? undefined : Number(s));

function NumField({ label, value, onChange, placeholder }: { label: string; value: string; onChange: (v: string) => void; placeholder: string }) {
  return (
    <Field label={label}>
      <Input
        inputMode="numeric"
        maxLength={5}
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value.replace(/\D/g, ""))}
      />
    </Field>
  );
}

const Pair = ({ children }: { children: ReactNode }) => <div className="grid grid-cols-2 gap-2.5">{children}</div>;

// The bank's own limits by service level. A tap fills the form.
function TariffSheet({ bank, tariffs, onPick, onClose }: {
  bank: string;
  tariffs: PerkTariff[];
  onPick: (t: PerkTariff) => void;
  onClose: () => void;
}) {
  const groups = new Map<string, PerkTariff[]>();
  for (const t of tariffs) groups.set(tariffTitle(t), [...(groups.get(tariffTitle(t)) ?? []), t]);
  return (
    <Sheet onClose={onClose} title={`Тарифы ${bank}`} sid="PV-01.t">
      <div className="space-y-4">
        {[...groups].map(([title, rows]) => (
          <section key={title}>
            <h2 className="mx-0.5 mb-2 text-[14px] font-extrabold">{title}</h2>
            <Card className="overflow-hidden !bg-srf2">
              {rows.map((t) => (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => onPick(t)}
                  className="flex min-h-[56px] w-full items-center gap-3 border-t border-brd px-3.5 py-2 text-left first:border-t-0"
                >
                  <span className="w-6 flex-none text-center text-[17px]" aria-hidden="true">
                    {perkEmoji(t.name)}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block text-[15px] font-bold">{t.name}</span>
                    <span className="block text-[12px] font-medium text-tx3">{tariffLimits(t)}</span>
                  </span>
                </button>
              ))}
            </Card>
          </section>
        ))}
        <Btn variant="soft" className="w-full" onClick={onClose}>
          Назад
        </Btn>
      </div>
    </Sheet>
  );
}

// The one form of the module: adds a perk, or edits it when `perk` is given.
// Only the name and one limit are needed. Everything a period needs later
// follows from these fields, so there is no form for opening one.
export function PerkForm({
  perk,
  yearKnown = false,
  onClose,
  onDone,
  children,
}: {
  perk?: Perk;
  yearKnown?: boolean;
  onClose: () => void;
  onDone: () => void;
  children?: ReactNode;
}) {
  const qc = useQueryClient();
  const banks = useBanks();
  const clients = useClients();
  const s = perk?.schedule;
  const str = (n?: number) => (n == null ? "" : String(n));

  const [bankID, setBankID] = useState("");
  const [picked, setPicked] = useState("");
  const [name, setName] = useState(perk?.name ?? "");
  const [monthLimit, setMonthLimit] = useState(str(s?.month_limit));
  const [yearLimit, setYearLimit] = useState(str(s?.year_limit));
  const [monthLeft, setMonthLeft] = useState("");
  const [yearLeft, setYearLeft] = useState("");
  const [monthDay, setMonthDay] = useState(s?.month_start_day ?? 1);
  const [yearDay, setYearDay] = useState(s?.year_start_day ?? 1);
  const [yearMonth, setYearMonth] = useState(s?.year_start_month ?? 1);
  const [note, setNote] = useState(perk?.note ?? "");
  const [picking, setPicking] = useState(false);
  const [tariff, setTariff] = useState<PerkTariff | null>(null);
  const bankOf = perk?.bank_id ?? Number(bankID);
  const tariffs = useQuery({
    queryKey: ["perks", "tariffs", bankOf],
    enabled: bankOf > 0,
    queryFn: async () => unwrap(await api.GET("/api/v1/perks/tariffs", { params: { query: { bank_id: bankOf } } })) ?? [],
  });
  const perks = useQuery({
    queryKey: ["perks", "list"],
    queryFn: async () => unwrap(await api.GET("/api/v1/perks")) ?? [],
  });

  // Every field stays editable; the counts left are the user's own and start over.
  const fill = (t: PerkTariff) => {
    setTariff(t);
    setName(t.name);
    setMonthLimit(str(t.schedule.month_limit));
    setYearLimit(str(t.schedule.year_limit));
    setMonthLeft("");
    setYearLeft("");
    setMonthDay(t.schedule.month_start_day ?? 1);
    setYearDay(t.schedule.year_start_day ?? 1);
    setYearMonth(t.schedule.year_start_month ?? 1);
    setNote(t.note ?? "");
    setPicking(false);
  };

  const holders = (clients.data ?? []).filter((c) => c.bank_id === Number(bankID));
  const holder = holders.find((h) => String(h.id) === picked) ?? holders[0];
  const bank = banks.data?.find((b) => b.id === Number(bankID));
  // Perks that already spend this monthly count, where the bank has one for all.
  const month = { limit: s?.month_limit ?? num(monthLimit), day: s?.month_start_day ?? monthDay };
  const sharing = (tariffs.data ?? []).some((t) => t.month_shared)
    ? (perks.data ?? []).filter(
        (p) =>
          p.id !== perk?.id &&
          p.bank_client_id === (perk?.bank_client_id ?? holder?.id) &&
          p.schedule.month_limit != null &&
          p.schedule.month_limit === month.limit &&
          p.schedule.month_start_day === month.day,
      )
    : [];
  const asksMonth = !perk && monthLimit !== "" && sharing.length === 0;
  const today = todayISO();
  const [y, m] = today.split("-").map(Number);
  const thisYearStart = `${y}-${pad2(yearMonth)}-${pad2(yearDay)}`;
  const nextYear = thisYearStart > today ? thisYearStart : `${y + 1}${thisYearStart.slice(4)}`;
  const asksYear = yearLimit !== "" && !yearKnown;

  const save = useMutation({
    mutationFn: async () => {
      const schedule = {
        month_limit: num(monthLimit),
        month_start_day: monthDay,
        year_limit: num(yearLimit),
        year_start_month: yearMonth,
        year_start_day: yearDay,
      };
      const common = { name: name.trim(), schedule, year_left: asksYear ? num(yearLeft) : undefined, on: today };
      if (perk) {
        return unwrap(
          await api.PATCH("/api/v1/perks/{id}", {
            params: { path: { id: perk.id } },
            body: { ...common, set_note: true, note: note.trim() || undefined },
          }),
        );
      }
      return unwrap(
        await api.POST("/api/v1/perks", {
          body: {
            ...common,
            bank_client_id: holder!.id,
            unit: "раз",
            note: note.trim() || undefined,
            month_left: asksMonth ? num(monthLeft) : undefined,
          },
        }),
      );
    },
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["perks"] });
      onDone();
    },
  });

  // Editing may leave a perk with no limits: that is how it stops.
  const ready = name.trim() !== "" && (perk != null || (holder != null && (monthLimit !== "" || yearLimit !== "")));

  if (picking) {
    return <TariffSheet bank={bank?.name ?? ""} tariffs={tariffs.data ?? []} onPick={fill} onClose={() => setPicking(false)} />;
  }
  return (
    <Sheet onClose={onClose} title={perk ? "Изменить" : "Новая привилегия"} sid={perk ? "PV-02.p" : "PV-01.n"}>
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !save.isPending) save.mutate();
        }}
      >
        {!perk && (
          <Pair>
            <Field label="Банк">
              <span className="relative block">
                {bank && (
                  <span className="pointer-events-none absolute inset-y-0 left-2.5 z-10 flex items-center">
                    <BankBadge name={bank.name} size={26} />
                  </span>
                )}
                <Select value={bankID} onChange={(e) => (setBankID(e.target.value), setTariff(null))} className={bank ? "!pl-12" : ""}>
                  <option value="">Выбери</option>
                  {(banks.data ?? []).map((b) => (
                    <option key={b.id} value={b.id}>
                      {b.name}
                    </option>
                  ))}
                </Select>
              </span>
            </Field>
            <Field label="Держатель">
              <Select value={holder?.id ?? ""} disabled={holders.length < 2} onChange={(e) => setPicked(e.target.value)}>
                {holders.length === 0 && <option value="">—</option>}
                {holders.map((h) => (
                  <option key={h.id} value={h.id}>
                    {holderName(h.label)}
                  </option>
                ))}
              </Select>
            </Field>
          </Pair>
        )}
        {bankID && clients.data && holders.length === 0 && (
          <p className="text-[12px] font-medium text-tx3">
            В этом банке пока нет держателей.{" "}
            <Link to="/banks/new" className="font-bold text-accl">
              Добавить карту
            </Link>
          </p>
        )}
        {!perk && (tariffs.data ?? []).length > 0 && (
          <button
            type="button"
            onClick={() => setPicking(true)}
            className="flex min-h-[48px] w-full items-center gap-3 rounded-xl bg-acc/15 px-3.5 py-2 text-left"
          >
            <span className="min-w-0 flex-1">
              <span className="block text-[14px] font-bold text-accl">Заполнить по тарифу</span>
              {tariff && <span className="block text-[12px] font-medium text-tx3">{tariffTitle(tariff)}</span>}
            </span>
            <span className="text-[15px] font-bold text-accl" aria-hidden="true">
              ›
            </span>
          </button>
        )}
        <Field label="Название">
          <Input placeholder="например, Такси" value={name} onChange={(e) => setName(e.target.value)} maxLength={64} />
        </Field>
        <Pair>
          <NumField label="Раз в месяц" placeholder="нет" value={monthLimit} onChange={setMonthLimit} />
          <NumField label="Раз в год" placeholder="нет" value={yearLimit} onChange={setYearLimit} />
        </Pair>
        {(asksMonth || asksYear) && (
          <Pair>
            {asksMonth && (
              <NumField
                label={monthDay === 1 ? `Осталось в ${prepositional(m - 1)}` : "Осталось за месяц"}
                placeholder={monthLimit}
                value={monthLeft}
                onChange={setMonthLeft}
              />
            )}
            {asksYear && (
              <NumField
                label="Осталось за год"
                placeholder={monthLimit ? "не знаю" : yearLimit}
                value={yearLeft}
                onChange={setYearLeft}
              />
            )}
          </Pair>
        )}
        {sharing.length > 0 && (
          <p className="text-[12px] font-medium text-tx3">
            Месяц общий с {quoted(sharing.map((p) => p.name))}
            {perk ? ", новый лимит будет и там." : ", остаток уже известен."}
          </p>
        )}
        {asksYear && monthLimit && !yearLeft && (
          <p className="text-[12px] font-medium text-tx3">
            Банк не показывает год? Оставь пустым, счёт за год начнётся {dayMonth(nextYear)}.
          </p>
        )}
        {(monthLimit || yearLimit) && (
          <div className={`grid gap-2.5 ${monthLimit && yearLimit ? "min-[380px]:grid-cols-[2fr_3fr]" : ""}`}>
            {monthLimit && (
              <Field label="Месяц начинается">
                <Select value={monthDay} onChange={(e) => setMonthDay(Number(e.target.value))}>
                  {DAYS.map((d) => (
                    <option key={d} value={d}>
                      {d} числа
                    </option>
                  ))}
                </Select>
              </Field>
            )}
            {yearLimit && (
              <Field label="Год начинается" group>
                <span className="flex gap-1.5">
                  <span className="w-[72px] flex-none">
                    <Select aria-label="День" value={yearDay} onChange={(e) => setYearDay(Number(e.target.value))}>
                      {DAYS.map((d) => (
                        <option key={d}>{d}</option>
                      ))}
                    </Select>
                  </span>
                  <Select aria-label="Месяц" value={yearMonth} onChange={(e) => setYearMonth(Number(e.target.value))}>
                    {MONTHS_GEN.map((g, i) => (
                      <option key={g} value={i + 1}>
                        {g}
                      </option>
                    ))}
                  </Select>
                </span>
              </Field>
            )}
          </div>
        )}
        <Field label="Заметка">
          <Input placeholder="необязательно" value={note} onChange={(e) => setNote(e.target.value)} />
        </Field>
        {perk && (
          <p className="text-[12px] font-medium text-tx3">Новые лимиты действуют с текущего месяца и года. Прошлые не изменятся.</p>
        )}
        <ErrMsg error={save.error} />
        <Btn type="submit" className="w-full" disabled={!ready || save.isPending}>
          {save.isPending ? "Сохраняем…" : perk ? "Сохранить" : "Добавить"}
        </Btn>
      </form>
      {children}
    </Sheet>
  );
}

// «в декабре», «в мае»
function prepositional(month0: number): string {
  return MONTHS_NOM[month0].replace(/[ьй]$/, "") + "е";
}
