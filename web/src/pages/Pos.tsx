import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, ApiError, type LookupEntry, type Schemas } from "../api/client";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { useCards, useCategories, useKeptState } from "../hooks";
import { BankBadge, Card, ChainLogo, Chip, ErrMsg, HolderChip, Input, MccCodesLink, Pct, Spinner } from "../components/ui";
import { MonthHeader } from "../components/MonthHeader";
import { PartnerSheet } from "../components/Partners";
import { PointCodes } from "../components/CodeMarks";
import { PaymentSystemLogo } from "../components/PaymentSystemLogo";
import { PctRate, PointsRate } from "../components/Points";
import {
  FALLBACK_EMOJI,
  FRIENDS_KEY,
  POS_TYPE_RU,
  askedDate,
  categoryCap,
  categoryRows,
  categoryCapValue,
  leastPurchase,
  dayWords,
  groupDigits,
  initWithFriends,
  isOneShop,
  leadOf,
  monthIn,
  monthKey,
  monthNameOf,
  pickPhrase,
  plural,
  todayISO,
  verdictNote,
  normalizeTitle,
} from "../lib";
import { baseJoins, byPayout, payoutOf, type Payout } from "../payout";
import { useViewedMonth } from "../month";
import { pushRecent } from "../recent";

// CB-11 «Точка продаж» (redesign 12a): one ranked list «Чем платить» with a
// larger first card, then «О точке» — the answer comes before the MCC it
// was found by. Every row got here through EXACT per-bank matching
// (10b variant 3): the bank's own category holds the point's MCC. Banks
// without ingested MCC memberships fall to the «Кешбэк на всё» fold —
// approximate ranking on an MCC screen was rejected outright (2026-08-27).
//
// The board ranks by the nominal percent across currencies
// (2026-08-27): ordering is not conversion, so invariant 5 stands — the
// percent's colour carries the currency. With the purchase amount typed in,
// it ranks by what that purchase returns, rubles before points (payout.ts).
// A shop with several codes weighs a row by how often its codes come.
//
// The category context (?cat=, from the feed's base row and search) keeps
// the canonical lookup and the 2b verdict-row layout.

// The codes a row holds for come only where the shop has several (CB-15).
type RowCodes = Partial<Pick<Schemas["ChainEntryDTO"], "codes" | "also" | "code_share" | "assumed_mir">>;
type BoardEntry = LookupEntry & RowCodes;
type BoardAvailable = Schemas["AvailableEntryDTO"] & RowCodes;
type ShopCard = Schemas["ShopCardDTO"];
type MccBoard = {
  ranked?: BoardEntry[] | null;
  available?: BoardAvailable[] | null;
  blocked?: BoardAvailable[] | null;
  friend_available?: BoardAvailable[] | null;
  base?: BoardEntry[] | null;
};

// How many records of a shop came with each code.
export type CodeRecords = Map<string, number>;

// The codes a card's percent holds for, when the card could get another one.
// The records stand beside the code because the order of the cards weighs them.
function CodeTags({ codes, records }: { codes: string[]; records?: CodeRecords }) {
  const met = (c: string) => records?.get(c) ?? 0;
  return [...codes].sort((a, b) => met(b) - met(a)).map((c) => (
    <span key={c} className="inline-flex flex-none overflow-hidden rounded-md border border-accl/35 text-[10.5px] leading-[15px] font-bold whitespace-nowrap">
      <span className="bg-accl/15 px-[5px] font-mono text-accl">{c}</span>
      {met(c) > 0 && (
        <span className="px-1.5 text-tx2">
          {met(c)} {plural(met(c), "запись", "записи", "записей")}
        </span>
      )}
    </span>
  ));
}

// «7+7 барабан» — the stacked pair in a row's sub-line.
function stackShort(e: LookupEntry): string {
  if (e.stacked_super == null) return "";
  return `${e.stacked_regular ?? "—"}+${e.stacked_super} барабан`;
}

// The state vocabulary of a board row (2b v3 / 12a).
function stateOf(e: LookupEntry): { dot: string; word: string; tone: string } {
  if (e.kind === "partner") return { dot: "bg-gold", word: "партнёрка", tone: "text-gold" };
  if (e.kind === "super" || e.kind === "special") return { dot: "bg-gold", word: "выдано банком", tone: "text-gold" };
  return { dot: "bg-mint", word: "выбрана", tone: "text-mint" };
}

// What stands between a партнёрка and its percent: where, and whether it is on.
function PartnerConditions({ e }: { e: LookupEntry }) {
  return (
    <>
      <span className="rounded-md border border-gold/30 bg-gold/10 px-1.5 py-[1px] font-bold text-gold">
        {isOneShop(e) ? `только в «${e.raw_title}»` : `партнёрка «${e.raw_title}»`}
      </span>
      {e.needs_activation && (
        <span className="rounded-md border border-warn/30 bg-warn/10 px-1.5 py-[1px] font-bold text-warn">требует активации</span>
      )}
    </>
  );
}

const CHEVRON = (
  <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="var(--t-tx4)" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" className="flex-none">
    <path d="M9 5l7 7-7 7" />
  </svg>
);

// A row's own tap, stretched under anything in it that is tappable by itself.
function RowTap({ entry: e, onClick }: { entry: { bank_name: string; holder_label?: string; percent?: string | null }; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={[e.bank_name, e.holder_label, e.percent && `${e.percent}%`].filter(Boolean).join(", ")}
      onClick={onClick}
      className="absolute inset-0 z-10 rounded-2xl"
    />
  );
}

// Address behaviour (ТУР 11 rule): офлайн leads to the map, онлайн IS the
// site link. Both are outbound links the user taps — never loaded resources,
// so the page itself sends nothing to them.
function addressHref(type: string | undefined | null, address: string): string | undefined {
  if (type === "online") return /^https?:\/\//.test(address) ? address : `https://${address}`;
  if (type === "offline") return `https://yandex.ru/maps/?text=${encodeURIComponent(address)}`;
  return undefined;
}

// The navigation shared by board rows: a bank's row opens that bank's menu
// for the month of `date`, today's without one; a friend's menu isn't ours to open; a партнёрка opens
// its own sheet — it is no row of a menu, and a bank-wide one has no one menu
// to lead to. The caller renders `sheet`.
function useOpenEntry(date?: string) {
  const navigate = useNavigate();
  const qc = useQueryClient();
  // The roster is resolved when a row is TAPPED, not on mount: fetchQuery
  // answers from the cache while it is fresh and fetches otherwise, so «the
  // roster has not arrived yet» stops being a state a click can land in.
  // Before this, a tap in that window sent every row to /banks — and this key
  // is not the feed's ["overview", date], so nothing the feed fetched ever
  // filled it.
  const openClient = async (clientID?: number) => {
    let clients: Schemas["OverviewClientDTO"][] = [];
    try {
      const data = await qc.fetchQuery({
        queryKey: date ? ["overview", date] : ["overview"],
        queryFn: async () => unwrap(await api.GET("/api/v1/cashback/overview", { params: { query: { date } } })),
        staleTime: 60_000,
      });
      clients = data.clients ?? [];
    } catch {
      navigate("/banks"); // the roster is unreachable; its own screen is the honest destination
      return;
    }
    const c = clients.find((x) => x.bank_client_id === clientID);
    // Same rule as the feed: a row with no client — a bank-wide партнёрка,
    // whose bank_client_id the API omits — has no one menu to open, so it
    // goes to the bank card instead of nowhere.
    if (c == null) {
      navigate("/banks");
      return;
    }
    if (c.period_id != null) navigate(`/periods/${c.period_id}`);
    else navigate(`/periods/new?client=${c.bank_client_id}&month=${monthKey(date ?? todayISO())}`);
  };
  const [partnerID, setPartnerID] = useState<number | null>(null);
  const openEntry = (e: { bank_client_id?: number; friend_name?: string; partner_id?: number }) => {
    if (e.friend_name) navigate("/friends");
    else if (e.partner_id) setPartnerID(e.partner_id);
    else void openClient(e.bank_client_id);
  };
  const sheet = partnerID != null && <PartnerSheet id={partnerID} onClose={() => setPartnerID(null)} />;
  return { openClient, openEntry, sheet };
}

