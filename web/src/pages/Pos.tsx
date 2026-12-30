import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, ApiError, type LookupEntry, type Schemas } from "../api/client";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { useBanks, useCards, useCategories, useKeptState } from "../hooks";
import { BackButton, BankBadge, Card, ChainLogo, Chip, ErrMsg, HolderChip, Input, MccCodesLink, Pct, Spinner } from "../components/ui";
import { PartnerSheet } from "../components/Partners";
import { PointCodes } from "../components/CodeMarks";
import { PaymentSystemLogo } from "../components/PaymentSystemLogo";
import { PctRate, PointsRate } from "../components/Points";
import {
  FALLBACK_EMOJI,
  FRIENDS_KEY,
  POS_TYPE_RU,
  categoryCap,
  categoryRows,
  leastPurchase,
  dayWords,
  groupDigits,
  initWithFriends,
  isOneShop,
  leadOf,
  monthIn,
  monthKey,
  plural,
  todayISO,
  verdictNote,
} from "../lib";
import { baseJoins, byPayout, payoutOf, type Payout } from "../payout";
import { pushRecent } from "../recent";

// CB-11 «Точка продаж» (redesign 12a): one ranked leaderboard «Чем платить —
// по убыванию», no hero, then «О точке» — the answer comes before the MCC it
// was found by. Every row got here through EXACT per-bank matching
// (10b variant 3): the bank's own category holds the point's MCC. Banks
// without ingested MCC memberships fall to the «Кешбэк на всё» fold —
// approximate ranking on an MCC screen was rejected outright (2026-08-27).
//
// The board ranks by the nominal percent across currencies
// (2026-08-27): ordering is not conversion, so invariant 5 stands — the
// percent's colour carries the currency. With the purchase amount typed in,
// it ranks by what that purchase returns, rubles before points (payout.ts).
//
// The category context (?cat=, from the feed's base row and search) keeps
// the canonical lookup and the 2b verdict-row layout.

// `codes` comes only from a chain's board (CB-15): the row holds for these
// codes, and the card could get another one.
type BoardEntry = LookupEntry & { codes?: string[] | null };
type BoardAvailable = Schemas["AvailableEntryDTO"] & { codes?: string[] | null };
type ShopCard = Schemas["ShopCardDTO"];
type MccBoard = {
  ranked?: BoardEntry[] | null;
  available?: BoardAvailable[] | null;
  blocked?: BoardAvailable[] | null;
  friend_available?: BoardAvailable[] | null;
  base?: BoardEntry[] | null;
};

