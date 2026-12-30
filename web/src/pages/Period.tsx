import { useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "react-router-dom";
import { api, ApiError, isNetworkError, isServerError, unwrap, uploadAttachment, type BankCategory, type CanonicalCategory, type CategoryOffer, type HelperRow } from "../api/client";
import { useBankCategories, useBanks, useCards, useCategories, useClients, useKeptState, usePeriods, useTierMap } from "../hooks";
import { BackButton, BankBadge, Btn, Card, CheckDot, Chevron, ErrMsg, errorText, Field, Hint, HolderChip, Input, Pct, SegTabs, Select, Spinner, useGoBack } from "../components/ui";
import { CategoryPicker, type PickedCategory } from "../components/CategoryPicker";
import { Lightbox } from "../components/Lightbox";
import { PartnerChips, PartnerSheet } from "../components/Partners";
import { PointsLine } from "../components/Points";
import { Sheet } from "../components/Sheet";
import { ClientEditForm } from "./Banks";
import { FALLBACK_EMOJI, coversToday, currencyBadge, dayWords, fmtRange, groupDigits, leastPurchase, hasPercent, isoDate, monthNameOf, normalizeTitle, nowISO } from "../lib";

// «↑» when a neighbor's rate beats this row's (2d v3) — the number alone
// doesn't say which side wins.
function betterMark(neighbor?: string | null, own?: string | null): string {
  if (neighbor == null || own == null) return "";
  return parseFloat(neighbor) > parseFloat(own) ? " ↑" : "";
}

// The expansion's neighbor list, one row per client: a neighbor who SELECTED
// the category arrives as a collision (cap note attached) AND as a plain
// menu comparison — merged here, the mint dot carrying the «выбрано и у
// них» fact. client_label is already «Банк · Держатель» composed
// server-side — never prepend the bank again. Sorted by percent desc,
// unknown last.
type NeighborRow = { label: string; bankName: string; capNote?: string; percent?: string | null; selected: boolean };
function neighborRows(hrow?: HelperRow): NeighborRow[] {
  const rows: NeighborRow[] = (hrow?.collisions ?? []).map((c) => ({
    label: c.client_label || c.bank_name,
    bankName: c.bank_name,
    capNote: c.cap_note,
    percent: c.percent,
    selected: true,
  }));
  const seen = new Set(rows.map((r) => r.label));
  for (const cmp of hrow?.comparisons ?? []) {
    const label = cmp.client_label || cmp.bank_name;
    if (seen.has(label)) continue;
    rows.push({ label, bankName: cmp.bank_name, percent: cmp.percent, selected: false });
  }
  const pct = (p?: string | null) => (p != null ? parseFloat(p) : -1);
  return rows.sort((a, b) => pct(b.percent) - pct(a.percent) || a.label.localeCompare(b.label, "ru"));
}

// What a row unfolds into: the category on the other cards, then the way to its
// codes.
function OfferDetails({ offer, title, neighbors }: { offer: CategoryOffer; title?: string; neighbors: NeighborRow[] }) {
  const navigate = useNavigate();
  return (
    <div className="mt-1.5 ml-8 divide-y divide-brd/60 border-t border-brd/60">
      {/* Neighbors as plain rows (2d v3) — one per client, percent desc, no
          admonishing sentence; the mint dot = «выбрано и у них», ↑ marks a
          better rate. */}
      {neighbors.length > 0 && (
        <div className="space-y-1.5 py-1.5">
          {title && <p className="text-[10.5px] font-semibold text-tx2">{title} на других картах</p>}
          {neighbors.map((n) => (
            <div key={n.label} className="flex items-center gap-1.5 text-[11.5px] font-medium text-tx3">
              <BankBadge name={n.bankName} size={18} />
              {n.selected && <span className="h-1.5 w-1.5 flex-none rounded-full bg-mint" title="выбрано и у них" />}
              <span className="min-w-0 truncate">{n.bankName}</span>
              <HolderChip label={n.label.slice(n.bankName.length).replace(/^ · /, "")} />
              <span className="min-w-0 flex-1 truncate text-tx4">{n.capNote}</span>
              <span className="font-bold">{n.percent != null ? `${n.percent}%` : "—"}{betterMark(n.percent, offer.percent)}</span>
            </div>
          ))}
        </div>
      )}
      <button
        type="button"
        data-sid="CB-03.i"
        onClick={() => navigate(`/category/${offer.bank_category_id}`)}
        className="-mb-2.5 flex min-h-11 w-full items-center text-left text-[13px] font-bold text-accl"
      >
        <span className="flex-1">MCC-коды и условия</span>
        <span className="font-normal text-tx4">›</span>
      </button>
    </div>
  );
}

function usePeriod(id: number) {
  return useQuery({
    queryKey: ["period", id],
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/offer-periods/{id}", { params: { path: { id } } })),
  });
}

function useHelper(id: number) {
  return useQuery({
    queryKey: ["helper", id],
    queryFn: async () =>
      unwrap(
        await api.GET("/api/v1/cashback/helper-context", {
          params: { query: { offer_period_id: id } },
        }),
      ),
  });
}

type OfferKind = "regular" | "super" | "special";

// Adds one category to the month. What is entered by hand has normally been
// chosen in the bank already, so the row is marked chosen in the same step;
// the tick is for writing down the ones that were only on offer.
// `preset` is a row tapped in the bank's list; without it the form has its
// own picker.
function AddOfferForm({
  period,
  bankColor,
  preset,
  full,
  backfill,
  onDone,
  onSelectError,
}: {
  period: { id: number; bank_id: number; bank_name: string };
  bankColor?: string | null;
  preset?: PickedCategory;
  full: boolean;
  backfill: boolean;
  onDone: () => void;
  // The row is written but could not be marked chosen: that is said under it.
  onSelectError: (offerID: number, err: unknown) => void;
}) {
  const qc = useQueryClient();
  const periodID = period.id;
  const [picked, setPicked] = useState<PickedCategory | null>(preset ?? null);
  const [percent, setPercent] = useState("");
  const [cap, setCap] = useState("");
  const [least, setLeast] = useState("");
  const [kind, setKind] = useState<OfferKind>(preset?.kind ?? "regular");
  const [more, setMore] = useState(kind !== "regular");
  const [chosen, setChosen] = useState(true);
  // The bank grants барабан and спец on top of the chosen ones.
  const blocked = full && kind === "regular";

  // The previous attempt got no answer, so its row may already be written.
  const unanswered = useRef(false);
  const create = useMutation({
    mutationFn: async () => {
      if (!picked) return;
      let offerID: number | undefined;
      try {
        offerID = unwrap(
          await api.POST("/api/v1/cashback/category-offers", {
            body: {
              offer_period_id: periodID,
              raw_title: picked.title,
              bank_category_id: picked.bankCategoryID!,
              ...(picked.canonicalID != null ? { canonical_category_id: picked.canonicalID } : {}),
              ...(percent ? { percent } : {}),
              ...(cap ? { cap_value: cap } : {}),
              ...(least ? { min_amount: least } : {}),
              kind,
            },
          }),
        ).id;
      } catch (e) {
        // «Already there» after such an attempt means that it was written.
        if (!(unanswered.current && e instanceof ApiError && e.status === 409)) throw e;
        const month = unwrap(
          await api.GET("/api/v1/cashback/offer-periods/{id}", { params: { path: { id: periodID } }, cache: "no-store" }),
        );
        offerID = month.offers?.find((o) => o.bank_category_id === picked.bankCategoryID && o.selection_id == null)?.id;
      }
      if (!chosen || blocked || offerID == null) return;
      try {
        unwrap(
          await api.POST("/api/v1/cashback/selections", {
            body: { category_offer_id: offerID, selected_at: nowISO(), ...(backfill ? { backfill_override: true } : {}) },
          }),
        );
      } catch (e) {
        onSelectError(offerID, e);
      }
    },
    onError: (err) => {
      unanswered.current = isNetworkError(err) || isServerError(err);
      // A browser may resend a request by itself, so the row a refusal speaks
      // of can be missing from the list on screen. Not after a request without
      // an answer: a read that hangs too would hold up the next one.
      if (err instanceof ApiError && err.status === 409) qc.invalidateQueries({ queryKey: ["period", periodID] });
    },
    onSuccess: () => {
      for (const key of [["period", periodID], ["helper", periodID], ["overview"], ["lookup"], ["periods"]]) {
        qc.invalidateQueries({ queryKey: key });
      }
      onDone();
    },
  });

  return (
    <form
      className="space-y-3 rounded-xl bg-srf2 p-3"
      data-sid="CB-03.a"
      onSubmit={(e) => {
        e.preventDefault();
        create.mutate();
      }}
    >
      {!preset && (
        <Field label="Категория">
          <CategoryPicker
            bankID={period.bank_id}
            bankName={period.bank_name}
            bankColor={bankColor}
            periodID={periodID}
            value={picked}
            onChange={(v) => {
              setPicked(v);
              // An ordinary catalog row takes back only a type an earlier
              // pick set, never «барабан» or «спец» chosen by hand.
              if (v.kind && (v.kind !== "regular" || picked?.kind === kind)) setKind(v.kind);
            }}
          />
        </Field>
      )}
      <div className="flex items-end gap-2.5">
        <div className="w-24 flex-none">
          <Field label="Процент">
            <Input inputMode="decimal" autoFocus={preset != null} value={percent} onChange={(e) => setPercent(e.target.value)} />
          </Field>
        </div>
        <Btn type="submit" className="min-w-0 flex-1 !py-2.5" disabled={create.isPending || picked?.bankCategoryID == null || !hasPercent(percent)}>
          Добавить
        </Btn>
      </div>
      <div className="flex items-center gap-3">
        {blocked ? (
          <span className="min-w-0 flex-1 text-[11px] leading-snug font-medium text-tx4">
            Выбрано уже максимум, запишем без отметки.
          </span>
        ) : (
          <label className="flex min-w-0 flex-1 items-center gap-2 text-[12px] font-semibold text-tx2">
            <input type="checkbox" checked={chosen} onChange={(e) => setChosen(e.target.checked)} className="h-5 w-5 flex-none accent-[var(--t-acc)]" />
            {kind === "regular" ? "Выбрана в банке" : "Действует"}
          </label>
        )}
        {!more && (
          <button type="button" className="px-1 py-1 text-[12px] font-semibold text-accl" onClick={() => setMore(true)}>
            Ещё
          </button>
        )}
      </div>
      {more && (
        <div className="grid grid-cols-2 gap-3">
          <Field label="Тип">
            <Select value={kind} onChange={(e) => setKind(e.target.value as OfferKind)}>
              <option value="regular">обычная</option>
              <option value="super">барабан (суперкешбэк)</option>
              <option value="special">спец (Пятница, колесо)</option>
            </Select>
          </Field>
          {/* Per-offer cap (ВТБ «Кешбэк до N ₽»): shown, never tracked. */}
          <Field label="Лимит (до)">
            <Input inputMode="decimal" value={cap} onChange={(e) => setCap(e.target.value)} placeholder="необязательно" />
          </Field>
          <Field label="Покупка от, ₽">
            <Input inputMode="decimal" value={least} onChange={(e) => setLeast(e.target.value)} placeholder="необязательно" />
          </Field>
        </div>
      )}
      {/* Spelled out: a барабан is easily mistaken for «спец». */}
      {kind !== "regular" && (
        <p className="text-[10.5px] font-medium text-tx4">
          {kind === "super"
            ? "Барабан: суперкешбэк на весь период, суммируется с выбранной категорией."
            : "Спец: Пятница, колесо или флеш-акция, то есть с условием (день, сервис)."}
        </p>
      )}
      <ErrMsg error={create.error} />
    </form>
  );
}

// Categories most months are about, first in the bank's list.
const FREQUENT = ["supermarkets", "restaurants", "gas-stations", "pharmacies", "taxi", "transport", "fastfood", "home"];
const frequency = (c: BankCategory) => {
  const i = FREQUENT.indexOf(c.canonical_slug ?? "");
  return i < 0 ? FREQUENT.length : i;
};
const LIST_SIZE = 8;

// The bank's own list with what the month already has left out: a tap opens
// the row and asks only for the percent.
function BankCategoryList({
  rows,
  hint,
  ...form
}: { rows: BankCategory[]; hint: boolean } & Omit<React.ComponentProps<typeof AddOfferForm>, "preset" | "onDone">) {
  const [query, setQuery] = useState("");
  const [all, setAll] = useState(false);
  const [open, setOpen] = useState<number | "other" | null>(null);
  const nq = normalizeTitle(query);
  const sorted = useMemo(
    () => [...rows].sort((a, b) => frequency(a) - frequency(b) || a.title.localeCompare(b.title, "ru")),
    [rows],
  );
  const matching = sorted.filter(
    (r) =>
      nq === "" ||
      normalizeTitle(r.title).includes(nq) ||
      (r.canonical_title_ru != null && normalizeTitle(r.canonical_title_ru).includes(nq)),
  );
  const shown = all || nq !== "" ? matching : matching.slice(0, LIST_SIZE);
  const done = () => {
    setOpen(null);
    setQuery("");
  };

  return (
    <section className="space-y-2" data-sid="CB-03.g">
      <h2 className="px-0.5 text-[13px] font-bold">Категории банка</h2>
      {/* Only while nothing is recorded: categories read from a screenshot are
          in the list above, and this one no longer has them. */}
      {hint && (
        <Hint title="Отметь категории из приложения банка" sid="CB-03.h">
          Посмотри, что выбрано в банке, найди это в списке ниже и впиши процент.
        </Hint>
      )}
      {rows.length > LIST_SIZE && (
        <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Найти категорию" aria-label="Найти категорию" />
      )}
      {shown.length > 0 && (
        <Card className="divide-y divide-brd/70">
          {shown.map((r) => (
            <div key={r.id}>
              <button
                type="button"
                aria-expanded={open === r.id}
                className="flex w-full items-center gap-2.5 px-3 py-2.5 text-left"
                onClick={() => setOpen(open === r.id ? null : r.id)}
              >
                <CheckDot checked={false} />
                <span className="flex-none text-[15px]">{r.emoji ?? FALLBACK_EMOJI}</span>
                <span className="min-w-0 flex-1 truncate text-[13px] font-semibold">{r.title}</span>
              </button>
              {open === r.id && (
                <div className="px-2 pb-2">
                  <AddOfferForm
                    {...form}
                    onDone={done}
                    preset={{
                      bankCategoryID: r.id,
                      title: r.title,
                      canonicalID: r.canonical_category_id ?? null,
                      kind: r.kind as OfferKind,
                    }}
                  />
                </div>
              )}
            </div>
          ))}
        </Card>
      )}
      {nq !== "" && matching.length === 0 && (
        <p className="px-0.5 text-[12px] font-medium text-tx4">В списке банка такой нет. Добавь её ниже.</p>
      )}
      <div className="flex items-center justify-between gap-3 px-0.5">
        {shown.length < matching.length ? (
          <button type="button" className="py-1 text-[12px] font-semibold text-accl" onClick={() => setAll(true)}>
            Показать все {matching.length}
          </button>
        ) : (
          <span />
        )}
        <button type="button" className="py-1 text-[12px] font-semibold text-accl" onClick={() => setOpen(open === "other" ? null : "other")}>
          Другая категория
        </button>
      </div>
      {open === "other" && <AddOfferForm {...form} onDone={done} />}
    </section>
  );
}

// Inline editor for an existing row (2026-07-04: entered
// rows must be correctable — fixing the canonical mapping here is what
// makes the row appear in «Какой картой?»). Deletion lives here too.
function EditOfferForm({
  offer,
  categories,
  bankID,
  bankName,
  bankColor,
  onDone,
}: {
  offer: CategoryOffer;
  categories: CanonicalCategory[];
  bankID: number;
  bankName: string;
  bankColor?: string | null;
  onDone: () => void;
}) {
  const qc = useQueryClient();
  const bankCats = useBankCategories(bankID);
  const [picked, setPicked] = useState<PickedCategory>(() => {
    const canon = categories.find((c) => c.id === offer.canonical_category_id);
    return {
      bankCategoryID: offer.bank_category_id ?? undefined,
      title: offer.raw_title,
      canonicalID: offer.canonical_category_id ?? null,
      emoji:
        (bankCats.data ?? []).find((r) => r.id === offer.bank_category_id)?.emoji ?? canon?.emoji ?? null,
    };
  });
  const [percent, setPercent] = useState(offer.percent ?? "");
  const [cap, setCap] = useState(offer.cap_value ?? "");
  const [least, setLeast] = useState(offer.min_amount ?? "");
  const [kind, setKind] = useState(offer.kind);
  const [notes, setNotes] = useState(offer.notes ?? "");

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ["period", offer.offer_period_id] });
    qc.invalidateQueries({ queryKey: ["helper", offer.offer_period_id] });
    qc.invalidateQueries({ queryKey: ["lookup"] });
    qc.invalidateQueries({ queryKey: ["overview"] });
  };

  const save = useMutation({
    mutationFn: async () =>
      unwrap(
        await api.PUT("/api/v1/cashback/category-offers/{id}", {
          params: { path: { id: offer.id } },
          body: {
            raw_title: picked.title,
            bank_category_id: picked.bankCategoryID!,
            ...(picked.canonicalID != null ? { canonical_category_id: picked.canonicalID } : {}),
            ...(percent ? { percent } : {}),
            ...(cap ? { cap_value: cap } : {}),
            ...(least ? { min_amount: least } : {}),
            kind: kind as "regular" | "super" | "special",
            ...(notes ? { notes } : {}),
          },
        }),
      ),
    onSuccess: () => {
      invalidate();
      onDone();
    },
  });

  const remove = useMutation({
    mutationFn: async () =>
      unwrap(await api.DELETE("/api/v1/cashback/category-offers/{id}", { params: { path: { id: offer.id } } })),
    onSuccess: () => {
      invalidate();
      onDone();
    },
  });

  return (
    <form
      data-sid="CB-03.b"
      className="mt-3 space-y-3 rounded-xl bg-srf2 p-3"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <div className="grid grid-cols-[1fr_88px] gap-3">
        <Field label="Категория">
          <CategoryPicker
            bankID={bankID}
            bankName={bankName}
            bankColor={bankColor}
            periodID={offer.offer_period_id}
            value={picked}
            onChange={(v) => {
              setPicked(v);
              // An ordinary catalog row takes back only a type an earlier
              // pick set, never «барабан» or «спец» chosen by hand.
              if (v.kind && (v.kind !== "regular" || picked?.kind === kind)) setKind(v.kind);
            }}
          />
        </Field>
        <Field label="Процент">
          <Input inputMode="decimal" value={percent} onChange={(e) => setPercent(e.target.value)} />
        </Field>
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Field label="Тип">
          <Select value={kind} onChange={(e) => setKind(e.target.value)}>
            <option value="regular">обычная</option>
            <option value="super">барабан (суперкешбек)</option>
            <option value="special">спец (Пятница/колесо)</option>
          </Select>
        </Field>
        <Field label="Лимит (до)">
          <Input inputMode="decimal" placeholder="необязательно" value={cap} onChange={(e) => setCap(e.target.value)} />
        </Field>
        <Field label="Покупка от, ₽">
          <Input inputMode="decimal" placeholder="необязательно" value={least} onChange={(e) => setLeast(e.target.value)} />
        </Field>
        <Field label="Заметки">
          <Input placeholder="необязательно" value={notes} onChange={(e) => setNotes(e.target.value)} />
        </Field>
      </div>
      <div className="flex gap-2">
        <Btn type="submit" disabled={save.isPending || picked.bankCategoryID == null || !hasPercent(percent)}>
          Сохранить
        </Btn>
        <Btn type="button" variant="ghost" onClick={onDone}>
          Отмена
        </Btn>
        <span className="flex-1" />
        <Btn
          type="button"
          variant="danger"
          disabled={remove.isPending}
          onClick={() => {
            if (window.confirm(`Удалить «${offer.raw_title}»${offer.selection_id != null ? " вместе с выбором" : ""}?`)) {
              remove.mutate();
            }
          }}
        >
          Удалить
        </Btn>
      </div>
      {!hasPercent(percent) && <p className="text-[11px] font-medium text-warn">Впиши процент, без него не сохранить.</p>}
      <ErrMsg error={save.error ?? remove.error} />
    </form>
  );
}

