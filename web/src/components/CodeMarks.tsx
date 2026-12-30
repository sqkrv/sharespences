import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router-dom";
import { ApiError, api, unwrap, type Schemas } from "../api/client";
import { useCategories, useClients } from "../hooks";
import { FALLBACK_EMOJI, PAYMENT_SYSTEM_RU, dayWords, monthYear } from "../lib";
import { PaymentSystemLogo } from "./PaymentSystemLogo";
import { Sheet } from "./Sheet";
import { BankBadge, Btn, ErrMsg } from "./ui";

// What people say about a shop's MCC: the «Код MCC» block of a точка (CB-11.m)
// and the pieces CB-15 shares with it. Which code comes first is the server's
// decision; the screen words the state it is given.

export type PaidWith = "mir" | "visa" | "mastercard" | "sbp";
type PointCode = Schemas["PointCodeDTO"];
type OwnMark = Schemas["OwnMarkDTO"];

const PAID_WITH: PaidWith[] = ["mir", "visa", "mastercard", "sbp"];

const STATE_RU: Record<PointCode["state"], string> = {
  main: "основной",
  mine: "твой код",
  rest: "у остальных",
  cards: "для карт",
  others: "для других карт",
  past: "был раньше",
  maybe: "возможно",
  sbp: "для оплаты по",
};
// The codes some card is expected to get now.
const EXPECTED = new Set<PointCode["state"]>(["main", "mine", "cards", "others"]);

// The server dates marks by the Moscow day, wherever the phone is.
const moscowToday = () => new Date().toLocaleDateString("sv-SE", { timeZone: "Europe/Moscow" });

// «сегодня», «14 сентября» or, for another person's mark, «декабрь 2026».
function lastWords(last: string): string {
  if (last.length === 7) return monthYear(`${last}-01`);
  return last === moscowToday() ? "сегодня" : dayWords(last);
}

export function People({ n }: { n: number }) {
  return (
    <span className="flex items-center gap-1">
      <svg role="img" aria-label="Подтвердили" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" className="flex-none">
        <circle cx="9" cy="8" r="3.6" />
        <path d="M2.5 20c0-3.6 2.9-6 6.5-6s6.5 2.4 6.5 6M16 4.8a3.6 3.6 0 0 1 0 6.4M18 14.4c2.1.8 3.5 2.8 3.5 5.6" />
      </svg>
      {n}
    </span>
  );
}

export function MarkedCodeRow({ mcc, name, word, main, paidWith, facts }: {
  mcc: string;
  name: string;
  word: string;
  main: boolean;
  paidWith?: string[] | null;
  facts: ReactNode[];
}) {
  const navigate = useNavigate();
  return (
    <button
      type="button"
      onClick={() => navigate(`/mcc/${mcc}`)}
      style={main ? { borderLeft: "3px solid var(--t-acc)" } : undefined}
      className="flex w-full items-center gap-2.5 rounded-2xl border border-brd2 bg-srf px-3 py-2.5 text-left"
    >
      <span
        className={`flex h-[26px] w-[46px] flex-none items-center justify-center rounded-[9px] font-mono text-[13px] font-extrabold ${main ? "bg-acc/15 text-accl" : "bg-inset text-tx3"}`}
      >
        {mcc}
      </span>
      <span className="min-w-0 flex-1">
        <span className={`block text-[13px] leading-snug font-bold ${main ? "" : "text-tx2"}`}>{name}</span>
        <span className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11.5px] font-semibold text-tx3">
          <span className={`flex items-center gap-1.5 text-[10.5px] font-bold ${main ? "text-accl" : "text-tx3"}`}>
            <span className={`h-1.5 w-1.5 flex-none rounded-full ${main ? "bg-acc" : "border-[1.5px] border-tx3"}`} />
            {word}
            {!!paidWith?.length && (
              <span className="ml-1 flex items-center gap-2">
                {paidWith.map((s) => (
                  <PaymentSystemLogo key={s} system={s} />
                ))}
              </span>
            )}
          </span>
          {facts.map((f, i) => f && <span key={i}>{f}</span>)}
        </span>
      </span>
      <span className="text-tx4">›</span>
    </button>
  );
}

