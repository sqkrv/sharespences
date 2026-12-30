import { useEffect, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useNavigate, useParams } from "react-router-dom";
import { ApiError, api, unwrap, type Schemas } from "../api/client";
import { MonthPicker } from "../components/MonthPicker";
import { useKeptState } from "../hooks";
import { useViewedMonth } from "../month";
import { BackButton, BankBadge, Card, Chevron, Chip, ErrMsg, HolderChip, Input, Pct, Spinner } from "../components/ui";
import { MONTHS_NOM, askedDate, categoryCap, dayWords, groupDigits, leastPurchase, monthIn, normalizeTitle, plural } from "../lib";
import { pushRecent } from "../recent";

// CB-16 «Категория банка» — what one category of one bank pays for: the month's
// percent, the codes, the shops and services it names and where the bank
// publishes its list. The same page for any bank, the reader's own or not.

type Page = Schemas["BankCategoryPageDTO"];
type Code = Schemas["CategoryCodeDTO"];
type EcosystemCode = Schemas["EcosystemCodeDTO"];
type Fold = NonNullable<Code["fold"]>;

// Up to here the codes are read by eye; a longer list gets a search field.
const LONG_LIST = 20;

const FOLDS: [Fold, string][] = [
  ["airline", "Отдельные авиакомпании"],
  ["car_rental", "Отдельные прокаты авто"],
  ["hotel", "Отдельные сети отелей"],
];

function Label({ children }: { children: ReactNode }) {
  return <h2 className="mx-0.5 pt-1 text-[11px] font-extrabold tracking-[.12em] text-tx3 uppercase">{children}</h2>;
}

function List({ children }: { children: ReactNode }) {
  return <div className="divide-y divide-brd2 overflow-hidden rounded-2xl border border-brd bg-srf">{children}</div>;
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-h-[38px] items-center gap-3 px-3 py-1.5">
      <span className="flex-1 text-[13px] font-medium text-tx3">{label}</span>
      <span className="text-right text-[13px] font-bold">{children}</span>
    </div>
  );
}

function CodeRow({ mcc, name, children }: { mcc: string; name: string; children?: ReactNode }) {
  const navigate = useNavigate();
  return (
    <button type="button" onClick={() => navigate(`/mcc/${mcc}`)} className="flex min-h-11 w-full items-center gap-2.5 px-3 py-2 text-left hover:bg-srf2">
      <span className="w-10 flex-none font-mono text-[13.5px] font-extrabold text-accl">{mcc}</span>
      <span className="min-w-0 flex-1 space-y-1">
        <span className="block text-[13px] leading-snug font-semibold">{name}</span>
        {children}
      </span>
      <span className="text-tx4">›</span>
    </button>
  );
}

// The month in the reader's own bank, one block per client that has the
// category. Without a recorded month there is nothing to say of the offer.
function Month({ page, month: viewed }: { page: Page; month: string }) {
  const inMonth = `В ${monthIn(viewed)}`;
  if (!page.mine) return null;
  const offers = page.offers ?? [];
  if (offers.length === 0) {
    const month = MONTHS_NOM[Number(viewed.slice(5, 7)) - 1];
    return (
      <p className="px-0.5 text-[13px] font-medium text-tx2" data-sid="CB-16.a">
        {page.month_recorded
          ? `${inMonth} этой категории нет в твоём списке.`
          : `${month[0].toUpperCase()}${month.slice(1)} у этого банка ещё не заполнен.`}
      </p>
    );
  }
  return (
    <div className="space-y-2" data-sid="CB-16.a">
      {offers.map((o, i) => {
        const all = o.cap_scope !== "per_category" && !o.offer_cap_value ? o.cap_value : undefined;
        return (
          <List key={i}>
            {o.holder_label && (
              <div className="flex min-h-[38px] items-center px-3">
                <HolderChip label={o.holder_label} />
              </div>
            )}
            <Fact label={inMonth}>
              <Pct percent={o.percent} currency={o.currency_kind} unpicked={!o.selected} />
            </Fact>
            {o.kind !== "regular" && <Fact label="Вид">{o.kind === "super" ? "барабан" : "спец"}</Fact>}
            <Fact label="Выбрано">{o.selected ? "да" : "нет"}</Fact>
            {leastPurchase(o) && <Fact label="Покупка">{leastPurchase(o)}</Fact>}
            {categoryCap(o) && <Fact label="Кешбэк по категории">{categoryCap(o)}</Fact>}
            {all && (
              <Fact label="Кешбэк по всем категориям">
                до {groupDigits(all)} {o.currency_kind === "points" ? "баллов" : "₽"}
              </Fact>
            )}
          </List>
        );
      })}
    </div>
  );
}