// Screenshot evidence, editable after creation (2026-07-09): add via
// the dashed tile, remove via ✕ — a detached orphan file is cleaned up
// server-side.
function ScreenshotsChip({ periodID, attachmentIDs }: { periodID: number; attachmentIDs: string[] }) {
  const qc = useQueryClient();
  const invalidate = () => qc.invalidateQueries({ queryKey: ["period", periodID] });
  const [viewing, setViewing] = useState<number | null>(null);

  const add = useMutation({
    mutationFn: async (files: File[]) => {
      for (const f of files) {
        const a = await uploadAttachment(f);
        unwrap(
          await api.POST("/api/v1/cashback/offer-periods/{id}/attachments", {
            params: { path: { id: periodID } },
            body: { attachment_id: a.id },
          }),
        );
      }
    },
    onSuccess: invalidate,
  });

  const detach = useMutation({
    mutationFn: async (attachmentID: string) =>
      unwrap(
        await api.DELETE("/api/v1/cashback/offer-periods/{id}/attachments/{attachment_id}", {
          params: { path: { id: periodID, attachment_id: attachmentID } },
        }),
      ),
    onSuccess: invalidate,
  });

  // 16a: the strip cost the list ~90px of every visit for something that is
  // evidence, not an action. It is a chip now; the thumbnails, «+» and the
  // remove live inside the viewer the chip opens.
  return (
    <div data-sid="CB-03.c" className="flex items-center">
      {viewing != null && (
        <Lightbox
          ids={attachmentIDs}
          startIndex={viewing}
          alt="скриншот из банка"
          actions={(n) => (
            <>
              <label className="flex cursor-pointer items-center rounded-lg bg-white/10 px-2 py-1 text-[11px] font-bold text-white/80">
                + скриншот
                <input
                  type="file"
                  accept="image/*"
                  multiple
                  className="hidden"
                  onChange={(e) => e.target.files?.length && add.mutate([...e.target.files])}
                />
              </label>
              <button
                type="button"
                className="rounded-lg bg-white/10 px-2 py-1 text-[11px] font-bold text-white/80"
                onClick={() => {
                  const aid = attachmentIDs[n];
                  if (!aid || !window.confirm("Убрать скриншот?")) return;
                  // Closing first keeps the viewer off an index that is about
                  // to disappear — the last screenshot removes the list.
                  setViewing(attachmentIDs.length > 1 ? Math.max(0, n - 1) : null);
                  detach.mutate(aid);
                }}
              >
                убрать
              </button>
            </>
          )}
          onClose={() => setViewing(null)}
        />
      )}
      {attachmentIDs.length > 0 ? (
        <button
          type="button"
          onClick={() => setViewing(0)}
          className="rounded-lg border border-brd2 bg-srf2 px-2 py-1 text-[11px] font-semibold text-tx3"
        >
          скриншоты · {attachmentIDs.length}
        </button>
      ) : (
        <label className="cursor-pointer rounded-lg border border-dashed border-dash px-2 py-1 text-[11px] font-semibold text-tx4">
          + скриншот
          <input
            type="file"
            accept="image/*"
            multiple
            className="hidden"
            onChange={(e) => e.target.files?.length && add.mutate([...e.target.files])}
          />
        </label>
      )}
      <ErrMsg error={add.error ?? detach.error} />
    </div>
  );
}