const SOFT = "rounded-[14px] border border-acc/55 bg-acc/25 font-bold transition active:scale-[.98] disabled:opacity-40";
const SOFT_INK = { color: "color-mix(in srgb, var(--t-accl) 55%, var(--t-tx))" };

export function SoftBtn({ onClick, disabled, children, label }: { onClick: () => void; disabled?: boolean; children: ReactNode; label?: string }) {
  return (
    <button
      type="button"
      aria-label={label}
      disabled={disabled}
      onClick={onClick}
      style={SOFT_INK}
      className={`flex min-h-11 flex-1 items-center justify-center gap-2 px-2 text-[13px] leading-tight ${SOFT}`}
    >
      {children}
    </button>
  );
}

export function LinkBtn({ onClick, disabled, children }: { onClick: () => void; disabled?: boolean; children: ReactNode }) {
  return (
    <button type="button" disabled={disabled} onClick={onClick} className="px-0.5 py-2 text-left text-[12px] font-bold text-accl disabled:opacity-40">
      {children}
    </button>
  );
}

export const Ask = ({ children }: { children: ReactNode }) => <p className="mx-0.5 pt-1 text-[12.5px] font-semibold text-tx2">{children}</p>;

// The question «Код верный» asks when the last answer is not known.
export function SystemPick({ busy, onPick, onBack }: { busy: boolean; onPick: (s: PaidWith) => void; onBack: () => void }) {
  return (
    <>
      <Ask>Платёжная система</Ask>
      <div className="flex gap-2">
        {PAID_WITH.map((s) => (
          <SoftBtn key={s} disabled={busy} onClick={() => onPick(s)}>
            <PaymentSystemLogo system={s} large />
          </SoftBtn>
        ))}
      </div>
      <LinkBtn onClick={onBack}>Назад</LinkBtn>
    </>
  );
}

export function ConfirmBtns({ paidWith, busy, onConfirm, onOther }: { paidWith?: PaidWith; busy: boolean; onConfirm: () => void; onOther: () => void }) {
  return (
    <div className="flex gap-2">
      <SoftBtn disabled={busy} label={paidWith ? `Код верный, ${PAYMENT_SYSTEM_RU[paidWith]}` : undefined} onClick={onConfirm}>
        Код верный
        {paidWith && <PaymentSystemLogo system={paidWith} />}
      </SoftBtn>
      <SoftBtn disabled={busy} onClick={onOther}>Здесь другой код</SoftBtn>
    </div>
  );
}

// The line that stands where the buttons were, until the day ends.
export function SavedLine({ mark, sent, busy, onChange, onUndo }: { mark: OwnMark; sent: boolean; busy: boolean; onChange?: () => void; onUndo: () => void }) {
  return (
    <div className="flex min-h-11 items-center gap-2 px-0.5" role="status">
      <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="var(--t-mint)" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round" className="flex-none">
        <path d="M5 12.5l4.5 4.5L19 7.5" />
      </svg>
      <span className="text-[12.5px] font-semibold text-tx2">{sent ? "Код отправлен" : "Сохранено для"}</span>
      {!sent && (
        <button
          type="button"
          aria-label={`${PAYMENT_SYSTEM_RU[mark.paid_with]}, сменить платёжную систему`}
          disabled={busy}
          onClick={onChange}
          style={SOFT_INK}
          className={`flex min-h-8 items-center gap-[7px] !rounded-[10px] px-2.5 ${SOFT}`}
        >
          <PaymentSystemLogo system={mark.paid_with} />
          <svg aria-hidden="true" width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.8" strokeLinecap="round" strokeLinejoin="round">
            <path d="M5 9l7 7 7-7" />
          </svg>
        </button>
      )}
      <span className="flex-1" />
      <LinkBtn disabled={busy} onClick={onUndo}>Отменить</LinkBtn>
    </div>
  );
}

