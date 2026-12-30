import { useQuery } from "@tanstack/react-query";
import { ApiError, api, unwrap } from "../api/client";
import { useNavigate, useParams } from "react-router-dom";
import { useCategories } from "../hooks";
import { MonthHeader } from "../components/MonthHeader";
import { ChainRow } from "../components/Shops";
import { useViewedMonth } from "../month";
import { Card, ErrMsg, MccCodesLink, Spinner } from "../components/ui";
import { FALLBACK_EMOJI, POS_ORIGIN_MARK, askedDate, initWithFriends } from "../lib";
import { Leaderboard } from "./Pos";

// CB-14 «Экран кода» (13a) — where a tap on an MCC lands: the official code
// name, its canonical categories, «Этот код в ваших банках» (the same exact
// per-bank board the точка продаж uses — each bank judged by its OWN
// category for the code), and the known points carrying it. A code with a note
// (an ecosystem's) says whose shop it is and not what it sells: no category
// and no card answers for it, so the chains that use it stand there instead.

export default function Mcc() {
  const code = useParams().code ?? "";
  const navigate = useNavigate();
  const categories = useCategories();
  const [month, setMonth] = useViewedMonth();
  const date = askedDate(month);

  const resolve = useQuery({
    queryKey: ["mcc-resolve", code],
    retry: false,
    queryFn: async () => unwrap(await api.GET("/api/v1/mcc/resolve", { params: { query: { code } } })),
  });
  const note = resolve.data?.code.note;
  const board = useQuery({
    queryKey: ["mcc-board", code, date],
    enabled: resolve.data != null && !note,
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === code ? prev : undefined),
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/mcc-board", { params: { query: { code: Number(code), date } } })),
  });
  const chains = useQuery({
    queryKey: ["mcc-code-chains", code],
    enabled: !!note,
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/mcc/codes/{code}/chains", { params: { path: { code: Number(code) } } })) ?? [],
  });
  const chainIDs = (chains.data ?? []).map((c) => c.id);
  const withFriends = initWithFriends();
  const cards = useQuery({
    queryKey: ["shop-cards", chainIDs, [], withFriends, date],
    enabled: chainIDs.length > 0,
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/shop-cards", { params: { query: { chain: chainIDs, friends: withFriends, date } } })),
  });
  const merchants = useQuery({
    queryKey: ["mcc-code-merchants", code],
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/mcc/codes/{code}/merchants", { params: { path: { code: Number(code) } } })) ?? [],
  });

  const unknownCode = resolve.isError && resolve.error instanceof ApiError && resolve.error.status === 404;
  const canonicals = resolve.data?.canonicals ?? [];
  const emojiOf = (slug?: string | null) => (categories.data ?? []).find((c) => c.slug === slug)?.emoji;

  return (
    <>
      <MonthHeader title={`MCC ${code}`} tag="код категории" month={month} onMonth={setMonth} />

      {resolve.isPending && <Spinner />}
      {unknownCode && (
        <Card className="p-4 text-center">
          <p className="text-sm font-medium text-tx3">Код {code} не найден в справочнике MCC.</p>
        </Card>
      )}
      {resolve.isError && !unknownCode && <ErrMsg error={resolve.error} />}

      {resolve.data && (
        <Card className="p-3.5" data-sid="CB-14.a">
          <div className="flex items-center gap-3">
            <span className="flex-none font-mono text-[22px] font-extrabold text-accl">{resolve.data.code.code}</span>
            <div className="min-w-0 flex-1">
              <p className="text-[14px] font-bold">{resolve.data.code.name}</p>
              <p className="mt-0.5 text-[10px] font-medium text-tx4">официальное имя кода в платёжных сетях</p>
            </div>
          </div>
          {note && <p className="mt-2.5 border-t border-brd/60 pt-2.5 text-[12.5px] leading-snug font-medium text-tx2">{note}</p>}
          {!note && canonicals.length > 0 && (
            <div className="mt-2.5 border-t border-brd/60 pt-2.5">
              <p className="text-[10px] font-medium tracking-[.06em] text-tx4 uppercase">каноническая категория</p>
              <p className="mt-1 text-[12.5px] font-semibold text-tx2">
                {canonicals.map((c) => `${emojiOf(c.slug) || FALLBACK_EMOJI} ${c.title}`).join(" · ")}
              </p>
            </div>
          )}
        </Card>
      )}

      {board.isFetching && !board.data && <Spinner />}
      {board.isError && <ErrMsg error={board.error} />}
      {board.data && (
        <div className={`space-y-2.5 transition-opacity ${board.isPlaceholderData ? "opacity-50" : ""}`}>
          <Leaderboard board={board.data} date={date} matches={[]} sid="CB-14.b" />
        </div>
      )}

      {chains.isError && <ErrMsg error={chains.error} />}
      {chainIDs.length > 0 && (
        <div className="space-y-2" data-sid="CB-14.d">
          <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">Сети с кодом {code}</p>
          {(chains.data ?? []).map((c) => (
            <ChainRow key={c.id} c={c} cards={cards.data?.chains?.find((x) => x.chain === c.id)?.cards} loading={cards.isFetching} />
          ))}
        </div>
      )}

      {(merchants.data ?? []).length > 0 && (
        <div className="space-y-1.5" data-sid="CB-14.c">
          <p className="mx-0.5 text-[10.5px] font-extrabold tracking-[.14em] text-tx3 uppercase">Точки с кодом {code}</p>
          {(merchants.data ?? []).map((m) => (
            <button
              key={m.id}
              type="button"
              onClick={() => navigate(`/pos?mcc=${code}&merchant=${encodeURIComponent(m.name)}&pos=${m.id}`)}
              className="flex w-full items-center gap-2.5 rounded-2xl border border-brd bg-srf px-3 py-2.5 text-left hover:bg-srf2"
            >
              <span className="min-w-0 flex-1">
                <span className="block truncate text-[13px] font-bold">{m.name}</span>
                {m.address && <span className="block truncate text-[10.5px] font-medium text-tx4">{m.address}</span>}
              </span>
              {POS_ORIGIN_MARK[m.origin] && (
                <span className="flex-none rounded-md bg-inset px-1 py-[1px] text-[9px] font-semibold text-tx4">
                  {POS_ORIGIN_MARK[m.origin]}
                </span>
              )}
              <span className="text-tx4">›</span>
            </button>
          ))}
          {/* The same at-point-of-use credit the search list carries — this
              list serves the scrape too and had no attribution at all. */}
          <p className="mx-0.5 text-[10.5px] leading-snug font-medium text-tx4">
            База точек — данные <MccCodesLink className="font-semibold text-tx3" />, кроме точек с пометкой.
          </p>
        </div>
      )}
    </>
  );
}