// Editable slot count (2026-07-04: the offered number of
// categories is not constant — override per period, null = tier default).
// Points or rubles, at a bank that asks for every month. The choice is made in
// the bank's app before the categories, and it changes their percents.
function CurrencyPicker({ periodID, value, recorded }: { periodID: number; value: "rub" | "points"; recorded: boolean }) {
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: async (v: "rub" | "points") =>
      unwrap(
        await api.PUT("/api/v1/cashback/offer-periods/{id}/currency", {
          params: { path: { id: periodID } },
          body: { value: v },
        }),
      ),
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: ["period", periodID] }),
        qc.invalidateQueries({ queryKey: ["helper", periodID] }),
        qc.invalidateQueries({ queryKey: ["lookup"] }),
        qc.invalidateQueries({ queryKey: ["overview"] }),
      ]),
  });
  return (
    <div className="mt-3 space-y-1.5 border-t border-brd/70 pt-2.5">
      <div className="flex items-center justify-between gap-3">
        <span className="text-[12px] font-semibold text-tx2">Чем банк платит в этом месяце</span>
        <div className="w-[160px] flex-none">
          <SegTabs
            sid="CB-03.i"
            value={value}
            disabled={save.isPending}
            onChange={(v) => v !== value && save.mutate(v)}
            options={[
              { value: "points", label: "Баллы" },
              { value: "rub", label: "Рубли" },
            ]}
          />
        </div>
      </div>
      {save.isSuccess && recorded && (
        <p className="text-[11px] leading-snug font-medium text-tx3">За баллы и за рубли банк даёт разный процент. Проверь, что в списке ниже стоит нужный.</p>
      )}
      <ErrMsg error={save.error} />
    </div>
  );
}