// «Здесь другой код» / «Сообщить код». `known` are the codes the shop already
// has: naming one of them is a confirmation, not a dispute.
export function ReportSheet({ shop, known, chain, paidWith, countsFrom, busy, error, onSend, onWhere, onClose }: {
  shop: string;
  known: string[];
  chain?: boolean;
  paidWith?: PaidWith;
  countsFrom?: string; // while the account is new: the day others start to see its answers
  busy: boolean;
  error: unknown;
  onSend: (mcc: string, paidWith: PaidWith, place: "offline" | "online") => void;
  onWhere: () => void;
  onClose: () => void;
}) {
  const [mcc, setMcc] = useState("");
  const [system, setSystem] = useState<PaidWith | undefined>(paidWith);
  const [place, setPlace] = useState<"offline" | "online" | null>(null);
  const categories = useCategories();
  const ready = mcc.length === 4;
  const resolve = useQuery({
    queryKey: ["mcc-resolve", mcc],
    enabled: ready,
    retry: false,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/resolve", { params: { query: { code: mcc } } })),
  });
  const unknown = resolve.error instanceof ApiError && resolve.error.status === 404;
  const same = ready && known.includes(mcc);
  const canonRef = resolve.data?.canonicals?.[0];
  const canon = canonRef && (categories.data ?? []).find((c) => c.slug === canonRef.slug);
  const confirms = same && !chain;
  // The chain's codes, main ones first. With one code the form is for another.
  const suggested = chain ? [...new Set(known)].slice(0, 4) : [];
  const tile = (on: boolean) => `flex h-10 flex-1 items-center justify-center rounded-xl border text-[12.5px] font-bold ${on ? "border-acc bg-acc/15 text-accl" : "border-brd2 bg-srf2 text-tx3"}`;
  return (
    <Sheet onClose={onClose} sid={chain ? "CB-15.i" : "CB-11.n"}>
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (system) onSend(mcc, system, place ?? "offline");
        }}
      >
        <div>
          <p className="text-[17px] font-extrabold tracking-tight">Какой код был у тебя?</p>
          <p className="mt-0.5 text-[12px] font-semibold text-tx3">{shop}</p>
        </div>
        <input
          aria-label="Код MCC"
          inputMode="numeric"
          autoComplete="off"
          value={mcc}
          onChange={(e) => setMcc(e.target.value.replace(/\D/g, "").slice(0, 4))}
          placeholder="0000"
          className="h-12 w-full rounded-[14px] border border-dash bg-srf2 px-3.5 font-mono text-[20px] font-bold text-tx outline-none placeholder:text-tx4 focus:border-acc"
        />
        {/* A tap fills the field; nothing is filled in ahead, or people would
            send the code the app already shows without looking theirs up. */}
        {suggested.length > 1 && (
          <div role="group" aria-label="Коды этой сети" className="flex gap-1.5">
            {suggested.map((c) => (
              <button key={c} type="button" aria-pressed={mcc === c} onClick={() => setMcc(c)} className={`font-mono ${tile(mcc === c)}`}>
                {c}
              </button>
            ))}
          </div>
        )}
        {resolve.data && (
          <div className={`flex items-center gap-2 rounded-xl border px-3 py-2 ${confirms ? "border-transparent bg-inset" : "border-mint/25 bg-mint/5"}`}>
            <span className="min-w-0 flex-1">
              <span className="block text-[12.5px] leading-snug font-bold">{!confirms ? resolve.data.code.name : mcc === known[0] ? "Это и есть основной код" : "Об этом коде уже сообщили"}</span>
              <span className="block text-[11.5px] font-medium text-tx3 empty:hidden">
                {confirms
                  ? "Сообщать не нужно, просто подтверди его"
                  : same
                    ? "Такой код у сети уже есть, запись добавится к нему"
                    : canon && `${canon.emoji || FALLBACK_EMOJI} ${canon.title_ru}`}
              </span>
            </span>
            {!confirms && <span className="flex-none text-[10.5px] font-bold text-mint">код узнан</span>}
          </div>
        )}
        {unknown && (
          <div className="rounded-xl bg-warn/10 px-3 py-2">
            <p className="text-[12.5px] font-bold text-warn">Такого кода нет в справочнике</p>
            <p className="text-[11.5px] font-medium text-tx3">Проверь цифры в приложении банка</p>
          </div>
        )}
        {resolve.isError && !unknown && <ErrMsg error={resolve.error} />}
        <LinkBtn onClick={onWhere}>Где посмотреть код?</LinkBtn>
        {chain && (
          <div role="group" aria-label="Где была покупка" className="space-y-1.5">
            <p className="text-[12.5px] font-bold text-tx2">Где была покупка</p>
            <div className="flex gap-1.5">
              {(["offline", "online"] as const).map((p) => (
                <button key={p} type="button" aria-pressed={place === p} onClick={() => setPlace(p)} className={tile(place === p)}>
                  {p === "offline" ? "в магазине" : "онлайн"}
                </button>
              ))}
            </div>
          </div>
        )}
        <div role="group" aria-label="Платёжная система" className="space-y-1.5">
          <p className="text-[12.5px] font-bold text-tx2">Платёжная система</p>
          <div className="flex gap-1.5">
            {PAID_WITH.map((s) => (
              <button key={s} type="button" aria-pressed={system === s} onClick={() => setSystem(s)} className={tile(system === s)}>
                <PaymentSystemLogo system={s} large />
              </button>
            ))}
          </div>
          <p className="text-[11.5px] font-medium text-tx3">Код бывает разным для разных карт.</p>
        </div>
        <Btn type="submit" className="min-h-12 w-full" disabled={busy || !resolve.data || !system || (chain && !place)}>
          {confirms ? "Код верный" : "Сообщить код"}
        </Btn>
        <p className="text-[11.5px] font-medium text-tx3">
          {countsFrom
            ? `Твой аккаунт новый, поэтому остальные увидят код с ${dayWords(countsFrom)}. Имя они не увидят.`
            : "Остальные увидят код, платёжную систему и месяц, но не твоё имя."}
        </p>
        <ErrMsg error={error} />
      </form>
    </Sheet>
  );
}