// «О точке» (12a): everything the base knows — MCC row
// linking to the code screen, memberships as category chips, the statement
// string, the channel, the address as a link, the record's freshness. With
// `codesShown` the «Код MCC» block above has already said what concerns the code.
export function AboutPoint({
  mcc,
  point,
  codesShown,
}: {
  mcc: string | null;
  point?: Schemas["MerchantDTO"];
  codesShown?: boolean;
}) {
  const resolve = useQuery({
    queryKey: ["mcc-resolve", mcc],
    enabled: mcc != null,
    retry: false,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/resolve", { params: { query: { code: mcc! } } })),
  });
  const canonicals = resolve.data?.canonicals ?? [];
  const categories = useCategories();
  const emojiOf = (slug?: string | null) => (categories.data ?? []).find((c) => c.slug === slug)?.emoji;
  const addr = point?.address;
  const href = addr ? addressHref(point?.type, addr) : undefined;

  const rows: [string, React.ReactNode][] = [];
  if (mcc && resolve.data && !codesShown) {
    rows.push([
      "MCC",
      // Inline, not a button: a button's baseline is its last line, and the
      // label would sit beside that one when the name wraps.
      <Link key="mcc" to={`/mcc/${mcc}`}>
        <span className="font-mono font-extrabold text-accl">{resolve.data.code.code}</span>
        <span className="text-tx2"> {resolve.data.code.name}</span>
        <span className="text-tx4"> ›</span>
      </Link>,
    ]);
  }
  if (canonicals.length > 0 && !resolve.data?.code.note) {
    rows.push([
      "категория",
      <span key="cats" className="flex flex-wrap gap-1">
        {canonicals.map((c) => (
          <Chip key={c.slug}>
            {emojiOf(c.slug) || FALLBACK_EMOJI} {c.title}
          </Chip>
        ))}
      </span>,
    ]);
  }
  if (point?.merchant_title) rows.push(["в выписке", <span key="mt" className="font-mono tracking-wide">{point.merchant_title}</span>]);
  if (point?.payment_system && !codesShown) rows.push(["платёжная система", <PaymentSystemLogo key="ps" system={point.payment_system} />]);
  if (point?.type) rows.push(["канал", POS_TYPE_RU[point.type] ?? point.type]);
  if (addr) {
    rows.push([
      "адрес",
      href ? (
        <a key="addr" href={href} target="_blank" rel="noreferrer" className="text-accl underline decoration-accl/40">
          {addr}
        </a>
      ) : (
        addr
      ),
    ]);
  }
  if (point?.comment) rows.push(["комментарий", <span key="comment" className="break-words">{point.comment}</span>]);
  if (point) {
    // The credit rides the row it is true of (origin, 00027): scrape rows
    // name mcc-codes.ru — the license's point of use — the rest name who
    // actually wrote them.
    const source =
      point.origin === "mcc_codes"
        ? <MccCodesLink />
        : point.origin === "admin"
          ? "каталог Sharespences"
          : point.origin === "user_transaction"
            ? "из операций пользователей"
            : "добавлена пользователем";
    rows.push([
      "данные",
      <span key="data" className="flex flex-wrap gap-1">
        <Chip>{source}</Chip>
        {!codesShown && <Chip>
          {Number(point.confirmations) > 0
            ? `${plural(Number(point.confirmations), "подтвердил", "подтвердили", "подтвердили")} ${point.confirmations} ${plural(Number(point.confirmations), "человек", "человека", "человек")}`
            : "пока без подтверждений"}
        </Chip>}
        {!codesShown && point.last_confirmed_at && <Chip>обновлено {dayWords(point.last_confirmed_at.slice(0, 10))}</Chip>}
      </span>,
    ]);
  }
  if (rows.length === 0) return null;
  return (
    <Card className="space-y-1.5 p-3.5" data-sid="CB-11.g">
      <p className="text-[10px] font-extrabold tracking-[.14em] text-tx3 uppercase">О точке</p>
      {rows.map(([label, value]) => (
        <div key={label} className="flex items-baseline gap-2">
          <dt className="w-[88px] flex-none text-[10px] font-medium tracking-[.06em] text-tx4 uppercase">{label}</dt>
          <dd className="min-w-0 flex-1 text-[12px] font-semibold text-tx2">{value}</dd>
        </div>
      ))}
    </Card>
  );
}

// «Есть у банка, но не выбрано»: rows the bank does hold for this answer, in a
// period that can no longer take them — slots full, or a one-shot menu
// already confirmed. Dead ends, so they stay out of the percent leaderboard
// (they pay nothing here) and carry no CTA; what they carry is the fact the
// board looked broken without — «у этого банка эта категория есть, просто не
// выбрана». The client's real answer for this point stays in the base fold
// below. A tap opens the bank's menu, where next period is picked.
function BlockedRows({ rows, friendRows = [], date }: { rows: BoardAvailable[]; friendRows?: BoardAvailable[]; date?: string }) {
  const { openClient } = useOpenEntry(date);
  if (rows.length === 0 && friendRows.length === 0) return null;
  return (
    <>
      <div className="space-y-1.5" data-sid="CB-11.h">
        <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">Есть у банка, но не выбрано</p>
        {rows.map((e) => (
          <div
            key={e.offer_id}
            className="relative isolate flex w-full items-center gap-2.5 rounded-2xl border border-brd bg-srf/45 px-3 py-2.5 text-left opacity-65"
          >
            <RowTap entry={e} onClick={() => openClient(e.bank_client_id)} />
            <BankBadge name={e.bank_name} size={26} />
            <div className="min-w-0 flex-1">
              <p className="text-[13.5px] font-bold">
                {e.bank_name} {e.holder_label && <Chip>{e.holder_label}</Chip>}
              </p>
              <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                <span className="h-1.5 w-1.5 flex-none rounded-full bg-tx4" />
                <span className="font-semibold text-tx3">{verdictNote(e)}</span>
                <span className="text-tx4">
                  {e.emoji && `${e.emoji} `}{e.raw_title}
                </span>
              </p>
            </div>
            <PctRate entry={e} unpicked className="text-[13px]" />
            {CHEVRON}
          </div>
        ))}
        {/* A friend's shared row holding this code that they have not picked.
            Not a dead end like the rows above — they can still pick it — so it
            carries the friend's name and no chevron: the action is asking, and
            it is not the viewer's to take. */}
        {friendRows.map((e, i) => (
          <div
            key={`f-${i}-${e.bank_name}-${e.raw_title}`}
            className="flex w-full items-center gap-2.5 rounded-2xl border border-dashed border-accl/45 bg-srf/45 px-3 py-2.5 text-left"
          >
            <BankBadge name={e.bank_name} size={26} />
            <div className="min-w-0 flex-1">
              <p className="text-[13.5px] font-bold">
                {e.bank_name} <Chip tone="friend">{e.friend_name}</Chip>
              </p>
              <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                <span className="h-1.5 w-1.5 flex-none rounded-full bg-accl" />
                <span className="font-semibold text-accl">можно попросить выбрать</span>
                <span className="text-tx4">
                  {e.emoji && `${e.emoji} `}{e.raw_title}
                </span>
              </p>
            </div>
            <Pct percent={e.percent} currency={e.currency_kind} unpicked className="text-[13px]" />
          </div>
        ))}
      </div>
    </>
  );
}

