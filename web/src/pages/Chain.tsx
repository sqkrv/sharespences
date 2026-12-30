import { useEffect, useState, type ReactNode } from "react";
import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "react-router-dom";
import { api, unwrap, type Schemas } from "../api/client";
import { Ask, ConfirmBtns, LinkBtn, MarkedCodeRow, People, ReportSheet, SavedLine, SoftBtn, SystemPick, WhereSheet, type PaidWith } from "../components/CodeMarks";
import { Card, ChainLogo, Chip, ErrMsg, MccCodesLink, Spinner } from "../components/ui";
import { CHAIN_CONFIDENCE, chainCodeCondition, askedDate, chainPlaceRu, initWithFriends, monthYear, plural } from "../lib";
import { useKeptState } from "../hooks";
import { CodeCondition } from "../components/PaymentSystemLogo";
import { MonthHeader } from "../components/MonthHeader";
import { PointRow } from "../components/Shops";
import { useViewedMonth } from "../month";
import { pushRecent } from "../recent";
import { Leaderboard, PartialCards, PayHeading, type CodeRecords } from "./Pos";

// CB-15 «Сеть» — where a chain's search row leads. Same order as CB-11: what
// to pay with first, then the codes, then what is known about the shop. A
// chain charges under several codes, so the board is asked by chain: the
// server judges each client by the codes its own cards get, and a row that
// holds for some codes only says for which.

type Place = "offline" | "online" | "app" | "pickup";
type ChainCode = Schemas["ChainCodeDTO"];

const PAGE = 10;

type Report = Schemas["ChainReportDTO"];

const reportsQuery = (id: number) => ({
  queryKey: ["chain-reports", id],
  queryFn: async () => unwrap(await api.GET("/api/v1/mcc/chains/{id}/reports", { params: { path: { id } } })),
});

// A report of a code the chain has already is one more record of it; the rest
// are rows of their own.
function reportedRow(codes: ChainCode[], r: Report): ChainCode | undefined {
  const same = codes.filter((c) => c.mcc === r.mcc && !c.payment_method);
  return same.find((c) => c.place === r.place) ?? same.find((c) => !c.place) ?? same[0];
}

const recordsOf = (c: ChainCode, codes: ChainCode[], reports: Report[]) =>
  c.recent_count + reports.reduce((n, r) => n + (reportedRow(codes, r) === c ? r.people : 0), 0);

// What the cards say of a code is the number its row below shows. A code listed
// once per payment system counts as the fuller of its rows.
function codeRecords(codes: ChainCode[], reports: Report[], place?: Place): CodeRecords {
  const out: CodeRecords = new Map();
  for (const c of codes) {
    if (!c.shown_first || c.payment_method || (place && c.place && c.place !== place)) continue;
    out.set(c.mcc, Math.max(out.get(c.mcc) ?? 0, recordsOf(c, codes, reports)));
  }
  return out;
}

// One code, in the shape of a card on the board above: the codes to expect
// carry the stripe, the ones merely met do not.
function CodeRow({ c, records }: { c: ChainCode; records: number }) {
  const navigate = useNavigate();
  const condition = chainCodeCondition(c);
  const main = c.shown_first;
  return (
    <button
      type="button"
      onClick={() => navigate(`/mcc/${c.mcc}`)}
      style={main ? { borderLeft: "3px solid var(--t-acc)" } : undefined}
      className={`flex w-full items-center gap-2.5 rounded-2xl border border-brd2 bg-srf py-2.5 pr-3 text-left ${main ? "pl-3" : "pl-3.5"}`}
    >
      <span
        className={`flex h-[26px] w-[46px] flex-none items-center justify-center rounded-[9px] font-mono text-[13px] font-extrabold ${main ? "bg-acc/15 text-accl" : "bg-inset text-tx3"}`}
      >
        {c.mcc}
      </span>
      <span className="min-w-0 flex-1">
        <span className={`block text-[13px] leading-snug font-bold ${main ? "" : "text-tx3"}`}>{c.name}</span>
        <span className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[10.5px] font-bold">
          <span className={`h-1.5 w-1.5 flex-none rounded-full ${main ? "bg-acc" : "border-[1.5px] border-tx4"}`} />
          <span className={main ? "text-accl" : "text-tx4"}>{main ? "основной" : "также встречается"}</span>
          {condition && (
            <Chip>
              <CodeCondition c={c} />
            </Chip>
          )}
          {records > 0 && (
            <Chip>
              {records} {plural(records, "запись", "записи", "записей")}
            </Chip>
          )}
        </span>
      </span>
      <span className="text-tx4">›</span>
    </button>
  );
}