// Where a bank's app shows the code, as of December 2026. A bank that is not
// here has no confirmed place.
const CODE_PLACE: Record<string, string> = {
  Газпромбанк: "Строка «Код торговой точки, MCC»",
  "Альфа-Банк": "Строка «Код торговой точки»",
  ВТБ: "Строка MCC",
  СберБанк: "«Подробности», строка «MCC-код торговой точки»",
  "Т-Банк": "Под названием магазина, рядом с категорией",
  "Яндекс Пэй": "Карта Пэй, строка «МСС-код»",
  "МТС Деньги": "Карта, «История операций», строка «МСС»",
  МКБ: "Строка MCC",
  "Ozon Банк": "Кнопка «MCC» рядом с категорией",
  "ОТП Банк": "«Детали операции», строка «МСС-код»",
};
// The banks known to show the code of a declined purchase as of December 2026.
const DECLINED_PLACE: Record<string, string> = {
  Газпромбанк: CODE_PLACE["Газпромбанк"],
  "Альфа-Банк": CODE_PLACE["Альфа-Банк"],
  ВТБ: CODE_PLACE["ВТБ"],
  "Т-Банк": "Под названием магазина. Отказ виден около суток",
  "Яндекс Пэй": "Карта Пэй, «Подробнее»",
  "ОТП Банк": CODE_PLACE["ОТП Банк"],
};

function Steps({ of }: { of: string[] }) {
  return (
    <ol className="space-y-2">
      {of.map((t, i) => (
        <li key={t} className="flex items-center gap-2.5 text-[13.5px] leading-snug font-semibold">
          <span aria-hidden="true" className="flex h-6 w-6 flex-none items-center justify-center rounded-lg bg-inset text-[12px] font-extrabold text-tx2">{i + 1}</span>
          {t}
        </li>
      ))}
    </ol>
  );
}