function FoldedCodes({ title, codes, open, onToggle }: { title: string; codes: Code[]; open: boolean; onToggle: () => void }) {
  return (
    <>
      <button type="button" aria-expanded={open} onClick={onToggle} className="flex min-h-[52px] w-full items-center gap-2.5 px-3 py-2 text-left hover:bg-srf2">
        <span className="min-w-0 flex-1">
          <span className="block text-[13.5px] font-bold">{title}</span>
          <span className="block text-[12px] font-medium text-tx3">
            от {codes[0].mcc} до {codes[codes.length - 1].mcc}
          </span>
        </span>
        <span className="flex-none text-[12.5px] font-semibold text-tx3">
          {codes.length} {plural(codes.length, "код", "кода", "кодов")}
        </span>
        <Chevron open={open} />
      </button>
      {open && codes.map((c) => <OrdinaryCode key={c.mcc} c={c} />)}
    </>
  );
}

function OrdinaryCode({ c }: { c: Code }) {
  return (
    <CodeRow mcc={c.mcc} name={c.name}>
      {c.note && <span className="block text-[12px] leading-snug font-medium text-tx3">{c.note}</span>}
    </CodeRow>
  );
}

// The bank's own wording, often a page of it, so it waits for a tap. Codes
// that share one condition say it once.
function BankWords({ codes }: { codes: EcosystemCode[] }) {
  const byText = new Map<string, string[]>();
  for (const c of codes) {
    const text = c.services ? c.note?.split(" — ").slice(1).join(" — ") : c.note;
    if (text) byText.set(text, [...(byText.get(text) ?? []), c.mcc]);
  }
  if (byText.size === 0) return null;
  return (
    <details className="group px-0.5">
      <summary className="flex min-h-11 cursor-pointer list-none items-center gap-1.5 text-[13px] font-bold text-accl [&::-webkit-details-marker]:hidden">
        Условия словами банка
        <span className="transition-transform group-open:rotate-180">
          <Chevron />
        </span>
      </summary>
      <div className="space-y-2 pb-1 text-[12.5px] leading-snug font-medium break-words text-tx2">
        {[...byText].map(([text, mccs]) => (
          <p key={text}>
            <b>{mccs.join(", ")}:</b> {text}
          </p>
        ))}
      </div>
    </details>
  );
}

function Codes({ page }: { page: Page }) {
  const [kept, setKept] = useKeptState<string>("q", "");
  const [q, setQ] = useState(kept);
  const [unfolded, setUnfolded] = useKeptState<Fold | "">("unfolded", "");
  useEffect(() => {
    const t = setTimeout(() => setKept(q), 400);
    return () => clearTimeout(t);
  }, [q, setKept]);

  const all = page.codes ?? [];
  const words = normalizeTitle(q).split(" ").filter(Boolean);
  // Digits are the start of a code, letters any part of a name.
  const matches = (c: { mcc: string; name: string; services?: string[] | null }) => {
    const text = normalizeTitle([c.name, ...(c.services ?? [])].join(" "));
    return words.every((w) => c.mcc.startsWith(w) || text.includes(w));
  };
  const codes = all.filter(matches);
  const ecosystem = (page.ecosystem_codes ?? []).filter(matches);
  const listed = ecosystem.filter((c) => c.services);
  const unlisted = ecosystem.filter((c) => !c.services);
  // An answer to a search is shown whole, wherever the code is folded.
  const isFolded = (c: Code) => words.length === 0 && c.fold != null;

  return (
    <>
      {all.length > 0 && (
        <section className="space-y-2" data-sid="CB-16.b">
          <Label>MCC-коды, {all.length}</Label>
          {all.length > LONG_LIST && (
            <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Найти код или название" aria-label="Найти код или название" inputMode="search" className="min-h-11" />
          )}
          {codes.length > 0 && (
            <List>
              {codes.filter((c) => !isFolded(c)).map((c) => (
                <OrdinaryCode key={c.mcc} c={c} />
              ))}
              {FOLDS.map(([fold, title]) => {
                const inside = codes.filter((c) => isFolded(c) && c.fold === fold);
                return (
                  inside.length > 0 && (
                    <FoldedCodes key={fold} title={title} codes={inside} open={unfolded === fold} onToggle={() => setUnfolded(unfolded === fold ? "" : fold)} />
                  )
                );
              })}
            </List>
          )}
          {codes.length === 0 && ecosystem.length === 0 && <p className="px-0.5 text-[13px] font-medium text-tx2">Такого кода в категории нет.</p>}
        </section>
      )}

      {listed.length > 0 && (
        <section className="space-y-2" data-sid="CB-16.c">
          <Label>Только эти сервисы</Label>
          <List>
            {listed.map((c) => (
              <CodeRow key={c.mcc} mcc={c.mcc} name={c.name}>
                <span className="flex flex-wrap gap-1">
                  {(c.services ?? []).map((s) => (
                    <Chip key={s}>{s}</Chip>
                  ))}
                </span>
              </CodeRow>
            ))}
          </List>
          <BankWords codes={listed} />
        </section>
      )}

      {unlisted.length > 0 && (
        <section className="space-y-2" data-sid="CB-16.d">
          <Label>Не в каждом магазине</Label>
          <List>
            {unlisted.map((c) => (
              <CodeRow key={c.mcc} mcc={c.mcc} name={c.name} />
            ))}
          </List>
          <p className="px-0.5 text-[12.5px] leading-snug font-medium text-tx3">Кешбэк зависит от магазина или сервиса, но их список банк не публикует.</p>
          <BankWords codes={unlisted} />
        </section>
      )}
    </>
  );
}

