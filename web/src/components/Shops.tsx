import { useNavigate } from "react-router-dom";
import type { Schemas } from "../api/client";
import { CHAIN_CONFIDENCE, POS_ORIGIN_MARK, chainCodeCondition, chainPlaceRu, monthYearIn } from "../lib";
import { CodeCondition } from "./PaymentSystemLogo";
import { BankBadge, ChainLogo, Chip, Pct, PosTypeIcon } from "./ui";

// Rows of the shop search (CB-04) and of a chain's screen (CB-15).

type ShopCard = Schemas["ShopCardDTO"];
type ChainCode = Schemas["ChainCodeDTO"];

// What the card's answer hangs on, as chips. Nothing is said about a picked
// category that simply pays.
function CardNotes({ card, conditions }: { card: ShopCard; conditions?: ChainCode[] }) {
  const e = card.entry;
  return (
    <>
      {card.state === "available" && <Chip>можно выбрать</Chip>}
      {card.state === "partner" && <Chip tone="gold">партнёрка</Chip>}
      {e.needs_activation && <Chip tone="gold">требует активации</Chip>}
      {conditions?.map((c) => (
        <Chip key={chainCodeCondition(c)}>
          <CodeCondition c={c} />
        </Chip>
      ))}
    </>
  );
}

// One card to pay with: whose, by which category, how much. The badge alone
// names the bank, so that a long category still fits on the line.
function PayLine({ card, conditions }: { card: ShopCard; conditions?: ChainCode[] }) {
  const e = card.entry;
  return (
    <span className="flex items-start gap-2">
      <BankBadge name={e.bank_name} size={20} />
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 gap-y-1">
        {e.friend_name && <Chip tone="friend">{e.friend_name}</Chip>}
        {e.holder_label && <Chip>{e.holder_label}</Chip>}
        <span className="min-w-0 truncate text-[12.5px] leading-5 font-semibold text-tx2">
          {card.state === "base" ? "на всё" : `${e.emoji ? `${e.emoji} ` : ""}${e.raw_title}`}
        </span>
        <CardNotes card={card} conditions={conditions} />
      </span>
      <Pct percent={e.percent} currency={e.currency_kind} unpicked={card.state === "available"} className={`leading-5 ${card.state === "base" ? "text-[15px] opacity-70" : "text-[19px]"}`} />
    </span>
  );
}

// A code and, inside the same tile, when it applies.
function CodeTile({ c }: { c: ChainCode }) {
  return (
    <span className="flex h-5 flex-none items-center gap-1.5 rounded-[7px] bg-inset px-1.5 text-tx2">
      <span className="font-mono text-[12px] font-extrabold">{c.mcc}</span>
      {chainCodeCondition(c) && (
        <span className="flex text-[10px] font-semibold">
          <CodeCondition c={c} />
        </span>
      )}
    </span>
  );
}