function CodesChip({ codes }: { codes?: string[] | null }) {
  if (!codes?.length) return null;
  return (
    <span className="rounded-md border border-warn/30 bg-warn/10 px-1.5 py-[1px] font-bold text-warn">
      если код {codes.join(" или ")}
    </span>
  );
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
// for today's month; a friend's menu isn't ours to open; a партнёрка opens
// its own sheet — it is no row of a menu, and a bank-wide one has no one menu
// to lead to. The caller renders `sheet`.
function useOpenEntry() {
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
        queryKey: ["overview"],
        queryFn: async () => unwrap(await api.GET("/api/v1/cashback/overview")),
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
    else navigate(`/periods/new?client=${c.bank_client_id}&month=${monthKey(todayISO())}`);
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

// One board row's percent as a number, unknown last.
function pctOf(p?: string | null): number {
  return p != null ? parseFloat(p) : -1;
}

// «Есть у банка, но не выбрано»: rows the bank does hold for this answer, in a
// period that can no longer take them — slots full, or a one-shot menu
// already confirmed. Dead ends, so they stay out of the percent leaderboard
// (they pay nothing here) and carry no CTA; what they carry is the fact the
// board looked broken without — «у этого банка эта категория есть, просто не
// выбрана». The client's real answer for this point stays in the base fold
// below. A tap opens the bank's menu, where next period is picked.
function BlockedRows({ rows, friendRows = [] }: { rows: BoardAvailable[]; friendRows?: BoardAvailable[] }) {
  const { openClient } = useOpenEntry();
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
                <CodesChip codes={e.codes} />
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
                <CodesChip codes={e.codes} />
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
type BoardRow = { key: string; percent?: string | null; pay?: Payout } & (
  | { kind: "entry" | "base"; e: BoardEntry }
  | { kind: "avail"; a: BoardAvailable }
);

const entryOfRow = (row: BoardRow): LookupEntry => (row.kind === "avail" ? row.a : row.e);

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

// The limit of a row: its category's one, or, for a known amount, whatever
// decided the result.
function LimitChip({ e, pay }: { e: LookupEntry; pay?: Payout }) {
  if (!pay) {
    return (
      <>
        {leastPurchase(e) && <Chip>{leastPurchase(e)}</Chip>}
        {categoryCap(e) && <Chip>{categoryCap(e)}</Chip>}
      </>
    );
  }
  if (pay.below != null) return <Chip>только от {money(pay.below, "rub")}</Chip>;
  if (pay.cappedBy != null) return <Chip>лимит {money(pay.cappedBy, e.currency_kind)}</Chip>;
  return pay.capUnknown && pay.value ? <Chip>лимит не указан</Chip> : null;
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
export function PayHeading({ ranked, children }: { ranked?: boolean; children?: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
      <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">Чем платить{ranked && " — по убыванию"}</p>
      <div className="ml-auto flex items-center gap-2">{children}</div>
    </div>
  );
}

// Rows that are no answer to «чем платить» as such: they pay for a part of the
// purchases, or through a service of the bank, and the row says which. Below
// the answer and out of its order.
export function OtherWays({ title, cards, sid }: { title: string; cards?: ShopCard[] | null; sid: string }) {
  const { openClient, sheet } = useOpenEntry();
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
                  <LimitChip e={e} />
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

// The «Чем платить — по убыванию» leaderboard (12a): selected rows, the
// name-matched партнёрки and the still-pickable «свободный слот» rows in one
// list, nominal percent descending. The winner is the top row — bank-color
// stripe and a bigger rate, no hero plaque.
// `control` is what else narrows the list (CB-15's places); it sits in the
// heading, next to the friends' switch.
export function Leaderboard({
  board,
  matches,
  sid,
  control,
  onFriends,
}: {
  board: MccBoard;
  matches: LookupEntry[];
  sid?: string;
  control?: React.ReactNode;
  onFriends?: (on: boolean) => void;
}) {
  const [withFriends, setWithFriends] = useState(initWithFriends);
  const [showBase, setShowBase] = useState(false);
  const banks = useBanks();
  const { openClient, openEntry, sheet } = useOpenEntry();
  const { text, setText, amount } = useAmount();
  const colorOf = (bank: string) => (banks.data ?? []).find((b) => b.name === bank)?.color_hex ?? undefined;

  const ranked = (board.ranked ?? []).filter((e) => withFriends || !e.friend_name);
  // The toggle has to know about every friend surface, not just the ranked
  // one: a friend who has the row but has not picked it is exactly the case
  // where their name would otherwise be unhideable.
  const hasFriends = (board.ranked ?? []).some((e) => e.friend_name) || (board.friend_available ?? []).length > 0;
  let rows: BoardRow[] = [
    ...ranked.map((e, i): BoardRow => ({ key: `e${i}`, kind: "entry", percent: e.percent, e })),
    ...matches.map((m, i): BoardRow => ({ key: `p${i}`, kind: "entry", percent: m.percent, e: m })),
    ...(board.available ?? []).map((a): BoardRow => ({ key: `a${a.offer_id}`, kind: "avail", percent: a.percent, a })),
  ].sort((x, y) => pctOf(y.percent) - pctOf(x.percent));
  let base = board.base ?? [];
  const payOf = (e: LookupEntry) => (amount > 0 ? payoutOf(e, amount) : undefined);
  if (amount > 0) {
    const listed = rows.map(entryOfRow);
    const joins = (e: LookupEntry) => baseJoins(e, listed, amount);
    rows = [
      ...rows,
      ...base.filter(joins).map((e, i): BoardRow => ({ key: `b${i}`, kind: "base", percent: e.percent, e })),
    ]
      .map((row) => ({ ...row, pay: payoutOf(entryOfRow(row), amount) }))
      .sort((x, y) => byPayout({ e: entryOfRow(x), pay: x.pay }, { e: entryOfRow(y), pay: y.pay }));
    base = base.filter((e) => !joins(e));
  }
  const blocked = board.blocked ?? [];
  const friendAvailable = withFriends ? (board.friend_available ?? []) : [];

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
  const heading = <PayHeading ranked={rows.length > 0 && !control}>{friends}{control}</PayHeading>;

  // friendAvailable belongs in this guard: it is served independently of the
  // viewer's own rows, so «your banks say nothing, a friend could pick it» is
  // precisely the state that used to render as an empty board.
  if (rows.length === 0 && base.length === 0 && blocked.length === 0 && friendAvailable.length === 0) {
    return (
      <div className="space-y-1.5">
        {sheet}
        {heading}
        <Card className="space-y-1.5 p-4 text-center">
          <p className="text-sm font-semibold text-tx2">Подходящей карты нет</p>
          <p className="text-[10.5px] font-medium text-tx4">
            Среди категорий твоих банков нет подходящей, или мы о ней пока не знаем.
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
        {rows.map((row, i) => {
          const lead = i === 0;
          const pctCls = lead ? "text-[19px]" : "text-[15px]";
          const stripe = lead
            ? { borderLeft: `3px solid ${colorOf(entryOfRow(row).bank_name) || "var(--t-acc)"}` }
            : undefined;
          if (row.kind === "avail") {
            const a = row.a;
            return (
              <div
                key={row.key}
                style={stripe}
                className="relative isolate flex w-full items-center gap-2.5 rounded-2xl border border-dashed border-dash bg-srf/50 px-3 py-2.5 text-left"
              >
                <RowTap entry={a} onClick={() => openClient(a.bank_client_id)} />
                <BankBadge name={a.bank_name} size={26} />
                <div className="min-w-0 flex-1">
                  <p className="text-[13.5px] font-bold">
                    {a.bank_name} {a.holder_label && <Chip>{a.holder_label}</Chip>}
                  </p>
                  <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                    <span className="h-1.5 w-1.5 flex-none rounded-full border-[1.5px] border-tx4" />
                    <span className="font-semibold text-tx3">можно выбрать</span>
                    {verdictNote(a) && <Chip>{verdictNote(a)}</Chip>}
                    <span className="text-tx4">{a.emoji && `${a.emoji} `}{a.raw_title}</span>
                    {a.condition && <Chip>{a.condition}</Chip>}
                    {row.pay ? <LimitChip e={a} pay={row.pay} /> : leastPurchase(a) && <Chip>{leastPurchase(a)}</Chip>}
                    <CodesChip codes={a.codes} />
                  </p>
                  <PurchaseNote e={a} pay={row.pay} />
                </div>
                <Rate e={a} pay={row.pay} unpicked className={pctCls} />
                {CHEVRON}
              </div>
            );
          }
          const e = row.e;
          const st = row.kind === "base" ? { dot: "bg-tx4", word: "на всё", tone: "text-tx3" } : stateOf(e);
          const mechanic = stackShort(e) || (e.kind === "super" ? "барабан" : e.kind === "special" ? "спец" : "");
          return (
            <div
              key={row.key}
              style={stripe}
              className={`relative isolate flex w-full items-center gap-2.5 rounded-2xl border px-3 py-2.5 text-left ${e.friend_name ? "border-acc/40 bg-srf" : e.kind === "partner" ? "border-gold/30 bg-gold/5" : "border-brd2 bg-srf"}`}
            >
              <RowTap entry={e} onClick={() => openEntry(e)} />
              <BankBadge name={e.bank_name} size={26} />
              <div className="min-w-0 flex-1">
                <p className="text-[13.5px] font-bold">
                  {e.bank_name} {e.friend_name && <Chip tone="friend">{e.friend_name}</Chip>} {e.holder_label && <Chip>{e.holder_label}</Chip>}
                </p>
                <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-medium">
                  <span className={`h-1.5 w-1.5 flex-none rounded-full ${st.dot}`} />
                  <span className={`font-bold ${st.tone}`}>{st.word}</span>
                  <span className="text-tx4">
                    {e.emoji && `${e.emoji} `}{e.raw_title}
                  </span>
                  {mechanic && <Chip tone="gold">{mechanic}</Chip>}
                  {e.needs_activation && <Chip tone="gold">требует активации</Chip>}
                  {e.condition && <Chip>{e.condition}</Chip>}
                  <LimitChip e={e} pay={row.pay} />
                  <CodesChip codes={e.codes} />
                </p>
                <PurchaseNote e={e} pay={row.pay} />
              </div>
              <Rate e={e} pay={row.pay} className={pctCls} />
              {CHEVRON}
            </div>
          );
        })}
      </div>

      <BlockedRows rows={blocked} friendRows={friendAvailable} />

      {/* Everything without an exact answer — incl. every bank whose MCC
          memberships are not ingested yet — answers with its base row. */}
      {base.length > 0 && (
        <div className="rounded-xl border border-brd bg-srf/60 px-3 py-2.5" data-sid="CB-11.f">
          <button type="button" onClick={() => setShowBase(!showBase)} className="flex w-full items-center gap-2 text-left">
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
          {showBase && (
            <div className="mt-2 space-y-2 border-t border-brd/60 pt-2">
              {base.map((e, i) => (
                <div key={i} className="flex items-center gap-2">
                  <BankBadge name={e.bank_name} size={18} />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-xs font-semibold text-tx2">
                      {e.bank_name} {e.holder_label && <Chip>{e.holder_label}</Chip>}{" "}
                      <span className="font-medium text-tx4">{e.raw_title}</span>
                    </p>
                    <PurchaseNote e={e} pay={payOf(e)} />
                  </div>
                  <span className="flex-none text-[10px]"><CodesChip codes={e.codes} /></span>
                  <Rate e={e} pay={payOf(e)} className="text-[13px]" />
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </>
  );
}

// The точка screen (12a): «О точке» first, then the leaderboard.
function PointScreen({ mcc, merchant, posID }: { mcc: string; merchant: string | null; posID: string | null }) {
  const board = useQuery({
    queryKey: ["mcc-board", mcc, posID],
    queryFn: async () =>
      unwrap(
        await api.GET("/api/v1/cashback/mcc-board", { params: { query: { code: Number(mcc), ...(posID ? { point: posID } : {}) } } }),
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
    queryKey: ["partner-match", named],
    enabled: named != null && named !== "",
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/partner-offers/match", { params: { query: { query: named! } } })),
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
      <div className="flex items-center gap-2.5">
        <BackButton fallback="/search" />
        {chain && <ChainLogo name={chain.name} url={chain.logo_url} size={36} />}
        <h1 className="min-w-0 flex-1 truncate text-xl font-extrabold tracking-tight">
          {loadingPoint ? "…" : title}
        </h1>
        {named != null && (
          <span className="flex-none rounded-lg bg-inset px-2 py-1 text-[10.5px] font-semibold text-tx3">точка продаж</span>
        )}
      </div>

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
        <Leaderboard board={by?.unknown ? {} : board.data} matches={matches} sid="CB-11.c" />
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

      <OtherWays title="Только для части покупок" cards={board.data?.limited} sid="CB-11.k" />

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
  const { openClient, openEntry, sheet } = useOpenEntry();
  const canon = (categories.data ?? []).find((c) => c.slug === slug);
  const title = canon?.title_ru ?? "Категория";

  const lookup = useQuery({
    queryKey: ["lookup", slug],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/lookup", { params: { query: { category: slug } } })),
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
      <div className="flex items-center gap-2.5">
        <BackButton fallback="/search" />
        <h1 className="min-w-0 flex-1 truncate text-xl font-extrabold tracking-tight">{title}</h1>
        <span className="flex-none rounded-lg bg-inset px-2 py-1 text-[10.5px] font-semibold text-tx3">категория</span>
      </div>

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
            {hasFriendCards ? "Эта категория есть только у друзей" : `В ${monthIn(todayISO())} этой категории нет в твоих списках`}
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

          <OtherWays title={rows.length > 0 ? "Или через…" : "Только через…"} cards={services} sid="CB-11.k" />

          <BlockedRows rows={blocked} friendRows={friendAvailable} />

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
