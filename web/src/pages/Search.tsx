import { useEffect, useRef, useState } from "react";
import { keepPreviousData, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useNavigate } from "react-router-dom";
import { api, unwrap, type Schemas } from "../api/client";
import { useCategories, useKeptState } from "../hooks";
import { BankBadge, Card, ChainLogo, Chevron, Chip, ErrMsg, MccCodesLink, Pct, SegTabs, Spinner } from "../components/ui";
import { FALLBACK_EMOJI, askedDate, categoryRows, initWithFriends, leadOf, normalizeTitle } from "../lib";
import { MonthPicker } from "../components/MonthPicker";
import { ChainRow, PointRow } from "../components/Shops";
import { useViewedMonth } from "../month";
import { recentEntries, type RecentEntry } from "../recent";

// CB-04 v2 «Поиск» (redesign 2c/2i): one field, tabs filter the entered
// query — магазины (точки продаж), категории, MCC — and every result leads
// to the «Точка продаж» screen (CB-11). Works from the very first launch:
// MCC and the merchant base are bank-independent, so rows simply render
// without percentages until banks exist.



type Tab = "all" | "shops" | "cats" | "mcc";

// Point-of-sale type filter for the «Магазины» tab. "" is «все» — the same
// merchant is often a different MCC at the till than in its app, so which
// counter you are standing at is a question the base can answer.
type PosType = "" | "offline" | "online" | "app";
const POS_TYPES: [PosType, string][] = [
  ["", "все"],
  ["offline", "офлайн"],
  ["online", "онлайн"],
  ["app", "приложение"],
];

function GroupLabel({ children }: { children: React.ReactNode }) {
  return <p className="mx-0.5 pt-1 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">{children}</p>;
}

// One page of the merchant base. Small on purpose: the list is scrolled on a
// phone, and a wrong query should cost one round trip, not fifty rows.
const MERCHANT_PAGE = 20;
const POINTS_FOLDED = 3;

// LoadMore is an explicit button, not an infinite scroll (owner 2026-08-28):
// the next batch loads when asked, so the list ends where the user stopped
// asking — the license footer and the other groups stay reachable instead
// of running away from the scroll.
function LoadMore({ onLoad, busy, remaining }: { onLoad: () => void; busy: boolean; remaining: number }) {
  return (
    <button
      type="button"
      onClick={onLoad}
      disabled={busy}
      className="w-full rounded-2xl border border-dashed border-dash py-2.5 text-center text-[12px] font-semibold text-tx3 disabled:opacity-50"
    >
      {busy ? "Загрузка…" : remaining > 0 ? `Показать ещё ${remaining}` : "Показать ещё"}
    </button>
  );
}

// A category of one bank. The percent is there only when the person's own menu
// has the category this month: green or blue when chosen, grey when not.
function BankCategoryRow({ c }: { c: Schemas["FoundCategoryDTO"] }) {
  const navigate = useNavigate();
  return (
    <button type="button" onClick={() => navigate(`/category/${c.id}`)} className="flex min-h-14 w-full items-center gap-2.5 px-3 py-2 text-left hover:bg-srf2">
      <BankBadge name={c.bank_name} size={28} />
      <span className="min-w-0 flex-1">
        <span className="line-clamp-2 text-sm leading-snug font-bold">{c.title}</span>
        <span className="block truncate text-[12px] font-medium text-tx3">{c.bank_name}</span>
      </span>
      {c.offered && <Pct percent={c.percent} currency={c.currency_kind} unpicked={!c.selected} className="text-base" />}
      <span className="text-tx4">›</span>
    </button>
  );
}

function BankCategoryList({ rows }: { rows: Schemas["FoundCategoryDTO"][] }) {
  return (
    <div className="divide-y divide-brd2 overflow-hidden rounded-2xl border border-brd bg-srf">
      {rows.map((c) => (
        <BankCategoryRow key={c.id} c={c} />
      ))}
    </div>
  );
}