function SlotsEditor({
  periodID,
  used,
  max,
  override,
  onError,
}: {
  periodID: number;
  used: number;
  max?: number | null;
  override?: number | null;
  // The counter shares its line with the dates, so a failed save is shown by
  // the page, below that line.
  onError: (err: unknown) => void;
}) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [value, setValue] = useState(max != null ? String(max) : "");

  const save = useMutation({
    mutationFn: async (v: number | null) =>
      unwrap(
        await api.PUT("/api/v1/cashback/offer-periods/{id}/max-categories", {
          params: { path: { id: periodID } },
          body: { value: v },
        }),
      ),
    onMutate: () => onError(null),
    onError,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["period", periodID] });
      qc.invalidateQueries({ queryKey: ["helper", periodID] });
      qc.invalidateQueries({ queryKey: ["overview"] });
      setEditing(false);
    },
  });

  if (editing) {
    return (
      <form
        className="flex items-center gap-1.5"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate(value === "" ? null : Number(value));
        }}
      >
        <Input type="number" min={1} inputMode="numeric" value={value} onChange={(e) => setValue(e.target.value)} className="!w-16 !py-1.5" placeholder="—" />
        <Btn type="submit" disabled={save.isPending} className="!px-2.5 !py-1.5 text-xs">
          ОК
        </Btn>
        {override != null && (
          <Btn type="button" variant="ghost" className="!px-2.5 !py-1.5 text-xs" onClick={() => save.mutate(null)} title="Вернуть значение тарифа">
            Сброс
          </Btn>
        )}
        <Btn type="button" variant="ghost" className="!px-2.5 !py-1.5 text-xs" onClick={() => {
          onError(null);
          setEditing(false);
        }}>
          ✕
        </Btn>
      </form>
    );
  }
  return (
    <button
      type="button"
      data-sid="CB-03.d"
      className="text-[11px] font-semibold text-tx3"
      onClick={() => {
        setValue(max != null ? String(max) : "");
        setEditing(true);
      }}
    >
      выбрано <b className="text-tx">{used}</b>
      {max != null && <> из {max}</>}
      {override != null && <span className="font-medium text-tx4"> (вручную)</span>} <span className="text-tx4">✎</span>
    </button>
  );
}