// `pay` is set only while the purchase amount is known.
type RowState = "pays" | "pick" | "base" | "blocked" | "ask";
type BoardRow = { key: string; e: BoardEntry; state: RowState; pay?: Payout };

// A row that pays nothing until something is done: the category picked, the
// offer activated.
const isOff = ({ e, state }: BoardRow) => (state !== "pays" && state !== "base") || e.needs_activation === true;
const paysTomorrow = (e: LookupEntry & { activation?: string }) => e.activation === "next_day";

// The order of «Чем платить», as the server ranks the search (chainRowOrder):
// what pays only from tomorrow goes last, the rest by the percent, or by what
// the purchase returns, times how often the row's codes come. On a tie the row
// that holds for certain goes first, then the one that already pays.
function byRank(x: BoardRow, y: BoardRow): number {
  const share = (r: BoardRow) => r.e.code_share ?? 1;
  const percent = (r: BoardRow) => (r.e.percent != null ? Number(r.e.percent) * share(r) : -1);
  return (
    Number(paysTomorrow(x.e)) - Number(paysTomorrow(y.e)) ||
    (x.pay && y.pay ? byPayout({ e: x.e, pay: x.pay, share: share(x) }, { e: y.e, pay: y.pay, share: share(y) }) : percent(y) - percent(x)) ||
    Number(share(x) < 1) - Number(share(y) < 1) ||
    Number(isOff(x)) - Number(isOff(y))
  );
}

// An amount in the entry's own unit; kopecks only where they are most of it.
function money(value: number, currency: string): string {
  const v = value < 10 ? value : Math.round(value);
  // Genitive: every amount here follows «до», «от» or «лимит».
  const points = v % 1 !== 0 || (v % 10 === 1 && v % 100 !== 11) ? "балла" : "баллов";
  return [groupDigits(String(v)), currency === "rub" ? "₽" : currency === "points" ? points : ""].join(" ").trim();
}

// The right edge of a row: the percent, or what the purchase gives back with
// the percent under it.
function Rate({ e, pay, unpicked, className }: { e: LookupEntry; pay?: Payout; unpicked?: boolean; className: string }) {
  if (pay?.value == null) return <PctRate entry={e} unpicked={unpicked} className={className} />;
  const muted = unpicked || pay.value === 0;
  return (
    <span className="flex flex-none flex-col items-end">
      <span
        className={`font-extrabold whitespace-nowrap ${muted ? "text-tx3" : e.currency_kind === "rub" ? "text-mint" : e.currency_kind === "points" ? "text-pts" : "text-tx4"} ${className}`}
      >
        {pay.value === 0 ? money(0, e.currency_kind) : `до ${money(pay.value, e.currency_kind)}`}
      </span>
      <span className="text-[10.5px] font-semibold text-tx4">{e.percent}%</span>
      <PointsRate entry={e} />
    </span>
  );
}

// «от 1 000 ₽», «до 3 000 баллов»: the smallest purchase in grey, the limit in
// the colour of what it is paid in.
function Bound({ word, sum, currency }: { word: "от" | "до"; sum: string; currency?: string }) {
  const [line, tint] =
    currency === "rub"
      ? ["border-mint/40", "bg-mint/20 text-mint"]
      : currency === "points"
        ? ["border-pts/40", "bg-pts/20 text-pts"]
        : ["border-tx3/40", "bg-tx3/20 text-tx3"];
  return (
    <span className={`inline-flex flex-none overflow-hidden rounded-md border text-[10.5px] leading-[15px] font-bold whitespace-nowrap ${line}`}>
      <span className={`px-[5px] ${tint}`}>{word}</span>
      <span className="px-1.5 text-tx2">{sum}</span>
    </span>
  );
}

const GOLD_CHIP = "flex-none rounded-md bg-gold/15 px-1.5 text-[10.5px] leading-[17px] font-bold text-gold";

// What the percent hangs on, along the bottom of a card, the codes first. Typing
// an amount takes nothing away; a bank-wide limit is named only when it cuts the
// result. A card that can no longer be picked keeps its codes only.
function Conditions({ row: { e, state, pay }, codes, records }: { row: BoardRow; codes: string[]; records?: CodeRecords }) {
  const least = e.min_amount;
  const cap = pay?.cappedBy ?? categoryCapValue(e);
  const terms = state !== "blocked" && [
    stackShort(e) && <span key="drum" className={GOLD_CHIP}>{stackShort(e)}</span>,
    e.needs_activation && <span key="on" className={GOLD_CHIP}>требует активации</span>,
    e.condition && <Chip key="what">{e.condition}</Chip>,
    least != null && <Bound key="least" word="от" sum={money(Number(least), "rub")} />,
    cap != null && <Bound key="cap" word="до" sum={money(Number(cap), e.currency_kind)} currency={e.currency_kind} />,
    pay?.capUnknown && pay.value ? <Chip key="unknown">лимит не указан</Chip> : null,
  ].filter(Boolean);
  if (codes.length === 0 && !(terms && terms.length > 0)) return null;
  return (
    <div className="mt-2 flex flex-wrap items-center gap-x-1.5 gap-y-[5px] border-t border-brd2 pt-2">
      <CodeTags codes={codes} records={records} />
      {terms}
    </div>
  );
}

// The outline of a card that does not pay yet. Safari leaves an uneven gap
// where a rounded `border-dashed` closes; here the dashes divide the outline
// evenly. It lies on the card's own 1px border.
function DashedOutline({ lead }: { lead?: boolean }) {
  return (
    <svg aria-hidden="true" className="pointer-events-none absolute -top-[.5px] -left-[.5px] h-[calc(100%+1px)] w-[calc(100%+1px)] overflow-visible">
      <rect
        width="100%"
        height="100%"
        rx={lead ? 19.5 : 15.5}
        pathLength="200"
        strokeDasharray="1 1"
        fill="none"
        className={lead ? "stroke-accl/45" : "stroke-dash"}
        strokeWidth={lead ? 1.5 : 1}
      />
    </svg>
  );
}