function BankPlaces({ title, rows }: { title: string; rows: [string, string][] }) {
  return (
    <div className="space-y-1.5">
      <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">{title}</p>
      <div className="divide-y divide-brd2 overflow-hidden rounded-2xl border border-brd2 bg-srf2">
        {rows.map(([bank, where]) => (
          <div key={bank} className="flex items-center gap-2.5 px-3 py-2">
            <BankBadge name={bank} size={26} />
            <span className="min-w-0 flex-1">
              <span className="block text-[13px] leading-snug font-bold">{bank}</span>
              <span className="block text-[12px] leading-snug font-medium text-tx2">{where}</span>
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}

// «Где посмотреть код?» — of the viewer's own banks; without any recorded, of
// all the known ones.
export function WhereSheet({ onClose }: { onClose: () => void }) {
  const clients = useClients();
  const mine = [...new Set((clients.data ?? []).flatMap((c) => c.bank_name ?? []))];
  const banks = mine.length > 0 ? mine : Object.keys(CODE_PLACE);
  const declined = banks.filter((b) => DECLINED_PLACE[b]);
  const [picked, setTab] = useState<"before" | "after" | null>(null);
  const tab = picked ?? (declined.length > 0 ? "before" : "after");
  return (
    <Sheet onClose={onClose} sid="CB-11.o">
      <div className="space-y-3">
        <p className="text-[17px] font-extrabold tracking-tight">Где посмотреть код?</p>
        <div className="flex gap-1.5">
          {([["before", "До покупки"], ["after", "После покупки"]] as const).map(([t, label]) => (
            <button
              key={t}
              type="button"
              aria-pressed={tab === t}
              onClick={() => setTab(t)}
              className={`h-10 flex-1 rounded-xl border text-[12.5px] font-bold ${tab === t ? "border-acc bg-acc/15 text-accl" : "border-brd2 bg-srf2 text-tx3"}`}
            >
              {label}
            </button>
          ))}
        </div>
        {clients.isPending ? null : tab === "after" ? (
          <>
            <Steps of={["Открой историю операций", "Нажми на покупку в этом магазине"]} />
            <BankPlaces
              title={mine.length > 0 ? "В твоих банках" : "В банках"}
              rows={banks.map((b) => [b, CODE_PLACE[b] ?? "Мы не знаем, где здесь код. Спроси в поддержке банка."])}
            />
          </>
        ) : declined.length > 0 ? (
          <>
            <Steps of={["Поставь на карте лимит на покупки 0 ₽", "Попробуй оплатить, банк откажет", "Открой этот отказ в приложении банка"]} />
            <BankPlaces title="Покажут код отказа" rows={declined.map((b) => [b, DECLINED_PLACE[b]])} />
            <p className="text-[11.5px] leading-snug font-medium text-tx3">
              Карта нужна той же платёжной системы, что и та, которой будешь платить. Банки меняют приложения: если кода нет, спроси в поддержке.
            </p>
          </>
        ) : (
          <p className="text-[13px] leading-snug font-medium text-tx2">
            Некоторые банки показывают код даже у отклонённой покупки. Про твои банки мы этого не знаем, поэтому посмотри код после покупки.
          </p>
        )}
      </div>
    </Sheet>
  );
}

// The «Код MCC» block of a точка (CB-11.m).
export function PointCodes({ id, shop, data }: { id: string; shop: string; data: Schemas["PointCodesDTO"] }) {
  const qc = useQueryClient();
  const [asking, setAsking] = useState<string | null>(null); // the code whose payment system is asked
  const [changing, setChanging] = useState(false);
  const [report, setReport] = useState(false);
  const [where, setWhere] = useState(false);
  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ["point-codes", id] }),
      qc.invalidateQueries({ queryKey: ["mcc-board"] }),
    ]);
  const save = useMutation({
    mutationFn: async ({ mcc, paidWith }: { mcc: string; paidWith: PaidWith }) =>
      unwrap(await api.POST("/api/v1/mcc/points-of-sale/{id}/codes", { params: { path: { id } }, body: { mcc, paid_with: paidWith } })),
    onSuccess: async (codes) => {
      qc.setQueryData(["point-codes", id], codes);
      setAsking(null);
      setReport(false);
      await qc.invalidateQueries({ queryKey: ["mcc-board"] });
    },
  });
  const change = useMutation({
    mutationFn: async (paidWith: PaidWith) =>
      unwrap(await api.PATCH("/api/v1/mcc/marks/{id}", { params: { path: { id: data.mark!.id } }, body: { paid_with: paidWith } })),
    onSuccess: async () => {
      setChanging(false);
      await refresh();
    },
  });
  const undo = useMutation({
    mutationFn: async () => unwrap(await api.DELETE("/api/v1/mcc/marks/{id}", { params: { path: { id: data.mark!.id } } })),
    onSuccess: refresh,
  });

  const rows = data.codes ?? [];
  const busy = save.isPending || change.isPending || undo.isPending;
  const options = [...new Set(rows.filter((r) => r.state !== "sbp" && r.state !== "past" && !r.paid_with?.includes("sbp")).map((r) => r.mcc))];
  const confirm = (mcc: string) => (data.paid_with ? save.mutate({ mcc, paidWith: data.paid_with }) : setAsking(mcc));
  const sent = data.mark != null && rows.some((r) => r.state === "mine" && r.mcc === data.mark!.mcc);

  const whereLink = <LinkBtn onClick={() => setWhere(true)}>Где посмотреть код?</LinkBtn>;

  let actions: ReactNode;
  if (data.mark && changing) actions = <SystemPick busy={busy} onPick={(s) => change.mutate(s)} onBack={() => setChanging(false)} />;
  else if (data.mark) actions = <SavedLine mark={data.mark} sent={sent} busy={busy} onChange={() => setChanging(true)} onUndo={() => undo.mutate()} />;
  else if (asking) actions = <SystemPick busy={busy} onPick={(s) => save.mutate({ mcc: asking, paidWith: s })} onBack={() => setAsking(null)} />;
  else if (options.length > 1)
    actions = (
      <>
        <Ask>Какой код был у тебя?</Ask>
        <div className="flex gap-2">
          {options.slice(0, 3).map((mcc) => (
            <SoftBtn key={mcc} disabled={busy} onClick={() => confirm(mcc)}>{mcc}</SoftBtn>
          ))}
          <SoftBtn disabled={busy} onClick={() => setReport(true)}>Другой</SoftBtn>
        </div>
        {whereLink}
      </>
    );
  else
    actions = (
      <>
        <ConfirmBtns paidWith={data.paid_with} busy={busy} onConfirm={() => confirm(options[0] ?? rows[0].mcc)} onOther={() => setReport(true)} />
        {whereLink}
      </>
    );

  return (
    <div className="space-y-1.5" data-sid="CB-11.m">
      <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">{rows.length > 1 ? "Коды MCC" : "Код MCC"}</p>
      {rows.map((r) => (
        <MarkedCodeRow
          key={`${r.mcc}-${r.state}`}
          mcc={r.mcc}
          name={r.name}
          word={STATE_RU[r.state]}
          main={EXPECTED.has(r.state)}
          paidWith={r.paid_with}
          facts={[r.state !== "mine" && <People key="n" n={r.people} />, r.last && lastWords(r.last)]}
        />
      ))}
      {actions}
      <ErrMsg error={(!report && save.error) || change.error || undo.error} />
      {report && (
        <ReportSheet
          shop={shop}
          known={options}
          paidWith={data.paid_with}
          countsFrom={data.counts_from}
          busy={busy}
          error={save.error}
          onSend={(mcc, paidWith) => save.mutate({ mcc, paidWith })}
          onWhere={() => setWhere(true)}
          onClose={() => setReport(false)}
        />
      )}
      {where && <WhereSheet onClose={() => setWhere(false)} />}
    </div>
  );
}