// The switch sits in the list's own heading: it changes the cards below it and
// nothing else on the screen.
function PlaceSwitch({ places, place, onPick }: { places: Place[]; place: Place; onPick: (p: Place) => void }) {
  return (
    <div className="flex rounded-[10px] border border-brd2 bg-srf2 p-0.5" data-sid="CB-15.b">
      {places.map((p) => (
        <button
          key={p}
          type="button"
          aria-pressed={p === place}
          onClick={() => onPick(p)}
          className={`rounded-lg px-2.5 py-1.5 text-[11.5px] transition ${p === place ? "bg-acc/20 font-bold text-accl" : "font-semibold text-tx3"}`}
        >
          {chainPlaceRu(p)}
        </button>
      ))}
    </div>
  );
}

type MarkPlace = "offline" | "online"; // the two an answer can name

function ChainCodes({ id, shop, codes }: { id: number; shop: string; codes: ChainCode[] }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [where, setWhere] = useState(false);
  // «Код верный» needs one code to speak of, so a chain with several does not
  // offer it.
  const only = codes.length > 0 && codes.every((c) => c.mcc === codes[0].mcc && !c.payment_method) ? codes[0].mcc : undefined;
  const [asking, setAsking] = useState<"place" | MarkPlace | null>(null); // a place: it is known, the payment system is asked
  const [changing, setChanging] = useState(false);
  const key = reportsQuery(id).queryKey;
  const reports = useQuery(reportsQuery(id));
  const send = useMutation({
    mutationFn: async (body: { mcc: string; paid_with: PaidWith; place: MarkPlace }) =>
      unwrap(await api.POST("/api/v1/mcc/chains/{id}/reports", { params: { path: { id } }, body })),
    onSuccess: (data) => {
      qc.setQueryData(key, data);
      setOpen(false);
      setAsking(null);
    },
  });
  const change = useMutation({
    mutationFn: async ({ mark, paidWith }: { mark: string; paidWith: PaidWith }) =>
      unwrap(await api.PATCH("/api/v1/mcc/marks/{id}", { params: { path: { id: mark } }, body: { paid_with: paidWith } })),
    onSuccess: async () => {
      setChanging(false);
      await qc.invalidateQueries({ queryKey: key });
    },
  });
  const undo = useMutation({
    mutationFn: async (mark: string) => unwrap(await api.DELETE("/api/v1/mcc/marks/{id}", { params: { path: { id: mark } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: key }),
  });
  const cardReports = reports.data?.reports ?? [];
  const busy = send.isPending || change.isPending || undo.isPending;
  const mark = reports.data?.mark;
  const paidWith = reports.data?.paid_with;
  const confirm = (place: MarkPlace) => (paidWith ? send.mutate({ mcc: only!, paid_with: paidWith, place }) : setAsking(place));

  let actions: ReactNode;
  if (mark && changing) actions = <SystemPick busy={busy} onPick={(s) => change.mutate({ mark: mark.id, paidWith: s })} onBack={() => setChanging(false)} />;
  else if (mark) actions = <SavedLine mark={mark} sent={mark.mcc !== only} busy={busy} onChange={() => setChanging(true)} onUndo={() => undo.mutate(mark.id)} />;
  else if (asking === "place")
    actions = (
      <>
        <Ask>Где была покупка</Ask>
        <div className="flex gap-2">
          <SoftBtn disabled={busy} onClick={() => confirm("offline")}>В магазине</SoftBtn>
          <SoftBtn disabled={busy} onClick={() => confirm("online")}>Онлайн</SoftBtn>
        </div>
        <LinkBtn onClick={() => setAsking(null)}>Назад</LinkBtn>
      </>
    );
  else if (asking) actions = <SystemPick busy={busy} onPick={(s) => send.mutate({ mcc: only!, paid_with: s, place: asking })} onBack={() => setAsking(null)} />;
  else
    actions = (
      <>
        {only ? (
          <ConfirmBtns paidWith={paidWith} busy={busy} onConfirm={() => setAsking("place")} onOther={() => setOpen(true)} />
        ) : (
          <div className="flex">
            <SoftBtn disabled={busy} onClick={() => setOpen(true)}>Сообщить код</SoftBtn>
          </div>
        )}
        <LinkBtn onClick={() => setWhere(true)}>Где посмотреть код?</LinkBtn>
      </>
    );
  return (
    <div className="space-y-1.5" data-sid="CB-15.e">
      <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">Коды MCC</p>
      {codes.map((c, i) => (
        <CodeRow key={i} c={c} records={recordsOf(c, codes, cardReports)} />
      ))}
      {cardReports.filter((r) => !reportedRow(codes, r)).map((r) => (
        <MarkedCodeRow
          key={`${r.mcc}-${r.place}`}
          mcc={r.mcc}
          name={r.name}
          word={r.mine && r.people === 1 ? "твой код" : "возможно"}
          main={false}
          paidWith={r.paid_with}
          facts={[chainPlaceRu(r.place), <People key="n" n={r.people} />]}
        />
      ))}
      {reports.data && actions}
      <ErrMsg error={(!open && send.error) || change.error || undo.error || reports.error} />
      {open && (
        <ReportSheet
          chain
          shop={shop}
          known={codes.map((c) => c.mcc)}
          paidWith={paidWith}
          countsFrom={reports.data?.counts_from}
          busy={busy}
          error={send.error}
          onSend={(mcc, paid_with, place) => send.mutate({ mcc, paid_with, place })}
          onWhere={() => setWhere(true)}
          onClose={() => setOpen(false)}
        />
      )}
      {where && <WhereSheet onClose={() => setWhere(false)} />}
    </div>
  );
}

function AboutChain({ chain }: { chain: Schemas["ChainDTO"] }) {
  const confidence = chain.confidence && CHAIN_CONFIDENCE[chain.confidence];
  const rows: [string, ReactNode][] = [];
  if (chain.website) {
    rows.push([
      "сайт",
      <a key="site" href={`https://${chain.website}`} target="_blank" rel="noreferrer" className="text-accl underline decoration-accl/40">
        {chain.website}
      </a>,
    ]);
  }
  rows.push(["записей", chain.recent_count > 0 ? `${chain.recent_count} за два года` : "нет за два года"]);
  // Only where the records are scarce does their age say anything.
  if (chain.confidence === "few" && chain.last_seen) rows.push(["последняя", monthYear(chain.last_seen)]);
  rows.push(["данные", <MccCodesLink key="source" />]);
  return (
    <Card className="space-y-1.5 p-3.5" data-sid="CB-15.a">
      <p className="text-[10px] font-extrabold tracking-[.14em] text-tx3 uppercase">О сети</p>
      <dl className="space-y-1.5">
        {rows.map(([label, value]) => (
          <div key={label} className="flex items-baseline gap-2">
            <dt className="w-[78px] flex-none text-[10px] font-medium tracking-[.06em] text-tx4 uppercase">{label}</dt>
            <dd className="min-w-0 flex-1 text-[12px] font-semibold text-tx2">{value}</dd>
          </div>
        ))}
      </dl>
      {confidence && (
        <p className="pt-1 text-[11px] font-medium text-tx4">
          {confidence.label}: {confidence.why}.
        </p>
      )}
    </Card>
  );
}

function ChainPoints({ chain, withFriends, date }: { chain: Schemas["ChainDTO"]; withFriends: boolean; date?: string }) {
  const [query, setQuery] = useKeptState<string>("q", "");
  const [q, setQ] = useState(query);
  useEffect(() => {
    const t = setTimeout(() => setQuery(q.trim()), 400);
    return () => clearTimeout(t);
  }, [q, setQuery]);
  const points = useInfiniteQuery({
    queryKey: ["chain-points", chain.id, query],
    initialPageParam: 0,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await api.GET("/api/v1/mcc/chains/{id}/points", {
          params: { path: { id: chain.id }, query: { query, limit: PAGE, offset: pageParam } },
        }),
      ),
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((n, p) => n + (p?.items?.length ?? 0), 0);
      return loaded < (last?.total ?? 0) ? loaded : undefined;
    },
  });
  const rows = (points.data?.pages ?? []).flatMap((p) => p?.items ?? []);
  const total = points.data?.pages[0]?.total ?? 0;
  const codes = [...new Set(rows.map((m) => m.mcc))].sort();
  const cards = useQuery({
    queryKey: ["shop-cards", [], codes, withFriends, chain.id, date],
    enabled: codes.length > 0,
    placeholderData: keepPreviousData,
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/shop-cards", { params: { query: { code: codes.map(Number), in_chain: chain.id, friends: withFriends, date } } })),
  });
  const cardOf = new Map((cards.data?.codes ?? []).map((x) => [x.code, x.card]));
  return (
    <div className="space-y-1.5" data-sid="CB-15.c">
      <p className="mx-0.5 flex items-center gap-1.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">
        Точки сети
        <span className="rounded-full bg-inset px-1.5 py-px text-[10px] tracking-normal text-tx2">{chain.points}</span>
      </p>
      <p className="mx-0.5 text-[11px] font-medium text-tx4">У отдельного магазина код может быть своим — найди его по адресу.</p>
      <input
        value={q}
        onChange={(e) => setQ(e.target.value)}
        placeholder="Город или улица"
        aria-label="Адрес точки"
        className="h-10 w-full rounded-2xl border border-brd2 bg-srf2 px-3.5 text-[13px] font-medium outline-none placeholder:text-tx4"
      />
      {rows.length > 0 && (
        <div className="divide-y divide-brd overflow-hidden rounded-2xl border border-brd bg-srf">
          {rows.map((m) => (
            <PointRow key={m.id} m={m} card={cardOf.get(m.mcc)} inChain />
          ))}
        </div>
      )}
      {points.isPending && <Spinner />}
      {points.isError && <ErrMsg error={points.error} />}
      {points.data && rows.length === 0 && <p className="py-2 text-center text-[12px] font-medium text-tx4">По этому адресу точек нет.</p>}
      {points.hasNextPage && (
        <button
          type="button"
          onClick={() => points.fetchNextPage()}
          disabled={points.isFetchingNextPage}
          className="w-full rounded-2xl border border-dashed border-dash py-2.5 text-center text-[12px] font-semibold text-tx3 disabled:opacity-50"
        >
          {points.isFetchingNextPage ? "Загрузка…" : `Показать ещё ${total - rows.length}`}
        </button>
      )}
    </div>
  );
}