// One card of «Чем платить». Dashed, with a grey percent, it does not pay yet.
// `quiet` leaves «можно выбрать» and «Кешбэк на всё» out, `sameCodes` the
// codes: the list says it once above. `shop` is the name in the screen's title,
// which a партнёрка for that shop does not repeat.
function PayCard({
  row,
  shop,
  lead,
  quiet,
  sameCodes,
  records,
  onOpen,
}: {
  row: BoardRow;
  shop?: string;
  lead?: boolean;
  quiet?: boolean;
  sameCodes?: boolean;
  records?: CodeRecords;
  onOpen?: () => void;
}) {
  const { e, state, pay } = row;
  const codes = sameCodes ? [] : [...new Set([e, ...(e.also ?? [])].flatMap((c) => c.codes ?? []))];
  const off = isOff(row);
  const category = (c: { emoji?: string; raw_title: string }) => (
    <span key={c.raw_title} className="text-tx3">
      {c.emoji && `${c.emoji} `}
      {c.raw_title}
    </span>
  );
  // Grey is for what does not pay yet, so a percent in a currency nobody named
  // takes the ink of the text.
  const unnamed = !off && e.currency_kind !== "rub" && e.currency_kind !== "points" ? "!text-tx2" : "";
  const phrase = pickPhrase(e as BoardAvailable);
  const dashed = off && state !== "blocked";
  const border = dashed
    ? "border border-transparent"
    : `border ${lead || e.friend_name ? "border-acc/40" : "border-brd2"}`;
  const size = lead ? (pay?.value != null ? "text-[22px] leading-[27px]" : "text-[30px] leading-[36px]") : "text-[15.5px] leading-5";
  return (
    <div className={`relative isolate bg-srf text-left ${border} ${lead ? "rounded-[20px] p-3.5" : "rounded-2xl px-3 py-2"}`}>
      {dashed && <DashedOutline lead={lead} />}
      {onOpen && <RowTap entry={e} onClick={onOpen} />}
      <div className={`flex items-center ${lead ? "min-h-11 gap-3" : "min-h-[38px] gap-2.5"}`}>
        <BankBadge name={e.bank_name} size={lead ? 40 : 26} />
        <div className="min-w-0 flex-1">
          <p className={`flex flex-wrap items-center gap-x-1.5 ${lead ? "text-[16.5px] leading-[22px] font-extrabold" : "text-[13.5px] leading-[19px] font-bold"}`}>
            {e.bank_name}
            {e.friend_name && <Chip tone="friend">{e.friend_name}</Chip>}
            <HolderChip label={e.holder_label} />
          </p>
          <p className={`mt-px flex flex-wrap items-center gap-x-[7px] gap-y-0.5 font-medium ${lead ? "text-[12px] leading-[18px]" : "text-[11px] leading-[17px]"}`}>
            {e.kind === "partner" ? (
              <>
                <span className="inline-flex items-center gap-[5px] font-bold text-gold">
                  <span aria-hidden="true" className={`flex flex-none items-center justify-center rounded-[5px] bg-gold/15 leading-none font-extrabold ${lead ? "size-4 text-[10px]" : "size-[15px] text-[9.5px]"}`}>
                    ★
                  </span>
                  Партнёрка
                </span>
                {normalizeTitle(e.raw_title) !== normalizeTitle(shop ?? "") && <span className="text-tx3">«{e.raw_title}»</span>}
              </>
            ) : (
              !(state === "base" && quiet) && category(state === "base" ? { raw_title: "Кешбэк на всё" } : e)
            )}
            {e.also?.map(category)}
            {(e.kind === "super" || e.kind === "special") && state === "pays" && <span className="text-tx3">выдано банком</span>}
            {state === "pick" && !(quiet && phrase === "можно выбрать") && <span className="font-bold text-accl">{phrase}</span>}
            {state === "blocked" && <span className="font-bold text-tx3">{verdictNote(e as BoardAvailable)}</span>}
          </p>
          <PurchaseNote e={e} pay={pay} />
        </div>
        {e.percent == null ? (
          <span className="flex-none text-right text-[11px] leading-[15px] font-semibold text-tx3">
            процент
            <br />
            не указан
          </span>
        ) : (
          <Rate e={e} pay={pay} unpicked={off} className={`tracking-[-.03em] ${size} ${unnamed}`} />
        )}
        {onOpen && CHEVRON}
      </div>
      <Conditions row={row} codes={codes} records={records} />
    </div>
  );
}

const GROUP_TITLE = "mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase";
const LIST_NOTE = "mx-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-1 pb-0.5 text-[12.5px] leading-[17px] font-semibold text-tx2";

// The user's rows that pay for a part of the shop's purchases only: below the
// answer and out of its order.
export function PartialCards({ cards, date, sid }: { cards?: ShopCard[] | null; date?: string; sid: string }) {
  const { openClient, sheet } = useOpenEntry(date);
  if (!cards?.length) return null;
  return (
    <div className="space-y-1.5" data-sid={sid}>
      {sheet}
      <p className={GROUP_TITLE}>Только для части покупок</p>
      {cards.map(({ state, entry: e }, i) => (
        <PayCard key={i} row={{ key: `${i}`, e, state: state === "selected" ? "pays" : "pick" }} onOpen={() => openClient(e.bank_client_id)} />
      ))}
    </div>
  );
}

// Why a purchase returns less than its percent: it is under the bank's step, or
// over the bank's own ceiling on one purchase.
function PurchaseNote({ e, pay }: { e: LookupEntry; pay?: Payout }) {
  if (pay?.underStep) {
    return (
      <p className="mt-0.5 text-[10.5px] leading-snug font-medium text-tx3">платит только за каждые полные {money(pay.underStep, "rub").replaceAll(" ", "\u00a0")}</p>
    );
  }
  if (!pay?.overCeiling || !e.purchase_ceiling) return null;
  const sum = money(Number(e.purchase_ceiling), "rub").replaceAll(" ", "\u00a0");
  const text = {
    excess: `платит только за первые ${sum} покупки`,
    whole: `не платит за покупки от ${sum}`,
    unstated: `за покупку дороже ${sum} может не заплатить`,
    "": "",
  }[e.purchase_ceiling_over ?? ""];
  return (
    <p className="mt-0.5 text-[10.5px] leading-snug font-medium text-tx3">
      {text}
      {e.purchase_ceiling_ordinary && ", если тариф обычный"}
    </p>
  );
}

// The purchase amount typed over the list, in whole rubles. Kept on the
// history entry, so «назад» from a bank's menu returns to the same order.
function useAmount() {
  const [kept, setKept] = useKeptState<string>("amount", "");
  const [text, setText] = useState(kept);
  useEffect(() => {
    const t = setTimeout(() => setKept(text), 400);
    return () => clearTimeout(t);
  }, [text, setKept]);
  return { text, setText, amount: Number(text) };
}

// The list's heading and, on its right, the switches that change this list.
export function PayHeading({ children }: { children?: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
      <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">Чем платить</p>
      <div className="ml-auto flex items-center gap-2">{children}</div>
    </div>
  );
}