// A chain leads with the card to pay with; its codes are one tap away. They
// take the card's place only when no card answers. The logo spans the name and
// the first card's line: the capitals start at its top, the bank's badge ends
// at its bottom.
export function ChainRow({ c, cards, loading }: { c: Schemas["ChainDTO"]; cards?: ShopCard[] | null; loading: boolean }) {
  const navigate = useNavigate();
  const codes = (c.codes ?? []).filter((x) => x.shown_first);
  const confidence = c.confidence && CHAIN_CONFIDENCE[c.confidence];
  // The row holds for some of the client's cards only: name them.
  const conditionsOf = (card: ShopCard) => {
    const held = [card.entry, ...(card.entry.also ?? [])].flatMap((x) => x.codes ?? []);
    if (codes.every((x) => held.includes(x.mcc))) return [];
    return codes
      .filter((x) => held.includes(x.mcc) && x.payment_system)
      .filter((x, i, all) => all.findIndex((y) => chainCodeCondition(y) === chainCodeCondition(x)) === i);
  };
  return (
    <button
      type="button"
      onClick={() => navigate(`/chain/${c.id}`)}
      data-sid="CB-04.l"
      className="flex w-full items-start gap-3 rounded-[20px] border border-acc/35 bg-srf2 p-3 text-left shadow-[0_8px_22px_-14px_rgba(139,111,255,.7)]"
    >
      <ChainLogo name={c.name} url={c.logo_url} size={42} />
      <span className="min-w-0 flex-1 space-y-1.5">
        <span className="-mt-1 flex h-5 items-center gap-2">
          <span className="min-w-0 truncate text-[15.5px] leading-5 font-extrabold">{c.name}</span>
          {confidence && <span className="relative top-px flex-none rounded-md bg-inset px-1.5 py-[1px] text-[9.5px] font-bold text-tx3">{confidence.label}</span>}
        </span>
        {loading && !cards && <span className="block h-5 w-2/3 animate-pulse rounded-md bg-inset" />}
        {(cards ?? []).map((card) => (
          <span key={card.place ?? ""} className="block space-y-1">
            {card.place && <span className="block text-[10.5px] font-bold text-tx4">{chainPlaceRu(card.place)}</span>}
            <PayLine card={card} conditions={conditionsOf(card)} />
          </span>
        ))}
        {!loading && !cards?.length && (
          <span className="flex flex-wrap items-center gap-1.5">
            <span className="text-[10px] font-bold tracking-[.06em] text-tx4">MCC</span>
            {codes.map((x, i) => (
              <CodeTile key={i} c={x} />
            ))}
            {/* One code has room for its name. */}
            {codes.length === 1 && <span className="min-w-0 flex-1 truncate text-[12px] leading-5 font-medium text-tx3">{codes[0].name}</span>}
          </span>
        )}
      </span>
    </button>
  );
}

// A single точка is a line of one shared list, not a card of its own, so that
// it never looks like a chain. On the chain's own screen the address names it.
export function PointRow({ m, card, inChain }: { m: Schemas["MerchantDTO"]; card?: ShopCard; inChain?: boolean }) {
  const navigate = useNavigate();
  const place = (m.address || (inChain ? "" : m.merchant_title) || "").replace(/^https?:\/\/(www\.)?/, "").replace(/\/$/, "");
  return (
    <button
      type="button"
      onClick={() => navigate(`/pos?mcc=${m.mcc}&merchant=${encodeURIComponent(m.name)}&pos=${m.id}`)}
      className="flex w-full items-center gap-2.5 px-3 py-2.5 text-left hover:bg-srf2"
    >
      <PosTypeIcon type={m.type} />
      <span className="min-w-0 flex-1 space-y-1">
        <span className="line-clamp-2 text-[12.5px] leading-snug font-semibold text-tx2">{(inChain && place) || m.name}</span>
        {place && !inChain && <span className="block truncate text-[10.5px] leading-tight font-medium text-tx4">{place}</span>}
        <span className="flex flex-wrap items-center gap-1">
          <Chip>MCC {m.mcc}</Chip>
          {m.confirmations > 0 && (
            <span title={`Подтверждений: ${m.confirmations}`} className="rounded-[5px] bg-inset px-1.5 py-px text-[9.5px] font-bold text-tx3">
              ✓ {m.confirmations}
            </span>
          )}
          {inChain && m.last_confirmed_at && <Chip>обновлено в {monthYearIn(m.last_confirmed_at)}</Chip>}
          {POS_ORIGIN_MARK[m.origin] && <Chip>{POS_ORIGIN_MARK[m.origin]}</Chip>}
          {/* Only the author sees their pending точка (5e). */}
          {m.status === "pending" && <Chip tone="gold">на модерации</Chip>}
        </span>
      </span>
      {card && (
        <span className="flex flex-none items-center gap-1.5">
          <BankBadge name={card.entry.bank_name} size={18} />
          <Pct
            percent={card.entry.percent}
            currency={card.entry.currency_kind}
            unpicked={card.state === "available"}
            className={card.state === "base" ? "text-[13px] opacity-70" : "text-[15px]"}
          />
        </span>
      )}
    </button>
  );
}