export default function Period() {
  const id = Number(useParams().id);
  const period = usePeriod(id);
  const helper = useHelper(id);
  const clients = useClients();
  const cards = useCards();
  const tierMap = useTierMap();
  const periods = usePeriods();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const categories = useCategories();
  const banks = useBanks();
  const bankCats = useBankCategories(period.data?.bank_id);
  const [rowErrors, setRowErrors] = useState<Record<number, string>>({});
  const [slotsError, setSlotsError] = useState<unknown>(null);
  const [editingID, setEditingID] = useState<number | null>(null);
  // 2d: neighbor comparisons and collision details live behind a tap on the
  // row — the list stays scannable, the sticky bar still counts collisions.
  const [adding, setAdding] = useState(false);
  const [editingBank, setEditingBank] = useState(false);
  // Kept on the history entry: the way back from a category's page.
  const [expandedID, setExpandedID] = useKeptState<string>("unfolded", "");
  const [partnerID, setPartnerID] = useState<number | null>(null);
  // 2j: on a one-shot bank a toggle after fixation asks for confirmation
  // first — the offer whose change is waiting for it.
  const [confirmOffer, setConfirmOffer] = useState<CategoryOffer | null>(null);
  const goBack = useGoBack();
  // Партнёрки live on the bank, not on the month menu — but this screen is
  // where their bank is open, so they are visible and editable here too.
  const partnerOffers = useQuery({
    queryKey: ["partner-offers"],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/partner-offers")) ?? [],
  });

  const helperByOffer = useMemo(() => {
    const m = new Map<number, HelperRow>();
    for (const row of helper.data?.rows ?? []) m.set(row.category_offer_id, row);
    return m;
  }, [helper.data]);

  const invalidate = () => {
    qc.invalidateQueries({ queryKey: ["period", id] });
    qc.invalidateQueries({ queryKey: ["helper", id] });
    qc.invalidateQueries({ queryKey: ["lookup"] });
    qc.invalidateQueries({ queryKey: ["overview"] });
  };

  // A selection dated today falls outside any period that doesn't cover
  // today — backfill follows from the period, no switch to remember (the
  // recognizer commit derives it the same way).
  const backfill = period.data != null && !coversToday(period.data.period_start, period.data.period_end);

  const select = useMutation({
    mutationFn: async (offerID: number) =>
      unwrap(
        await api.POST("/api/v1/cashback/selections", {
          body: { category_offer_id: offerID, selected_at: nowISO(), ...(backfill ? { backfill_override: true } : {}) },
        }),
      ),
    onSuccess: (_, offerID) => {
      setRowErrors((e) => ({ ...e, [offerID]: "" }));
      invalidate();
    },
    onError: (err, offerID) => {
      // errorText, like `unselect` below: String(err) printed the browser's own
      // «TypeError: Failed to fetch» under the row whenever the request died
      // before the server answered.
      setRowErrors((e) => ({ ...e, [offerID]: errorText(err) }));
    },
  });

  // Keyed by the OFFER, not the selection: the error belongs under the row
  // the user clicked, and the selection id is gone as soon as it succeeds.
  const unselect = useMutation({
    mutationFn: async ({ selectionID }: { selectionID: number; offerID: number }) =>
      unwrap(await api.DELETE("/api/v1/cashback/selections/{id}", { params: { path: { id: selectionID } } })),
    onSuccess: (_, { offerID }) => {
      setRowErrors((e) => ({ ...e, [offerID]: "" }));
      invalidate();
    },
    onError: (err, { offerID }) => {
      setRowErrors((e) => ({ ...e, [offerID]: errorText(err) }));
    },
  });

  const removePeriod = useMutation({
    mutationFn: async () =>
      unwrap(await api.DELETE("/api/v1/cashback/offer-periods/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["overview"] });
      // Keep the month picker's dots honest — this month may have lost its
      // only period.
      qc.invalidateQueries({ queryKey: ["periods"] });
      navigate("/");
    },
  });

  if (period.isPending || helper.isPending) return <Spinner />;
  if (period.isError) return <ErrMsg error={period.error} />;
  if (helper.isError) return <ErrMsg error={helper.error} />;

  const p = period.data;
  const h = helper.data;
  const slotsFull = h.max_categories != null && h.slots_used >= h.max_categories;
  // No other month recorded: the screen explains itself this one time.
  const firstMonth = periods.data != null && periods.data.every((o) => o.id === id || o.offer_count === 0);
  const empty = (p.offers ?? []).length === 0;
  const recordedIDs = new Set((p.offers ?? []).map((o) => o.bank_category_id));
  const collisionCount = (h.rows ?? []).filter((r) => (r.collisions ?? []).length > 0).length;

  const bankColor = (banks.data ?? []).find((b) => b.id === p.bank_id)?.color_hex ?? null;
  // Emoji for a menu row: its catalog row's (override→canonical resolved
  // server-side), else the canonical's, else none.
  const offerEmoji = (offer: CategoryOffer) =>
    (bankCats.data ?? []).find((r) => r.id === offer.bank_category_id)?.emoji ??
    (categories.data ?? []).find((c) => c.id === offer.canonical_category_id)?.emoji ??
    null;

  const client = (clients.data ?? []).find((c) => c.id === p.bank_client_id);
  const tierInfo = client?.program_tier_id != null ? tierMap.data?.get(client.program_tier_id) : undefined;
  // The currency and the re-pick rule are the bank's: a client without a
  // tariff has them too.
  const program = tierInfo?.program ?? [...(tierMap.data?.values() ?? [])].find((t) => t.program.bank_id === p.bank_id)?.program;
  // A granted row is outside the monthly choice and pays in the program's own.
  const currency = p.currency_kind ?? program?.currency_kind;
  const bonusCurrency = program?.currency_kind;
  // 2j: a one-shot bank fixes the selection at the first confirm — later
  // edits are real only if the bank's app already shows them, so a toggle
  // asks first. Re-pick banks never see the sheet.
  const oneShotLocked = program?.mid_period_add === "locked_after_first" && h.slots_used > 0;
  const runToggle = (offer: CategoryOffer) =>
    offer.selection_id != null
      ? unselect.mutate({ selectionID: offer.selection_id, offerID: offer.id })
      : select.mutate(offer.id);
  const requestToggle = (offer: CategoryOffer) => {
    if (oneShotLocked && offer.kind === "regular") {
      setConfirmOffer(offer);
      return;
    }
    // Unmarking is the only irreversible gesture on this screen: the row
    // stays, the record that the bank paid on it does not, and there is no
    // undo. The prompt restates what the screen is, too — a mirror, so
    // unmarking here unpicks nothing in the bank.
    if (
      offer.selection_id != null &&
      !window.confirm(`Снять отметку с «${offer.raw_title}»? В банке выбор останется — здесь только запись.`)
    ) {
      return;
    }
    runToggle(offer);
  };
  // The client's plastics — any of them pays with this period's selection.
  const clientCards = (cards.data ?? []).filter((c) => c.bank_client_id === p.bank_client_id);
  // This client's партнёрки, plus the bank-wide ones of the same bank.
  const clientPartners = (partnerOffers.data ?? []).filter(
    (o) => o.bank_client_id === p.bank_client_id || (o.bank_client_id == null && o.bank_id === p.bank_id),
  );

  return (
    <>
      <div className="flex items-center gap-2.5">
        <BackButton small />
        {/* 18b: the card below leads with the bank, so the header names the
            month instead of saying the bank twice. A quarter (МКБ) has no
            single month word — those keep the range they always had. */}
        <h1 className="min-w-0 flex-1 truncate text-lg font-extrabold tracking-tight">
          {p.period_start.slice(0, 7) === p.period_end.slice(0, 7) ? `Категории на ${monthNameOf(p.period_start)}` : "Категории"}
        </h1>
      </div>

      {/* 15b over 15a: the bank's colour enters as a border and a soft glow
          rather than a full fill, so the card does not argue with the
          мята/сирень/золото legend the rows below rely on. */}
      <Card
        className="p-4"
        // ⚠️ 15b asks for a glow «из угла», and an inset shadow cannot do
        // that: it lights all four edges at once, which on a ~110px card
        // is a haze over the whole surface with the text sitting in it. A
        // radial from the logo's corner is the drawn thing — one light
        // source, most of the card left alone.
        style={
          bankColor
            ? {
                borderColor: `${bankColor}44`,
                backgroundImage: `radial-gradient(115% 85% at 0% 0%, ${bankColor}22, transparent 62%)`,
              }
            : undefined
        }
      >
        <div className="flex items-start justify-between gap-3">
          <div className="flex min-w-0 items-center gap-2.5">
            <BankBadge name={p.bank_name} size={34} color={bankColor} />
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
                <p className="max-w-full truncate text-[16px] leading-tight font-extrabold tracking-tight">{p.bank_name}</p>
                <HolderChip label={client?.label} />
              </div>
              {/* The tier is a fact, not the headline: it changes once a
                  year, and the bank is what has to be recognised. */}
              <div className="mt-0.5 flex items-center gap-1 text-[11px] font-semibold">
                {tierInfo ? (
                  <p className="line-clamp-2 text-tx3">{tierInfo.tier.name}</p>
                ) : (
                  client &&
                  program && (
                    <button type="button" onClick={() => setEditingBank(true)} className="text-accl">
                      Указать тариф
                    </button>
                  )
                )}
                <button
                  type="button"
                  className="-my-2 -ml-1 flex-none p-2 text-[13px] text-tx4"
                  title="Чья карта и тариф"
                  aria-expanded={editingBank}
                  onClick={() => setEditingBank(!editingBank)}
                >
                  ✎
                </button>
              </div>
            </div>
          </div>
          <div className="flex-none text-right">
            {/* The limit is the tariff's: without one there is none to show. */}
            {tierInfo && (
              <>
                <p className="text-[9.5px] font-bold tracking-[.1em] text-tx4 uppercase">Лимит</p>
                <p className="mt-1 text-lg font-extrabold whitespace-nowrap">
                  {tierInfo.tier.cap_value ? groupDigits(tierInfo.tier.cap_value) : "—"}
                  {currency === "rub" ? " ₽" : ""}
                </p>
              </>
            )}
            {/* «рубли» is gone: ₽ in the limit already says it. Only a
                points programme needs the word, and it says which points. */}
            {currency === "points" && (
              <span className="mt-1 inline-flex rounded-lg bg-pts/15 px-1.5 py-0.5 text-[10px] font-bold text-pts">
                {currencyBadge(currency, program?.points_label ?? undefined)}
              </span>
            )}
          </div>
        </div>
        {/* Разнородные факты — дискретными чипами (ТУР 19): each plastic is
            its own chip and they wrap, rather than one line that truncates.
            With no cards and no warning there is no row and no divider. */}
        {(clientCards.length > 0 || program?.mid_period_add === "locked_after_first") && (
          <div className="mt-3 flex flex-wrap items-center gap-1.5 border-t border-brd/70 pt-2.5">
            {clientCards.map((c) => (
              <span key={c.id} className="rounded-lg bg-inset px-2 py-1 font-mono text-[11px] font-semibold text-tx2">
                ··{String(c.last_4_digits).padStart(4, "0")}
              </span>
            ))}
            {/* 17a: the one-shot warning belongs BEFORE the tap, not in the
                sheet that follows it. Banks that allow a free change say
                nothing — there is nothing to warn about. */}
            {program?.mid_period_add === "locked_after_first" && (
              <span className={`flex items-center gap-1 text-[10.5px] font-semibold text-tx4 ${clientCards.length > 0 ? "ml-auto" : ""}`}>
                <span aria-hidden>🔒</span>
                выбор до конца периода
              </span>
            )}
          </div>
        )}
        {program?.currency_choice && (
          <CurrencyPicker periodID={id} value={currency === "rub" ? "rub" : "points"} recorded={!empty} />
        )}
        {currency !== "rub" && <PointsLine bank={p.bank_name} className="mt-3 border-t border-brd/70 pt-2.5" />}
        {editingBank && client && (
          <ClientEditForm
            client={{
              bank_client_id: client.id,
              bank_id: p.bank_id,
              bank_name: p.bank_name,
              holder_label: client.label,
              cards: clientCards.map((c) => ({ card_id: c.id, last_4_digits: c.last_4_digits })),
            }}
            deletable={false}
            onDone={() => setEditingBank(false)}
          />
        )}
      </Card>

      {/* 16a: dates, evidence and the slot counter on one line — the screens
          are a chip here instead of a strip that cost the list ~90px. */}
      <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
        {/* The word «Категории» is in the header now, so the row is the dates
            alone — with it, the line wrapped at 375pt once the screens chip
            joined the slot counter. A quarter (МКБ) is the case the header
            cannot name, and the dates here are what answer it. */}
        <span className="text-[13px] font-bold whitespace-nowrap">{fmtRange(p.period_start, p.period_end)}</span>
        <span className="flex flex-none items-center gap-2 has-[form]:shrink has-[form]:flex-wrap has-[form]:justify-end">
          <ScreenshotsChip periodID={id} attachmentIDs={p.attachment_ids ?? []} />
          <SlotsEditor periodID={id} used={h.slots_used} max={h.max_categories} override={h.max_categories_override} onError={setSlotsError} />
        </span>
      </div>
      <ErrMsg error={slotsError} />

      <div className="space-y-1.5 empty:hidden">
        {empty && !firstMonth && !periods.isPending && (
          <p className="rounded-xl border border-brd bg-srf px-3 py-4 text-center text-sm font-medium text-tx3">
            Пока ничего не добавлено.
          </p>
        )}
        {(p.offers ?? []).map((offer) => {
          const hrow = helperByOffer.get(offer.id);
          const selected = offer.selection_id != null;
          // super | special are both granted bonuses: gold card, no slot, and
          // never blocked by a full menu (super ranks in lookup, special is
          // display-only — the difference lives on the lookup/overview side).
          const isBonus = offer.kind !== "regular";
          // Canonical-less is only a data gap on a custom catalog row: seeded
          // rows without a canonical (Альфа-Тревел, канальные…) are
          // deliberately so (2026-07-21). A барабан ranks
          // like a regular row, so it warns like one (2026-07-30 — three
          // unmapped барабаны went missing from «Категории» in silence);
          // спец never ranks, so it never nags.
          const unmapped =
            offer.kind !== "special" &&
            offer.canonical_category_id == null &&
            (bankCats.data ?? []).some((r) => r.id === offer.bank_category_id && r.is_custom);
          const blocked = !selected && !isBonus && slotsFull;
          const canonTitle = (categories.data ?? []).find((c) => c.id === offer.canonical_category_id)?.title_ru;
          const expanded = expandedID === String(offer.id);
          const toggleExpanded = () => setExpandedID(expanded ? "" : String(offer.id));
          if (isBonus) {
            return (
              <div key={offer.id} className="rounded-xl border border-dashed border-gold/30 bg-gold/5 px-3 py-2.5">
                <div className="flex items-center gap-2.5">
                  {/* The star is the toggle (2d: «кнопки исчезли») — filled
                      when the grant is marked, outlined when not. */}
                  <button
                    type="button"
                    disabled={select.isPending || unselect.isPending}
                    title={selected ? "Снять отметку" : "Отметить — банк начислил этот бонус"}
                    onClick={() => requestToggle(offer)}
                    className={`flex h-[21px] w-[21px] flex-none items-center justify-center rounded-md text-[11px] font-extrabold ${
                      selected ? "bg-gold/25 text-gold" : "border border-gold/40 text-gold/50"
                    }`}
                  >
                    ★
                  </button>
                  <button type="button" aria-expanded={expanded} className="-my-2.5 flex min-w-0 flex-1 items-center gap-2.5 py-2.5 text-left" onClick={toggleExpanded}>
                    <div className="min-w-0 flex-1">
                      <p className="text-[12.5px] font-semibold text-gold">
                        {offerEmoji(offer) && <span className="mr-1">{offerEmoji(offer)}</span>}
                        {offer.raw_title} · {offer.kind === "super" ? "барабан" : "спец"}
                      </p>
                      {offer.notes && <p className="mt-0.5 text-[10.5px] leading-snug font-medium text-tx3">{offer.notes}</p>}
                      <p className="text-[9.5px] font-medium text-tx4">
                        выдано банком сверх выбранных
                        {offer.cap_value && ` · до ${groupDigits(offer.cap_value)} ${bonusCurrency === "points" ? "баллов" : "₽"}`}
                      </p>
                      {offer.min_amount && <p className="text-[9.5px] font-medium text-tx4">покупка {leastPurchase(offer)}</p>}
                      {unmapped && (
                        <p className="mt-0.5 flex items-center gap-1.5 text-[9.5px] font-semibold text-warn">
                          <span className="h-[5px] w-[5px] rounded-full bg-warn" />
                          не связана с общей категорией, поэтому не сравнивается с другими банками
                        </p>
                      )}
                    </div>
                    <Pct percent={offer.percent} currency={bonusCurrency} className="text-[14px]" />
                    <Chevron open={expanded} />
                  </button>
                  <button type="button" className="px-1 text-tx4" onClick={() => setEditingID(editingID === offer.id ? null : offer.id)} title="Редактировать">
                    ✎
                  </button>
                </div>
                {/* Bonus rows skip the slot check but NOT invariant 2, so
                    «Отметить» on a period that isn't today is rejected like
                    any other row — without this the refusal was invisible. */}
                {rowErrors[offer.id] && (
                  <p className="mt-1.5 ml-8 rounded-lg bg-warn/10 px-2 py-1 text-[10.5px] font-medium text-warn">{rowErrors[offer.id]}</p>
                )}
                {expanded && <OfferDetails offer={offer} neighbors={[]} />}
                {editingID === offer.id && (
                  <EditOfferForm offer={offer} categories={categories.data ?? []} bankID={p.bank_id} bankName={p.bank_name} bankColor={bankColor} onDone={() => setEditingID(null)} />
                )}
              </div>
            );
          }
          return (
            <div
              key={offer.id}
              className={`rounded-xl border px-3 py-2.5 ${
                blocked ? "border-brd2 bg-srf/45 opacity-65" : selected ? "border-brd bg-srf" : "border-brd2 bg-transparent"
              }`}
            >
              <div className="flex items-center gap-2.5">
                {/* The dot IS the switch (2d): tap records / removes the
                    selection made in the bank app — a mirror, not a plan. */}
                <button
                  type="button"
                  disabled={select.isPending || unselect.isPending || (!selected && blocked)}
                  title={
                    !selected && blocked
                      ? "Выбрано уже максимум"
                      : selected
                        ? "Снять отметку"
                        : "Отметить — выбрано в банке"
                  }
                  onClick={() => requestToggle(offer)}
                >
                  <CheckDot checked={selected} />
                </button>
                {/* The name, the percent and the chevron unfold the row
                    together, over its full height. */}
                <button
                  type="button"
                  aria-expanded={expanded}
                  className="-my-2.5 flex min-w-0 flex-1 items-center gap-2.5 py-2.5 text-left"
                  onClick={toggleExpanded}
                >
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-[13px] font-semibold">
                      {offerEmoji(offer) && <span className="mr-1">{offerEmoji(offer)}</span>}
                      {offer.raw_title}
                    </p>
                    {offer.notes && <p className="mt-0.5 text-[10.5px] leading-snug font-medium text-tx3">{offer.notes}</p>}
                    {blocked && <p className="mt-0.5 text-[9.5px] font-medium text-tx4">выбрано {h.slots_used} из {h.max_categories}, больше в этом месяце нельзя</p>}
                    {selected && offer.selected_at && (
                      <p className="mt-0.5 text-[9.5px] font-medium text-tx4">выбрано {dayWords(isoDate(new Date(offer.selected_at)))}</p>
                    )}
                    {offer.min_amount && <p className="mt-0.5 text-[9.5px] font-medium text-tx4">покупка {leastPurchase(offer)}</p>}
                    {offer.cap_value && (
                      <p className="mt-0.5 text-[9.5px] font-medium text-tx4">кешбэк до {groupDigits(offer.cap_value)} {currency === "points" ? "баллов" : "₽"}</p>
                    )}
                  </div>
                  <Pct percent={offer.percent} currency={currency} className="text-[14px]" />
                  <Chevron open={expanded} />
                </button>
                <button type="button" className="-my-2.5 -mr-3 py-2.5 pr-4 pl-1 text-tx4" onClick={() => setEditingID(editingID === offer.id ? null : offer.id)} title="Редактировать">
                  ✎
                </button>
              </div>
              {rowErrors[offer.id] && <p className="mt-1.5 ml-8 rounded-lg bg-warn/10 px-2 py-1 text-[10.5px] font-medium text-warn">{rowErrors[offer.id]}</p>}
              {/* Collision + neighbor comparison unfold on tap (2d
                  «развёрнуто тапом»). */}
              {expanded && <OfferDetails offer={offer} title={canonTitle} neighbors={neighborRows(hrow)} />}
              {editingID === offer.id && (
                <EditOfferForm offer={offer} categories={categories.data ?? []} bankID={p.bank_id} bankName={p.bank_name} bankColor={bankColor} onDone={() => setEditingID(null)} />
              )}
            </div>
          );
        })}
      </div>

      {/* With the bank's limit reached there is normally nothing left to add. */}
      {slotsFull && !adding ? (
        <button type="button" className="px-0.5 py-1 text-[12px] font-semibold text-accl" onClick={() => setAdding(true)}>
          Добавить ещё категорию
        </button>
      ) : (
        <BankCategoryList
          rows={(bankCats.data ?? []).filter((c) => !recordedIDs.has(c.id))}
          hint={empty && firstMonth}
          period={{ id, bank_id: p.bank_id, bank_name: p.bank_name }}
          bankColor={bankColor}
          full={slotsFull}
          backfill={backfill}
          onSelectError={(offerID, err) => setRowErrors((e) => ({ ...e, [offerID]: errorText(err) }))}
        />
      )}

      <div className="sticky bottom-[calc(max(env(safe-area-inset-bottom),10px)+70px)] z-10 flex items-center gap-2.5 rounded-2xl border border-brd2 bg-srf2/95 px-3.5 py-2.5 backdrop-blur">
        <span className="text-[11px] font-bold text-accl">
          Выбрано {h.slots_used}
          {h.max_categories != null && h.slots_used < h.max_categories && `, можно ещё ${h.max_categories - h.slots_used}`}
        </span>
        {collisionCount > 0 && (
          <>
            <span className="h-3.5 w-px bg-brd" />
            <span className="text-[11px] font-semibold text-gold">
              {collisionCount} совпаден{collisionCount === 1 ? "ие" : collisionCount < 5 ? "ия" : "ий"}
            </span>
          </>
        )}
        <span className="flex-1" />
        <Btn className="!px-4 !py-1.5 text-xs" onClick={goBack}>
          Готово
        </Btn>
      </div>

      <p className="px-0.5 text-[10px] leading-snug font-medium text-tx4">
        Отметки фиксируют выбор, уже сделанный в приложении банка.
        {backfill && " Период не покрывает сегодня — отметки запишутся задним числом."}
      </p>

      <div data-sid="CB-03.e">
        <div className="flex items-baseline justify-between px-0.5">
          <span className="text-[13px] font-bold">Партнёрки</span>
          <button
            type="button"
            className="text-[10.5px] font-semibold text-tx4"
            onClick={() => navigate(`/partners/new?client=${p.bank_client_id}`)}
          >
            + партнёрка
          </button>
        </div>
        {clientPartners.length > 0 ? (
          <PartnerChips offers={clientPartners} onOpen={setPartnerID} />
        ) : null}
      </div>

      <div className="pt-1 text-right">
        <Btn
          variant="danger"
          onClick={() => {
            if (window.confirm("Удалить эту запись целиком, со всеми категориями и выбором?")) removePeriod.mutate();
          }}
          disabled={removePeriod.isPending}
        >
          Удалить запись
        </Btn>
      </div>

      {partnerID != null && <PartnerSheet id={partnerID} onClose={() => setPartnerID(null)} />}

      {/* 2j: the one-shot confirmation. Cancel changes nothing. */}
      {confirmOffer && (
        <Sheet onClose={() => setConfirmOffer(null)} sid="CB-03.f" title="Выбор в банке уже зафиксирован">
          <div className="space-y-3 pb-1">
            <p className="text-[12.5px] leading-snug font-medium text-tx2">
              Этот банк не даёт менять выбор до конца периода. Здесь — зеркало банка: меняй, только если в приложении банка уже так.
            </p>
            <div className="flex items-center gap-2.5 rounded-xl border border-brd bg-srf2 px-3 py-2.5">
              <span className="w-[21px] flex-none text-center text-base leading-none">{offerEmoji(confirmOffer) || FALLBACK_EMOJI}</span>
              <span className="min-w-0 flex-1 truncate text-[13px] font-semibold">{confirmOffer.raw_title}</span>
              <Pct percent={confirmOffer.percent} currency={currency} className="text-[14px]" />
            </div>
            <div className="flex flex-col gap-2">
              <Btn
                onClick={() => {
                  const offer = confirmOffer;
                  setConfirmOffer(null);
                  runToggle(offer);
                }}
              >
                В банке уже так — записать
              </Btn>
              <Btn variant="ghost" onClick={() => setConfirmOffer(null)}>
                Отмена
              </Btn>
            </div>
          </div>
        </Sheet>
      )}
    </>
  );
}