// Rows that are no answer to «чем платить» as such: they pay through a service
// of the bank, and the row says which. Below the answer and out of its order.
function OtherWays({ title, cards, date, sid }: { title: string; cards?: ShopCard[] | null; date?: string; sid: string }) {
  const { openClient, sheet } = useOpenEntry(date);
  if (!cards?.length) return null;
  return (
    <div className="space-y-1.5" data-sid={sid}>
      {sheet}
      <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">{title}</p>
      <div className="divide-y divide-brd overflow-hidden rounded-2xl border border-brd bg-srf/60">
        {cards.map(({ state, entry: e }, i) => {
          const picked = state === "selected";
          return (
            <div key={i} className="relative isolate flex w-full items-center gap-2.5 px-3 py-2.5 text-left">
              <RowTap entry={e} onClick={() => openClient(e.bank_client_id)} />
              <BankBadge name={e.bank_name} size={22} />
              <span className="min-w-0 flex-1">
                <span className="block text-[13px] leading-snug font-bold">
                  {e.emoji && `${e.emoji} `}
                  {e.raw_title}
                </span>
                <span className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                  <span className={`h-1.5 w-1.5 flex-none rounded-full ${picked ? "bg-mint" : "border-[1.5px] border-tx4"}`} />
                  <span className={picked ? "font-bold text-mint" : "font-semibold text-tx3"}>{picked ? "выбрана" : "можно выбрать"}</span>
                  <HolderChip label={e.holder_label} />
                  {e.condition && <Chip>{e.condition}</Chip>}
                  {leastPurchase(e) && <Chip>{leastPurchase(e)}</Chip>}
                  {categoryCap(e) && <Chip>{categoryCap(e)}</Chip>}
                </span>
              </span>
              <PctRate entry={e} unpicked={!picked} className="text-[15px]" />
              {CHEVRON}
            </div>
          );
        })}
      </div>
    </div>
  );
}

// The «Чем платить» list: the picked rows, the name-matched партнёрки and the
// rows that can still be picked, in one order (byRank). The first card is the
// answer and is drawn larger. When none of them has the code, the base rates
// answer instead, under a heading of their own.
// `control` is what else narrows the list (CB-15's places); it sits in the
// heading, next to the friends' switch. `records` counts the shop's codes, for
// the chips that name them. `date` is the one the board was asked with.
export function Leaderboard({
  board,
  date,
  matches,
  shop,
  records,
  sid,
  control,
  onFriends,
}: {
  board: MccBoard;
  date?: string;
  matches: LookupEntry[];
  shop?: string;
  records?: CodeRecords;
  sid?: string;
  control?: React.ReactNode;
  onFriends?: (on: boolean) => void;
}) {
  const [withFriends, setWithFriends] = useState(initWithFriends);
  const [showBase, setShowBase] = useState(false);
  const { openClient, openEntry, sheet } = useOpenEntry(date);
  const { text, setText, amount } = useAmount();

  const ranked = (board.ranked ?? []).filter((e) => withFriends || !e.friend_name);
  // The toggle has to know about every friend surface, not just the ranked
  // one: a friend who has the row but has not picked it is exactly the case
  // where their name would otherwise be unhideable.
  const hasFriends = (board.ranked ?? []).some((e) => e.friend_name) || (board.friend_available ?? []).length > 0;
  let rows: BoardRow[] = [
    ...ranked.map((e, i): BoardRow => ({ key: `e${i}`, state: "pays", e })),
    ...matches.map((e, i): BoardRow => ({ key: `p${i}`, state: "pays", e })),
    ...(board.available ?? []).map((e): BoardRow => ({ key: `a${e.offer_id}`, state: "pick", e })),
  ];
  let base = board.base ?? [];
  const baseRow = (e: BoardEntry, i: number): BoardRow => ({ key: `b${i}`, state: "base", e });
  const blocked = board.blocked ?? [];
  const friendAvailable = withFriends ? (board.friend_available ?? []) : [];
  // No category anywhere, not even one out of reach or a friend's.
  const onlyBase = rows.length === 0 && blocked.length === 0 && friendAvailable.length === 0;
  const baseAnswers = rows.length === 0 && base.length > 0;
  if (baseAnswers) {
    rows = base.map(baseRow);
    base = [];
  }
  const payOf = (e: LookupEntry) => (amount > 0 ? payoutOf(e, amount) : undefined);
  if (amount > 0) {
    const listed = rows.map((row) => row.e);
    const joins = (e: LookupEntry) => baseJoins(e, listed, amount);
    rows = [...rows, ...base.filter(joins).map(baseRow)].map((row) => ({ ...row, pay: payoutOf(row.e, amount) }));
    base = base.filter((e) => !joins(e));
  }
  rows.sort(byRank);

  // Said once over the list when it is true of every card in it.
  const codesOf = (e: BoardEntry) => (e.also?.length ? "" : (e.codes ?? []).join(" "));
  const sameCodes = rows.length > 1 && codesOf(rows[0].e) !== "" && rows.every((row) => codesOf(row.e) === codesOf(rows[0].e));
  const nonePicked = rows.length > 1 && rows.every((row) => row.state === "pick");
  const assumedMir = !onlyBase && [...rows.map((row) => row.e), ...base, ...blocked, ...friendAvailable].some((e) => e.assumed_mir);

  const friends = hasFriends && (
    <button
      type="button"
      role="switch"
      aria-checked={withFriends}
      aria-label="Карты друзей в подборе"
      data-sid="CB-11.d"
      onClick={() => {
        localStorage.setItem(FRIENDS_KEY, withFriends ? "off" : "on");
        setWithFriends(!withFriends);
        onFriends?.(!withFriends);
      }}
      className={`-my-1.5 flex items-center gap-1.5 py-1.5 text-[11.5px] transition ${withFriends ? "font-bold text-accl" : "font-semibold text-tx3"}`}
    >
      друзья
      <span className={`h-4 w-7 flex-none rounded-full p-0.5 transition ${withFriends ? "bg-acc" : "bg-inset"}`}>
        <span className={`block h-3 w-3 rounded-full bg-white transition ${withFriends ? "translate-x-3" : ""}`} />
      </span>
    </button>
  );
  const heading = <PayHeading>{friends}{control}</PayHeading>;

  // friendAvailable belongs in this guard: it is served independently of the
  // viewer's own rows, so «your banks say nothing, a friend could pick it» is
  // precisely the state that used to render as an empty board.
  if (rows.length === 0 && base.length === 0 && blocked.length === 0 && friendAvailable.length === 0) {
    return (
      <div className="space-y-1.5">
        {sheet}
        {heading}
        <Card className="space-y-1.5 p-4 text-center">
          <p className="text-sm font-semibold text-tx2">{date ? `На ${monthNameOf(date)} подходящей карты нет` : "Подходящей карты нет"}</p>
          <p className="text-[10.5px] font-medium text-tx4">
            {date
              ? "Проверь, добавлены ли категории на этот месяц."
              : "Среди категорий твоих банков нет подходящей, или мы о ней пока не знаем."}
          </p>
        </Card>
      </div>
    );
  }

  return (
    <>
      {sheet}
      <div className="space-y-1.5" data-sid={sid}>
        {/* The heading belongs to the list — with nothing rankable it would
            head nothing; it stays for the controls it carries. */}
        {(rows.length > 0 || base.length > 0 || control || friends) && heading}
        {(rows.length > 0 || base.length > 0) && (
          <div className="space-y-1" data-sid="CB-11.l">
            <label className="flex items-center gap-2">
              <span className="mx-0.5 min-w-0 flex-1 text-[12px] font-semibold text-tx3">Сумма покупки</span>
              <span className="relative w-32 flex-none">
                <Input
                  inputMode="numeric"
                  value={text}
                  // Whole rubles; a pasted «60 000,50» keeps its 60000.
                  onChange={(e) => setText(e.target.value.replace(/[.,].*$/, "").replace(/\D/g, "").slice(0, 8))}
                  placeholder="не обязательно"
                  className="!py-1.5 !pr-7 text-right placeholder:text-[11px]"
                />
                <span className="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm font-medium text-tx4">₽</span>
              </span>
            </label>
            {amount > 0 && (
              <p className="mx-0.5 text-[10.5px] leading-snug font-medium text-tx4">Это максимум: остаток лимита приложению неизвестен.</p>
            )}
          </div>
        )}
        {baseAnswers && blocked.length > 0 && <p className={LIST_NOTE}>Нужная категория не выбрана.</p>}
        {sameCodes && (
          <p className={LIST_NOTE}>
            Кешбэк только с {rows[0].e.codes!.length > 1 ? "кодами" : "кодом"} <CodeTags codes={rows[0].e.codes!} records={records} />
          </p>
        )}
        {nonePicked && <p className={LIST_NOTE}>Категории ещё не выбраны, это можно сделать в приложении банка.</p>}
        {baseAnswers && <p className={GROUP_TITLE}>Кешбэк на всё</p>}
        {rows.map((row, i) => (
          <PayCard
            key={row.key}
            row={row}
            shop={shop}
            lead={i === 0}
            quiet={nonePicked || baseAnswers}
            sameCodes={sameCodes}
            records={records}
            onOpen={() => (row.state === "pick" ? openClient(row.e.bank_client_id) : openEntry(row.e))}
          />
        ))}
      </div>

      {/* The bank has the category, but this period can no longer take it: no
          answer for today, and the reason why it is not one. */}
      {blocked.length > 0 && (
        <div className="space-y-1.5" data-sid="CB-11.h">
          <p className={GROUP_TITLE}>Сейчас уже не выбрать</p>
          {blocked.map((e) => (
            <PayCard key={e.offer_id} row={{ key: `${e.offer_id}`, state: "blocked", e }} records={records} onOpen={() => openClient(e.bank_client_id)} />
          ))}
        </div>
      )}

      {/* No tap: the pick is the friend's to make. */}
      {friendAvailable.length > 0 && (
        <div className="space-y-1.5" data-sid="CB-11.p">
          <p className={GROUP_TITLE}>Можно попросить друга выбрать</p>
          {friendAvailable.map((e, i) => (
            <PayCard key={i} row={{ key: `${i}`, state: "ask", e }} records={records} />
          ))}
        </div>
      )}

      {/* Everything without an exact answer — incl. every bank whose MCC
          memberships are not ingested yet — answers with its base row. */}
      {base.length > 0 && (
        <div className="space-y-1.5" data-sid="CB-11.f">
          <button
            type="button"
            aria-expanded={showBase}
            onClick={() => setShowBase(!showBase)}
            className="flex w-full items-center gap-2 rounded-xl border border-brd bg-srf/60 px-3 py-2.5 text-left"
          >
            {/* One line used to carry three meanings of «·»: a count, a
                банк·держатель pair, and a comma-separated neighbour list.
                Count becomes a pill, each bank its own chip, and «·» is left
                to the pair that owns it. */}
            <span className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
              <span className="text-xs font-semibold text-tx4">Кешбэк на всё</span>
              <span className="rounded-md bg-inset px-1.5 text-[10.5px] font-bold text-tx3">{base.length}</span>
              {base.map((e, i) => (
                <span key={i} className="rounded-md border border-brd2 px-1.5 py-[1px] text-[10.5px] font-semibold text-tx4">
                  {e.bank_name} {e.holder_label && <span className="text-tx4/70">{e.holder_label}</span>}
                </span>
              ))}
            </span>
            <span className="text-[9px] text-tx4">{showBase ? "▲" : "▼"}</span>
          </button>
          {showBase &&
            base.map(baseRow).map((row) => <PayCard key={row.key} row={{ ...row, pay: payOf(row.e) }} quiet records={records} onOpen={() => openEntry(row.e)} />)}
        </div>
      )}

      {assumedMir && <p className="mx-0.5 text-[11.5px] leading-snug font-medium text-tx3">Где система карты не указана, считаем, что это Мир.</p>}
    </>
  );
}