// What does count when no code does, as far as it is known.
function noCodesReason(page: Page): string {
  if (page.all_purchases) return "Кешбэк дают за любые покупки, кроме исключений банка.";
  if ((page.shops ?? []).length > 0) return "Банк смотрит на магазин, а не на код.";
  if (page.bank_service) return "Кешбэк дают только за покупки через сервис банка.";
  return "";
}

function Shops({ shops }: { shops: Schemas["CategoryShopDTO"][] }) {
  const navigate = useNavigate();
  return (
    <section className="space-y-2" data-sid="CB-16.g">
      <Label>Магазины, где код не важен</Label>
      <List>
        {shops.map((s) => (
          <button key={s.chain_id} type="button" onClick={() => navigate(`/chain/${s.chain_id}`)} className="flex min-h-11 w-full items-center gap-2.5 px-3 py-2 text-left hover:bg-srf2">
            <span className="min-w-0 flex-1">
              <span className="block text-[13px] leading-snug font-semibold">{s.name}</span>
              {s.note && <span className="block text-[12px] leading-snug font-medium text-tx3">{s.note}</span>}
            </span>
            <span className="text-tx4">›</span>
          </button>
        ))}
      </List>
    </section>
  );
}

export default function BankCategory() {
  const id = Number(useParams().id);
  const [month, setMonth] = useViewedMonth();
  const date = askedDate(month);
  const category = useQuery({
    queryKey: ["bank-category", id, date],
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === id ? prev : undefined),
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/bank-categories/{id}", { params: { path: { id }, query: { date } } })),
  });
  const page = category.data;
  const unknown = category.error instanceof ApiError && category.error.status < 500;
  const noCodes = page && (page.codes ?? []).length === 0 && (page.ecosystem_codes ?? []).length === 0;
  const reason = page && noCodesReason(page);

  useEffect(() => {
    if (page) pushRecent({ label: page.title, sub: page.bank_name, to: `/category/${id}`, bank: page.bank_name });
  }, [page, id]);

  return (
    <>
      <div className="flex items-center gap-2.5">
        <BackButton fallback="/search" />
        {page && (
          <>
            <BankBadge name={page.bank_name} size={36} />
            <div className="min-w-0 flex-1">
              <h1 className="text-[19px] leading-tight font-extrabold tracking-tight break-words">{page.title}</h1>
              <p className="text-[12.5px] font-medium text-tx3">{page.bank_name}</p>
            </div>
            {page.mine && <MonthPicker value={month} onChange={setMonth} compact />}
          </>
        )}
      </div>

      {category.isPending && <Spinner />}
      {unknown ? (
        <Card className="p-4 text-center">
          <p className="text-sm font-medium text-tx3">Такой категории нет.</p>
        </Card>
      ) : (
        <ErrMsg error={category.error} />
      )}

      {page && (
        <>
          <div className={`transition-opacity empty:hidden ${category.isPlaceholderData ? "opacity-50" : ""}`}>
            <Month page={page} month={month} />
          </div>
          <Codes page={page} />
          {noCodes && (
            <Card className="space-y-1 p-3.5" data-sid="CB-16.f">
              <p className="text-[14.5px] font-bold">Кодов у этой категории нет</p>
              {reason && <p className="text-[13px] leading-snug font-medium text-tx2">{reason}</p>}
            </Card>
          )}
          {(page.shops ?? []).length > 0 && <Shops shops={page.shops ?? []} />}
          {(page.captured_on || page.source_url) && (
            <section className="space-y-2" data-sid="CB-16.e">
              <Label>Откуда данные</Label>
              <List>
                {page.captured_on && <Fact label="Список банка">проверен {dayWords(page.captured_on)}</Fact>}
                {page.source_url && (
                  <a href={page.source_url} target="_blank" rel="noopener noreferrer" className="flex min-h-11 items-center gap-2.5 px-3 text-[13px] font-bold text-accl hover:bg-srf2">
                    <span className="flex-1">Открыть документ банка</span>
                    <span className="font-normal text-tx4">›</span>
                  </a>
                )}
              </List>
            </section>
          )}
        </>
      )}
    </>
  );
}