export default function Search() {
  const navigate = useNavigate();
  // Read, not owned: the toggle lives on the boards; Поиск only has to honour it.
  const withFriends = initWithFriends();
  const [debouncedQ, setDebouncedQ] = useKeptState<string>("q", "");
  const [q, setQ] = useState(debouncedQ);
  // Back on a search already made, the results are what to look at: focus
  // would open the keyboard over them and scroll to the top.
  const [returned] = useState(debouncedQ !== "");
  const [tab, setTab] = useKeptState<Tab>("tab", "all");
  const categories = useCategories();
  // The month picked on the feed (CB-01) holds here too.
  const [month, setMonth] = useViewedMonth();
  const date = askedDate(month);
  // The feed's data (the current month is cached by the shell prefetch) — the
  // source of «какой процент у этой категории» without extra requests.
  const overview = useQuery({
    queryKey: date ? ["overview", date] : ["overview"],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/overview", { params: { query: { date } } })),
    staleTime: 60_000,
  });

  useEffect(() => {
    const t = setTimeout(() => setDebouncedQ(q.trim()), 400);
    return () => clearTimeout(t);
  }, [q, setDebouncedQ]);

  const field = useRef<HTMLInputElement>(null);
  const clear = () => {
    setQ("");
    setDebouncedQ("");
    field.current?.focus();
  };

  const isCode = /^\d{3,4}$/.test(debouncedQ);
  const active = debouncedQ.length >= 2;
  // Point-of-sale type filter, shown only on the «Магазины» tab. Kept
  // on the history entry on purpose, not in localStorage: a filter the user
  // cannot see (they are on another tab) is worse than one that resets.
  const [posType, setPosType] = useKeptState<PosType>("type", "");

  const codes = useQuery({
    queryKey: ["mcc-search", debouncedQ],
    enabled: active && (tab === "all" || tab === "mcc"),
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/codes", { params: { query: { query: debouncedQ } } })) ?? [],
  });
  // Paged, because the base is 60k rows and a plain word matches hundreds:
  // «яндекс» alone has 500+ points of sale, so a fixed 20-row answer hid rows
  // the user knew existed (report 2026-08-24). The list loads the next page
  // as it is scrolled; `total` is what makes «есть ещё» knowable at all.
  const merchants = useInfiniteQuery({
    queryKey: ["mcc-shops", debouncedQ, posType],
    enabled: active && !isCode && (tab === "all" || tab === "shops"),
    initialPageParam: 0,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await api.GET("/api/v1/mcc/shops", {
          params: { query: { query: debouncedQ, ...(posType ? { type: posType } : {}), limit: MERCHANT_PAGE, offset: pageParam } },
        }),
      ),
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, p) => n + (p?.items?.length ?? 0), 0);
      return loaded < (last?.total ?? 0) ? loaded : undefined;
    },
  });
  const merchantRows = (merchants.data?.pages ?? []).flatMap((p) => p?.items ?? []);
  const merchantTotal = merchants.data?.pages[0]?.total ?? 0;
  const chains = merchantRows.flatMap((r) => r.chain ?? []);
  const points = merchantRows.flatMap((r) => r.point ?? []);
  // Under a chain the rest is mostly gift cards and odd spellings, so on «Всё»
  // only the first few show until asked for.
  const [allPointsFor, setAllPointsFor] = useKeptState<string>("unfolded", "");
  const foldPoints = tab === "all" && chains.length > 0 && points.length > POINTS_FOLDED && allPointsFor !== debouncedQ;
  const shownPoints = foldPoints ? points.slice(0, POINTS_FOLDED) : points;

  // The card to pay with in each of them. Asked apart from the search, so the
  // shops do not wait for the ranking.
  const chainIDs = chains.map((c) => c.id);
  const pointCodes = [...new Set(points.map((p) => p.mcc))].sort();
  const cards = useQuery({
    queryKey: ["shop-cards", chainIDs, pointCodes, withFriends, date],
    enabled: merchantRows.length > 0,
    placeholderData: keepPreviousData,
    queryFn: async () =>
      unwrap(
        await api.GET("/api/v1/cashback/shop-cards", {
          params: { query: { chain: chainIDs, code: pointCodes.map(Number), friends: withFriends, date } },
        }),
      ),
  });
  const chainCards = new Map((cards.data?.chains ?? []).map((x) => [x.chain, x.cards]));
  const codeCards = new Map((cards.data?.codes ?? []).map((x) => [x.code, x.card]));

  // The banks' own categories, matched on the server: it knows the other
  // spellings and which general category stands behind a bank's title.
  const bankCats = useQuery({
    queryKey: ["bank-category-search", debouncedQ, date],
    enabled: active && (tab === "all" || tab === "cats"),
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/bank-categories", { params: { query: { query: debouncedQ, date } } })),
  });
  const foundCats = bankCats.data?.categories ?? [];
  const myCats = foundCats.filter((c) => c.mine);
  const otherCats = foundCats.filter((c) => !c.mine);
  const [othersFor, setOthersFor] = useKeptState<string>("others", "");

  // Categories filter client-side over the canonical list; the card line
  // comes from the cached feed, in the order of the screen the row opens.
  // Words, not one string: «рестораны кафе» has to find what «кафе и
  // рестораны» finds. This is the rule the точки search already follows —
  // each word is its own required pattern, order irrelevant — and the
  // categories tab was the one place still matching the query whole.
  const nqWords = normalizeTitle(debouncedQ).split(" ").filter(Boolean);
  const catGroups = new Map<string, Schemas["OverviewCategoryDTO"]>(
    (overview.data?.categories ?? []).map((g) => [g.slug, g]),
  );
  // The card the category screen will open with. A friend's card nobody has
  // chosen stands in only where there is no other.
  const leadFor = (slug: string) => {
    const g = catGroups.get(slug);
    const paying = [
      g?.best,
      withFriends ? g?.friend_best : null,
      ...(overview.data?.partners ?? []).filter((p) => p.category_slug === slug && (date || p.status === "active")),
    ].filter((e) => e != null);
    const lead = leadOf(categoryRows(paying, g?.pickable ?? []));
    if (lead) return { entry: lead.e, canPick: lead.pick != null, unpicked: lead.pick != null };
    return withFriends && g?.friend_available ? { entry: g.friend_available, canPick: false, unpicked: true } : null;
  };
  const matchedCats = active
    ? (categories.data ?? []).filter((c) => {
        const title = normalizeTitle(c.title_ru);
        return nqWords.every((w) => title.includes(w)) || (bankCats.data?.canonical_slugs ?? []).includes(c.slug);
      })
    : [];

  const recent = recentEntries();
  const showShops = tab === "all" || tab === "shops";
  const showCats = tab === "all" || tab === "cats";
  const showMcc = tab === "all" || tab === "mcc";
  // Which queries the active tab actually shows. This matters because a
  // DISABLED query in TanStack v5 reports status 'pending' forever — nothing
  // will ever fetch it — so keying the spinner on isPending left «Загрузка…»
  // up permanently wherever a query was switched off: on «Категории» (both
  // off), on «MCC» (merchants off), and on «Всё» whenever the query looked
  // like a code (report 2026-08-28). It only looked intermittent because a
  // previous search on «Всё» leaves cached data under the same key, which
  // flips the query to 'success' and hides the bug.
  const codesActive = active && showMcc;
  const merchantsActive = active && showShops && !isCode;
  const bankCatsActive = active && showCats;
  // isFetching is «a request is in flight», which is what a spinner claims.
  const busy =
    (codesActive && codes.isFetching) || (merchantsActive && merchants.isFetching) || (bankCatsActive && bankCats.isFetching);
  // Paused = the request cannot even start (offline, or the server is not
  // answering — queries run networkMode 'offlineFirst'). Spinning forever is
  // the one thing that must not happen there: the search has not started and
  // never will until the connection is back.
  const stalled =
    (codesActive && codes.fetchStatus === "paused") ||
    (merchantsActive && merchants.fetchStatus === "paused") ||
    (bankCatsActive && bankCats.fetchStatus === "paused");
  const filteredOut = tab === "shops" && posType !== "" && merchantRows.length === 0 && !busy && !stalled;
  // The empty state answers the tab the user is standing on. Adding a точка
  // продаж is an answer to «магазин не нашёлся» and to nothing else — on
  // «Категории» and «MCC» it is a non sequitur (report 2026-08-28), and on
  // the MCC tab the old «введи MCC-код с чека» was circular advice. Both of
  // those tabs are reference lists — the banks' categories and a published
  // dictionary — so the only honest offer there is to widen the search.
  const emptyOnList = tab === "cats" || tab === "mcc";
  const emptyText =
    tab === "cats"
      ? "Такой категории нет ни у одного банка. Поищи по названию магазина или по MCC."
      : tab === "mcc"
        ? "Такого кода нет в справочнике MCC — проверь цифры в чеке или поищи по названию."
        : "Ничего не найдено — попробуй иначе или введи MCC-код с чека.";
  const nothingFound =
    active &&
    !busy &&
    !stalled &&
    (!showShops || merchantRows.length === 0) &&
    (!showCats || (matchedCats.length === 0 && foundCats.length === 0 && !bankCats.isError)) &&
    (!showMcc || (codes.data ?? []).length === 0);

  const addPoint = (
    <button
      type="button"
      onClick={() => navigate(`/pos/new?query=${encodeURIComponent(q.trim())}`)}
      className="w-full rounded-2xl border border-dashed border-dash py-2.5 text-sm font-semibold text-tx3"
    >
      + Добавить точку вручную
    </button>
  );
  // A list of other places does not mean the right one is in it. A type
  // filter hides rows, so with one on the missing точка may just be filtered.
  const offerAddPoint =
    active &&
    showShops &&
    !isCode &&
    posType === "" &&
    merchants.isSuccess &&
    !codes.isLoading &&
    !bankCats.isLoading &&
    (merchantRows.length > 0 ||
      (tab === "all" && (matchedCats.length > 0 || foundCats.length > 0 || (codes.data ?? []).length > 0)));

  return (
    <>
      <div className="flex items-center gap-2.5">
        <div className="flex h-11 min-w-0 flex-1 items-center gap-2.5 rounded-2xl border border-acc bg-srf2 px-3.5" data-sid="CB-04.c">
          <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="var(--t-tx4)" strokeWidth="2.4" strokeLinecap="round" className="flex-none">
            <circle cx="10.5" cy="10.5" r="7" />
            <path d="M16 16l5 5" />
          </svg>
          <input
            ref={field}
            autoFocus={!returned}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="Магазин, категория или MCC"
            inputMode="search"
            className="min-w-0 flex-1 bg-transparent text-sm font-medium outline-none placeholder:text-tx4"
          />
          {q !== "" && (
            <button
              type="button"
              aria-label="Очистить"
              // The field keeps the focus, so the keyboard does not close.
              onMouseDown={(e) => e.preventDefault()}
              onClick={clear}
              className="-mr-3.5 flex w-11 flex-none items-center justify-center self-stretch text-tx3"
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round">
                <path d="M4 4l16 16M20 4L4 20" />
              </svg>
            </button>
          )}
        </div>
        <button type="button" className="flex-none text-[13px] font-semibold text-accl" onClick={() => navigate("/")}>
          Отмена
        </button>
      </div>

      {/* The tabs filter results — with nothing typed there is nothing to
          filter, so they appear with the first character. */}
      {q.trim() !== "" && (
        <SegTabs
          sid="CB-04.a"
          value={tab}
          onChange={setTab}
          options={[
            { value: "all", label: "Всё" },
            { value: "shops", label: "Магазины" },
            { value: "cats", label: "Категории" },
            { value: "mcc", label: "MCC" },
          ]}
        />
      )}

      {!active && (
        <>
          {recent.length > 0 && (
            <>
              <GroupLabel>Недавнее</GroupLabel>
              <div className="space-y-1.5">
                {recent.map((r: RecentEntry) => (
                  <button
                    key={r.to}
                    type="button"
                    onClick={() => navigate(r.to)}
                    className="flex w-full items-center gap-2.5 rounded-2xl border border-brd bg-srf px-3 py-2.5 text-left"
                  >
                    {r.chain && <ChainLogo name={r.chain.name} url={r.chain.logo_url} size={36} />}
                    {r.bank && <BankBadge name={r.bank} size={36} />}
                    {/* As wide as a logo, so that the names line up. */}
                    {r.emoji && <span className="flex h-9 w-9 flex-none items-center justify-center text-[22px] leading-none">{r.emoji}</span>}
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-bold">{r.label}</span>
                      {r.sub && <span className="block truncate text-[11px] font-semibold text-tx4">{r.sub}</span>}
                    </span>
                    <span className="text-tx4">›</span>
                  </button>
                ))}
              </div>
            </>
          )}
          <GroupLabel>Рядом</GroupLabel>
          <div className="flex flex-col items-center gap-2.5 rounded-2xl border border-dashed border-dash bg-srf/50 px-4 py-4 text-center" data-sid="CB-04.b">
            <span className="flex h-10 w-10 items-center justify-center rounded-full bg-inset">
              <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="var(--t-tx3)" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                <path d="M12 21s-6.8-5.4-6.8-11a6.8 6.8 0 0 1 13.6 0c0 5.6-6.8 11-6.8 11Z" />
                <circle cx="12" cy="10" r="2.4" />
              </svg>
            </span>
            <p className="text-[12.5px] leading-snug font-medium text-tx3">
              База точек уже в приложении, но пока без координат — «Рядом» появится, когда они будут.
            </p>
            <p className="text-[10.5px] font-medium text-tx4">Пока быстрее всего — ввести название или вставить ссылку на магазин.</p>
          </div>
        </>
      )}

      {/* The current month goes without saying. */}
      {active && date && (
        <div className="flex items-center gap-2" data-sid="CB-04.p">
          <p className="text-[12.5px] font-semibold text-tx3">Карты на</p>
          <MonthPicker value={month} onChange={setMonth} compact />
        </div>
      )}

      {active && (
        <div className="space-y-1.5">
          {/* Filters belong to the dedicated tab: on «Всё» the shops are one
              group among several, and a filter there would silently narrow a
              list the user is not looking at. */}
          {tab === "shops" && !isCode && active && (
            <div data-sid="CB-04.i" className="flex gap-1.5 overflow-x-auto pb-0.5">
              {POS_TYPES.map(([value, label]) => (
                <button
                  key={value || "all"}
                  type="button"
                  onClick={() => setPosType(value)}
                  className={`flex-none rounded-full border px-2.5 py-1 text-[11px] font-semibold transition ${
                    posType === value ? "border-acc bg-acc/15 text-accl" : "border-brd bg-srf text-tx3"
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
          )}

          {showShops && !isCode && chains.length > 0 && (
            <div data-sid="CB-04.m" className="space-y-2">
              <GroupLabel>Сети</GroupLabel>
              {chains.map((c) => (
                <ChainRow key={c.id} c={c} cards={chainCards.get(c.id)} loading={cards.isFetching} />
              ))}
            </div>
          )}

          {showShops && !isCode && points.length > 0 && (
            <div data-sid="CB-04.g" className={`space-y-1.5 ${chains.length > 0 ? "pt-2.5" : ""}`}>
              <GroupLabel>{chains.length > 0 ? "Остальные точки" : "Магазины"}</GroupLabel>
              <div className="divide-y divide-brd overflow-hidden rounded-2xl border border-brd bg-srf">
                {shownPoints.map((p) => (
                  <PointRow key={p.id} m={p} card={codeCards.get(p.mcc)} />
                ))}
              </div>
              {/* Asked for, never crossed into: the next page loads on a tap,
                  so the list ends where the matches end rather than growing
                  under the finger. */}
              {foldPoints ? (
                <LoadMore onLoad={() => setAllPointsFor(debouncedQ)} busy={false} remaining={merchantTotal - chains.length - POINTS_FOLDED} />
              ) : (
                merchants.hasNextPage && (
                  <LoadMore onLoad={merchants.fetchNextPage} busy={merchants.isFetchingNextPage} remaining={merchantTotal - merchantRows.length} />
                )
              )}
            </div>
          )}

          {showCats && matchedCats.length > 0 && (
            <div className="space-y-1.5">
              <GroupLabel>{tab === "cats" ? "Чем платить" : "Категории"}</GroupLabel>
              {matchedCats.map((c) => {
                const lead = leadFor(c.slug);
                const winner = lead?.entry;
                return (
                  <button
                    key={c.id}
                    type="button"
                    onClick={() => navigate(`/pos?cat=${c.slug}`)}
                    className={`flex w-full items-center gap-2.5 rounded-2xl border px-3 py-2.5 text-left hover:bg-srf2 ${
                      lead?.canPick ? "border-dashed border-dash bg-srf/50" : "border-brd bg-srf"
                    }`}
                  >
                    <span className="w-[21px] flex-none text-center text-base leading-none">{c.emoji || FALLBACK_EMOJI}</span>
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-bold">{c.title_ru}</span>
                      {winner && (
                        <span className="mt-0.5 flex items-center gap-1.5 text-[11.5px] font-semibold text-tx4">
                          <BankBadge name={winner.bank_name} size={16} />
                          {winner.bank_name}
                          {winner.friend_name && <Chip tone="friend">{winner.friend_name}</Chip>}
                          {lead?.canPick && <span className="font-medium text-tx3">можно выбрать</span>}
                          {"stacked_super" in winner && winner.stacked_super != null && (
                            <span className="rounded-[5px] bg-gold/15 px-1.5 py-px text-[9.5px] font-bold text-gold">
                              {winner.stacked_regular} + {winner.stacked_super} барабан
                            </span>
                          )}
                        </span>
                      )}
                    </span>
                    {winner && <Pct percent={winner.percent} currency={winner.currency_kind} unpicked={lead?.unpicked} className="text-base" />}
                  </button>
                );
              })}
            </div>
          )}

          {/* «Всё» keeps one short row per category; the banks' own lists
              are on the tab. A title no general category covers has no such
              row, so there the way to the tab stands in for it. */}
          {tab === "all" && matchedCats.length === 0 && foundCats.length > 0 && (
            <button
              type="button"
              data-sid="CB-04.o"
              onClick={() => setTab("cats")}
              className="flex min-h-11 w-full items-center rounded-2xl border border-brd bg-srf px-3 text-left text-[13px] font-bold text-accl"
            >
              <span className="flex-1">Категории банков</span>
              <span className="mr-2.5 font-semibold text-tx3">{foundCats.length}</span>
              <span className="font-normal text-tx4">›</span>
            </button>
          )}

          {tab === "cats" && foundCats.length > 0 && (
            <div data-sid="CB-04.n" className="space-y-1.5 pt-1">
              {myCats.length > 0 && (
                <>
                  <GroupLabel>В твоих банках</GroupLabel>
                  <BankCategoryList rows={myCats} />
                </>
              )}
              {otherCats.length > 0 &&
                (othersFor === debouncedQ || myCats.length === 0 ? (
                  <>
                    <GroupLabel>{myCats.length > 0 ? "В других банках" : "В банках"}</GroupLabel>
                    <BankCategoryList rows={otherCats} />
                  </>
                ) : (
                  <button
                    type="button"
                    onClick={() => setOthersFor(debouncedQ)}
                    className="flex min-h-12 w-full items-center gap-2 rounded-2xl border border-brd bg-srf px-3.5 text-left text-[13.5px] font-bold text-accl"
                  >
                    <span className="flex-1">Показать другие банки</span>
                    <Chevron />
                  </button>
                ))}
            </div>
          )}

          {showMcc && (codes.data ?? []).length > 0 && (
            <div className="space-y-1.5">
              <GroupLabel>MCC</GroupLabel>
              {(codes.data ?? []).map((s) => (
                <button
                  key={s.code}
                  type="button"
                  onClick={() => navigate(`/mcc/${s.code}`)}
                  className="flex w-full items-center gap-2.5 rounded-2xl border border-brd bg-srf px-3 py-2.5 text-left hover:bg-srf2"
                >
                  <span className="flex-none font-mono text-[13px] font-extrabold text-accl">{s.code}</span>
                  <span className="min-w-0 flex-1 truncate text-[13px] font-bold">{s.name}</span>
                  <span className="text-tx4">›</span>
                </button>
              ))}
            </div>
          )}

          {offerAddPoint && <div className="pt-2.5">{addPoint}</div>}

          {busy && <Spinner />}
          {stalled && (
            <Card className="p-4 text-center" data-sid="CB-04.k">
              <p className="text-sm font-medium text-tx3">Нет связи с сервером — поиск недоступен.</p>
            </Card>
          )}
          {codes.isError && <ErrMsg error={codes.error} />}
          {merchants.isError && <ErrMsg error={merchants.error} />}
          {bankCats.isError && <ErrMsg error={bankCats.error} />}
          {/* The zero-results tail leads to manual creation (5e) — the
              каталог grows where it failed to answer. */}
          {/* An empty list because of the filter is not an empty base: offering
              «добавить точку» there would push the user to create a duplicate
              of a row that exists under another type. */}
          {filteredOut && (
            <Card className="space-y-2.5 p-4 text-center" data-sid="CB-04.j">
              <p className="text-sm font-medium text-tx3">
                Ничего не найдено с этим фильтром — точка может быть другого типа.
              </p>
              <button
                type="button"
                onClick={() => setPosType("")}
                className="w-full rounded-2xl border border-dashed border-dash py-2.5 text-sm font-semibold text-tx3"
              >
                Показать все типы
              </button>
            </Card>
          )}

          {nothingFound && !filteredOut && (
            <Card className="space-y-2.5 p-4 text-center" data-sid="CB-04.e">
              <p className="text-sm font-medium text-tx3">{emptyText}</p>
              {emptyOnList ? (
                <button
                  type="button"
                  onClick={() => setTab("all")}
                  className="w-full rounded-2xl border border-dashed border-dash py-2.5 text-sm font-semibold text-tx3"
                >
                  Искать везде
                </button>
              ) : (
                addPoint
              )}
            </Card>
          )}
        </div>
      )}

      {/* mcc-codes.ru permits copying with attribution at the point of use
          (2026-07-29) — this line is the license, keep it. Since the base is
          mixed (00027), the credit is scoped: rows people wrote carry their
          own mark, so what's left unmarked is exactly the scrape. */}
      <p className="mx-1 text-[10.5px] leading-snug font-medium text-tx4">
        Справочник MCC и база точек — данные <MccCodesLink className="font-semibold text-tx3" />, кроме точек с
        пометкой «от пользователей» или «Sharespences»; код можно узнать из чека или выписки.
      </p>
    </>
  );
}