// The точка screen (12a): «О точке» first, then the leaderboard.
function PointScreen({ mcc, merchant, posID }: { mcc: string; merchant: string | null; posID: string | null }) {
  const [month, setMonth] = useViewedMonth();
  const date = askedDate(month);
  const board = useQuery({
    queryKey: ["mcc-board", mcc, posID, date],
    // Another month's cards stay, dimmed, until the new ones arrive.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === mcc && prevQuery.queryKey[2] === posID ? prev : undefined),
    queryFn: async () =>
      unwrap(
        await api.GET("/api/v1/cashback/mcc-board", { params: { query: { code: Number(mcc), date, ...(posID ? { point: posID } : {}) } } }),
      ),
  });
  const point = useQuery({
    queryKey: ["mcc-point", posID],
    enabled: posID != null,
    retry: false,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/points-of-sale/{id}", { params: { path: { id: posID! } } })),
  });
  const codes = useQuery({
    queryKey: ["point-codes", posID],
    enabled: point.data != null,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/points-of-sale/{id}/codes", { params: { path: { id: posID! } } })),
  });
  // The point's identity comes from the API, never from the address bar.
  // `?merchant=` used to be rendered as the title on its own, so any hand-made
  // link — including one to a row still in moderation or already rejected —
  // opened as a normal точка продаж, and even landed in «Недавнее» (report
  // 2026-08-27). The API scopes those rows away; the screen has to respect
  // that answer instead of drawing the name it was handed.
  const named = point.data?.name;
  // …and only when the API actually answered. `point` carries retry:false, so
  // a request that never reached the server fails instantly, and «такой точки
  // в базе нет» would be the screen's verdict on an outage — a false negative
  // on the one screen a checkout lands on. A link with no id at all needs no
  // answer: nothing was ever asked.
  const pointAnswered =
    posID == null || point.data != null || (point.error instanceof ApiError && point.error.status === 404);
  const unresolved = merchant != null && merchant !== "" && named == null && pointAnswered;
  const loadingPoint = posID != null && point.isPending;
  const title = named ?? `MCC ${mcc}`;
  const chain = point.data?.chain;
  const partnerMatch = useQuery({
    queryKey: ["partner-match", named, date],
    enabled: named != null && named !== "",
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === named ? prev : undefined),
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/partner-offers/match", { params: { query: { query: named!, date } } })),
  });

  const matches = partnerMatch.data?.matches ?? [];
  const by = board.data?.by;
  const resolve = useQuery({
    queryKey: ["mcc-resolve", mcc],
    enabled: by?.unknown === true,
    retry: false,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/resolve", { params: { query: { code: mcc } } })),
  });

  useEffect(() => {
    if (!named) return;
    pushRecent({
      label: named,
      sub: `MCC ${mcc}`,
      to: `/pos?mcc=${mcc}&merchant=${encodeURIComponent(named)}${posID ? `&pos=${posID}` : ""}`,
      chain,
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [named, mcc, posID, chain?.logo_url]);

  return (
    <>
      <MonthHeader
        mark={chain && <ChainLogo name={chain.name} url={chain.logo_url} size={36} />}
        title={loadingPoint ? "…" : title}
        tag={named != null ? "точка продаж" : undefined}
        month={month}
        onMonth={setMonth}
      />

      {/* A link naming a point the base will not serve: on moderation, rejected,
          deleted, or simply invented. The MCC below is still a real answer, so
          the screen degrades to it rather than 404-ing the whole page. */}
      {unresolved && !loadingPoint && (
        <Card className="space-y-1 p-4" data-sid="CB-11.i">
          <p className="text-sm font-semibold text-tx2">Такой точки в базе нет</p>
          <p className="text-[11.5px] font-medium text-tx4">
            Ссылка могла вести на точку, которая ещё на модерации или отклонена. Ниже — чем платить по MCC {mcc}.
          </p>
        </Card>
      )}

      {/* The point could not be loaded at all — say so instead of letting the
          block above call it missing. */}
      {point.isError && !pointAnswered && <ErrMsg error={point.error} />}

      {board.isPending && <Spinner />}
      {board.isError && <ErrMsg error={board.error} />}
      {/* Nothing tells this shop from the others with its code: the note says
          so, and only a партнёрка found by the name can still answer. */}
      {by?.unknown && (
        <Card className="space-y-1.5 p-4" data-sid="CB-11.j">
          <p className="text-sm font-semibold text-tx2">По этому коду карту не подобрать</p>
          <p className="text-[12px] leading-snug font-medium text-tx3">{resolve.data?.code.note}</p>
        </Card>
      )}
      {board.data && !(by?.unknown && matches.length === 0) && (
        <div className={`space-y-2.5 transition-opacity ${board.isPlaceholderData || partnerMatch.isPlaceholderData ? "opacity-50" : ""}`}>
          <Leaderboard board={by?.unknown ? {} : board.data} date={date} matches={matches} shop={named} sid="CB-11.c" />
        </div>
      )}
      {by && !by.unknown && (
        <p className="mx-0.5 text-[12px] leading-snug font-medium text-tx3" data-sid="CB-11.j">
          {by.code ? (
            <>
              Код {mcc} общий для разных магазинов, поэтому подбираем карты по коду {by.code} из названия магазина, которое видит банк. Банк
              может посчитать иначе.
            </>
          ) : (
            <>
              Код {mcc} общий для разных магазинов, поэтому подбираем карты как для сети{" "}
              <Link to={`/chain/${by.chain_id}`} className="text-accl underline decoration-accl/40">
                {by.chain_name}
              </Link>
              . Банк может посчитать иначе.
            </>
          )}
        </p>
      )}

      <PartialCards cards={board.data?.limited} date={date} sid="CB-11.k" />

      {point.data && codes.data && (
        <PointCodes
          id={point.data.id}
          shop={[point.data.name, point.data.type === "offline" && point.data.address].filter(Boolean).join(", ")}
          data={codes.data}
        />
      )}

      <AboutPoint mcc={codes.data?.codes?.[0]?.mcc ?? mcc} point={point.data} codesShown={point.data != null && !codes.isError} />
    </>
  );
}

// The sub-line of a card whose category is still to be chosen.
function PickLine({ e }: { e: BoardAvailable }) {
  return (
    <>
      <span className="h-1.5 w-1.5 flex-none rounded-full border-[1.5px] border-tx4" />
      <span className="font-semibold text-tx3">можно выбрать</span>
      {verdictNote(e) && <Chip>{verdictNote(e)}</Chip>}
      <span className="text-tx4">{e.raw_title}</span>
      {leastPurchase(e) && <Chip>{leastPurchase(e)}</Chip>}
      {categoryCap(e) && <Chip>{categoryCap(e)}</Chip>}
    </>
  );
}

// The category screen (?cat=): the canonical lookup, kept on the 2b verdict
// layout — a category is not MCC-driven and stays canonical by design.
function CategoryScreen({ slug }: { slug: string }) {
  const categories = useCategories();
  const cards = useCards();
  const [withFriends, setWithFriends] = useState(initWithFriends);
  const [baseToggled, setBaseToggled] = useState(false);
  const [month, setMonth] = useViewedMonth();
  const date = askedDate(month);
  const { openClient, openEntry, sheet } = useOpenEntry(date);
  const canon = (categories.data ?? []).find((c) => c.slug === slug);
  const title = canon?.title_ru ?? "Категория";

  const lookup = useQuery({
    queryKey: date ? ["lookup", slug, date] : ["lookup", slug],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/lookup", { params: { query: { category: slug, date } } })),
  });

  useEffect(() => {
    if (!canon) return;
    pushRecent({
      label: canon.title_ru,
      emoji: canon.emoji || FALLBACK_EMOJI,
      to: `/pos?cat=${slug}`,
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [canon?.slug]);

  const rankedAll = lookup.data?.ranked ?? [];
  // A friend's unpicked row counts as a friend card here too: without it the
  // toggle vanished for a friend who has only those, leaving their name on
  // screen with no way to hide it — the defect the MCC board had.
  const friendAvailable = withFriends ? (lookup.data?.friend_available ?? []) : [];
  const hasFriendCards = rankedAll.some((e) => e.friend_name) || (lookup.data?.friend_available ?? []).length > 0;
  const rows = categoryRows(rankedAll.filter((e) => withFriends || !e.friend_name), lookup.data?.available ?? []);
  const bestRow = leadOf(rows);
  const best = bestRow?.e;
  const others = rows.filter((r) => r !== bestRow);
  const blocked = lookup.data?.blocked ?? [];
  const services = lookup.data?.services ?? [];
  const baseClients = (lookup.data?.fallback ?? []).filter((e) => !e.friend_name);
  // With no card for the category itself, «Кешбэк на всё» is the answer and
  // opens unfolded.
  const showBase = baseToggled !== (rows.length === 0);
  const nothing =
    lookup.data != null &&
    rows.length + blocked.length + services.length + baseClients.length + friendAvailable.length === 0;
  const cardChipsOf = (e: LookupEntry) =>
    (cards.data ?? [])
      .filter((c) => c.bank_client_id === e.bank_client_id)
      .map((c) => `··${String(c.last_4_digits).padStart(4, "0")}`)
      .join(" ");

  return (
    <>
      {sheet}
      <MonthHeader title={title} tag="категория" month={month} onMonth={setMonth} />

      {lookup.isPending && <Spinner />}
      {lookup.isError && <ErrMsg error={lookup.error} />}

      {/* The verdict is a row, not a plaque (6a). Tap opens the bank menu. */}
      {best && (
        <div
          data-sid="CB-11.a"
          className={`relative isolate flex w-full items-center gap-3 text-left ${
            bestRow?.pick ? "rounded-2xl border border-dashed border-dash bg-srf/50 px-3 py-3" : "border-b border-brd px-0.5 pb-3"
          }`}
        >
          <RowTap entry={best} onClick={() => (bestRow?.pick ? openClient(best.bank_client_id) : openEntry(best))} />
          <BankBadge name={best.bank_name} size={38} />
          <div className="min-w-0 flex-1">
            <p className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[17px] leading-tight font-extrabold tracking-tight">
              {best.bank_name}
              <HolderChip label={best.holder_label} />
              {best.friend_name && <Chip tone="friend">друг · {best.friend_name}</Chip>}
            </p>
            {/* ТУР 19: discrete facts as discrete chips. One «·»-joined line
                truncated from the right, so the cap — the thing that decides
                whether the percent survives the purchase — was the first to
                go. Chips wrap instead, and the mechanic keeps its gold. */}
            <p className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium empty:hidden">
              {bestRow?.pick ? (
                <PickLine e={bestRow.pick} />
              ) : best.friend_name ? (
                <>
                  <span className="text-tx3">попроси оплатить — @{best.friend_username}</span>
                  {leastPurchase(best) && <span className="text-tx4">{leastPurchase(best)}</span>}
                </>
              ) : (
                <>
                  {cardChipsOf(best) && (
                    <span className="rounded-md border border-brd2 px-1.5 py-[1px] font-semibold text-tx3">{cardChipsOf(best)}</span>
                  )}
                  {(stackShort(best) || best.kind === "super" || best.kind === "special") && (
                    <span className="rounded-md border border-gold/30 bg-gold/10 px-1.5 py-[1px] font-bold text-gold">
                      {stackShort(best) || (best.kind === "super" ? "барабан" : `спец · «${best.raw_title}»`)}
                    </span>
                  )}
                  {best.kind === "partner" && <PartnerConditions e={best} />}
                  {leastPurchase(best) && <span className="text-tx4">{leastPurchase(best)}</span>}
                  {categoryCap(best) && <span className="text-tx4">{categoryCap(best)}</span>}
                </>
              )}
            </p>
          </div>
          <span className="flex-none text-right">
            <PctRate entry={best} unpicked={bestRow?.pick != null} className="text-[40px] leading-[.8] tracking-tighter" />
          </span>
          {CHEVRON}
        </div>
      )}

      {nothing && (
        <Card className="space-y-1.5 p-4 text-center">
          <p className="text-sm font-semibold text-tx2">
            {hasFriendCards ? "Эта категория есть только у друзей" : `В ${monthIn(month)} этой категории нет в твоих списках`}
          </p>
          <p className="text-[12px] font-medium text-tx3">
            {hasFriendCards ? "Включи карты друзей, чтобы их увидеть." : "Если она есть в приложении банка, добавь её в категории месяца."}
          </p>
        </Card>
      )}

      {!!lookup.data && (
        <>
          {hasFriendCards && (
            <button
              type="button"
              data-sid="CB-11.d"
              onClick={() => {
                localStorage.setItem(FRIENDS_KEY, withFriends ? "off" : "on");
                setWithFriends(!withFriends);
              }}
              className={`flex w-full items-center justify-between rounded-xl border px-3 py-2 text-[12px] font-semibold transition ${
                withFriends ? "border-acc/40 bg-acc/10 text-accl" : "border-brd2 bg-srf2 text-tx3"
              }`}
            >
              Карты друзей в подборе
              <span className={`h-5 w-9 flex-none rounded-full p-0.5 transition ${withFriends ? "bg-acc" : "bg-inset"}`}>
                <span className={`block h-4 w-4 rounded-full bg-white transition ${withFriends ? "translate-x-4" : ""}`} />
              </span>
            </button>
          )}

          <div className="space-y-1.5" data-sid="CB-11.c">
            {/* Guarded like its twin above: with nothing to list it would head
                nothing. */}
            {others.length > 0 && (
              <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">
                {best ? "Остальные банки" : "Только в отдельных магазинах"}
              </p>
            )}
            {others.map(({ key, e, pick }) => {
              if (pick) {
                return (
                  <div
                    key={key}
                    className="relative isolate flex w-full items-center gap-2.5 rounded-2xl border border-dashed border-dash bg-srf/50 px-3 py-2.5 text-left"
                  >
                    <RowTap entry={e} onClick={() => openClient(e.bank_client_id)} />
                    <BankBadge name={e.bank_name} size={26} />
                    <div className="min-w-0 flex-1">
                      <p className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[13.5px] font-bold">
                        {e.bank_name}
                        <HolderChip label={e.holder_label} />
                      </p>
                      <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                        <PickLine e={pick} />
                      </p>
                    </div>
                    <PctRate entry={e} unpicked className="text-[15px]" />
                    {CHEVRON}
                  </div>
                );
              }
              const st = stateOf(e);
              return (
                <div
                  key={key}
                  className={`relative isolate flex w-full items-center gap-2.5 rounded-2xl border px-3 py-2.5 text-left ${e.friend_name ? "border-acc/40 bg-srf" : "border-brd2 bg-srf"}`}
                >
                  <RowTap entry={e} onClick={() => openEntry(e)} />
                  <BankBadge name={e.bank_name} size={26} />
                  <div className="min-w-0 flex-1">
                    {/* The state is a property of that row, so it rides the
                        bank's line; the bank's own category is a thing of its
                        own and gets its own chip. */}
                    <p className="flex flex-wrap items-center gap-1.5 text-[13.5px] font-bold">
                      <span className="min-w-0 truncate">{e.bank_name}</span>
                      <HolderChip label={e.holder_label} />
                      <span className="flex flex-none items-center gap-1 text-[10.5px]">
                        <span className={`h-1.5 w-1.5 flex-none rounded-full ${st.dot}`} />
                        <span className={`font-bold ${st.tone}`}>{st.word}</span>
                      </span>
                    </p>
                    {(e.raw_title || e.friend_name || e.min_amount) && (
                      <p className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                        {e.kind === "partner" ? (
                          <PartnerConditions e={e} />
                        ) : (
                          e.raw_title && (
                            <span className="rounded-md border border-brd2 px-1.5 py-[1px] font-semibold text-tx3">{e.raw_title}</span>
                          )
                        )}
                        {leastPurchase(e) && <Chip>{leastPurchase(e)}</Chip>}
                        {e.friend_name && <Chip tone="friend">друг · {e.friend_name}</Chip>}
                      </p>
                    )}
                  </div>
                  <PctRate entry={e} className="text-[15px]" />
                  {CHEVRON}
                </div>
              );
            })}
          </div>

          <OtherWays title={rows.length > 0 ? "Или через…" : "Только через…"} cards={services} date={date} sid="CB-11.k" />

          <BlockedRows rows={blocked} friendRows={friendAvailable} date={date} />

          {baseClients.length > 0 && (
            <div className="rounded-xl border border-brd bg-srf/60 px-3 py-2.5" data-sid="CB-11.f">
              <button type="button" onClick={() => setBaseToggled(!baseToggled)} className="flex w-full items-center gap-2 text-left">
                <span className="min-w-0 flex-1 text-xs font-semibold text-tx4">
                  Кешбэк на всё · {baseClients.length} —{" "}
                  {baseClients.map((e) => (e.holder_label ? `${e.bank_name} · ${e.holder_label}` : e.bank_name)).join(", ")}
                </span>
                <span className="text-[9px] text-tx4">{showBase ? "▲" : "▼"}</span>
              </button>
              {showBase && (
                <div className="mt-2 space-y-2 border-t border-brd/60 pt-2">
                  {baseClients.map((e, i) => (
                    <div key={i} className="flex items-center gap-2">
                      <BankBadge name={e.bank_name} size={18} />
                      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 text-xs font-semibold text-tx2">
                        {e.bank_name}
                        <HolderChip label={e.holder_label} />
                        <span className="min-w-0 truncate font-medium text-tx4">{e.raw_title}</span>
                      </span>
                      <PctRate entry={e} className="text-[13px]" />
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </>
      )}
    </>
  );
}

export default function Pos() {
  const [params] = useSearchParams();
  const mcc = params.get("mcc");
  const merchant = params.get("merchant");
  const catParam = params.get("cat");
  const posID = params.get("pos");

  // A bare code is a code question, not a точка — the code screen answers it.
  if (mcc != null && merchant == null && posID == null) {
    return <Navigate to={`/mcc/${mcc}`} replace />;
  }
  if (mcc != null) return <PointScreen mcc={mcc} merchant={merchant} posID={posID} />;
  if (catParam != null) return <CategoryScreen slug={catParam} />;
  return <Navigate to="/search" replace />;
}