export default function Chain() {
  const id = Number(useParams().id);
  const [picked, setPicked] = useKeptState<Place | "">("place", "");
  const chain = useQuery({
    queryKey: ["chain", id],
    retry: false,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/chains/{id}", { params: { path: { id } } })),
  });
  const [withFriends, setWithFriends] = useState(initWithFriends);
  const [month, setMonth] = useViewedMonth();
  const date = askedDate(month);
  const places = (chain.data?.places ?? []) as Place[];
  const place = picked || places[0];
  const placeSwitch = places.length > 0 && <PlaceSwitch places={places} place={place} onPick={setPicked} />;
  const board = useQuery({
    queryKey: ["chain-board", id, place, date],
    enabled: chain.data != null,
    // The other place's or month's cards stay, dimmed, until the new ones
    // arrive, so the blocks below do not jump.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === id ? prev : undefined),
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/chain-board", { params: { query: { chain: id, date, ...(place ? { place } : {}) } } })),
  });
  // The main ones first; within a group the server's order stands.
  const all = chain.data?.codes ?? [];
  const codes = [...all.filter((c) => c.shown_first), ...all.filter((c) => !c.shown_first)];
  const reports = useQuery({ ...reportsQuery(id), enabled: codes.length > 0 });
  const name = chain.data?.name;
  const logoURL = chain.data?.logo_url;
  const confidence = chain.data?.confidence && CHAIN_CONFIDENCE[chain.data.confidence];
  const partners = useQuery({
    queryKey: ["partner-match", name, date],
    enabled: name != null,
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === name ? prev : undefined),
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/partner-offers/match", { params: { query: { query: name!, date } } })),
  });

  useEffect(() => {
    if (name) pushRecent({ label: name, to: `/chain/${id}`, chain: { name, logo_url: logoURL } });
  }, [name, id, logoURL]);

  return (
    <>
      <MonthHeader
        mark={chain.data && <ChainLogo name={chain.data.name} url={chain.data.logo_url} size={36} />}
        title={name ?? "…"}
        tag={confidence ? confidence.label : undefined}
        month={month}
        onMonth={setMonth}
      />
      {chain.isPending && <Spinner />}
      {chain.isError && <ErrMsg error={chain.error} />}
      {chain.data && (
        <>
          <div className="space-y-2.5">
            {!board.data && placeSwitch && <PayHeading>{placeSwitch}</PayHeading>}
            {board.isPending && <Spinner />}
            {board.isError && <ErrMsg error={board.error} />}
            {board.data && (
              <div className={`space-y-2.5 transition-opacity ${board.isPlaceholderData || partners.isPlaceholderData ? "opacity-50" : ""}`}>
                <Leaderboard board={board.data} date={date} matches={partners.data?.matches ?? []} shop={chain.data?.name} records={codeRecords(codes, reports.data?.reports ?? [], place)} sid="CB-15.d" control={placeSwitch} onFriends={setWithFriends} />
                <PartialCards cards={board.data.limited} date={date} sid="CB-15.g" />
                <p className="mx-0.5 text-[11.5px] leading-snug font-medium text-tx3" data-sid="CB-15.f">
                  Данные могут быть неточными: магазин может сменить код, а банк — посчитать кешбэк по-своему.
                </p>
              </div>
            )}
          </div>
          {codes.length > 0 && <ChainCodes key={id} id={id} shop={chain.data.name} codes={codes} />}
          <AboutChain chain={chain.data} />
          {chain.data.points > 0 && <ChainPoints chain={chain.data} withFriends={withFriends} date={date} />}
        </>
      )}
    </>
  );
}
