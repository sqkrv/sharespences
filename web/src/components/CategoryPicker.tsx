import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type BankCategory } from "../api/client";
import { useBankCategories, useCategories } from "../hooks";
import { BankBadge, Badge, Btn, Chevron, ErrMsg, Field, Input, Select } from "./ui";
import { FALLBACK_EMOJI, maskEmoji, normalizeTitle } from "../lib";

// What a pick means for the entry form: the snapshot title, the canonical
// mapping and the kind hint. bankCategoryID is absent only after the picked
// custom row was deleted: the title stays as a suggestion, and the form
// cannot be submitted until a row is picked again (00039).
export type PickedCategory = {
  bankCategoryID?: number;
  title: string;
  canonicalID?: number | null;
  kind?: "regular" | "super" | "special";
  emoji?: string | null;
};

// A touch screen, where focusing a field costs a keyboard and a reflow.
const coarsePointer = typeof matchMedia === "function" && matchMedia("(hover: none) and (pointer: coarse)").matches;

function pickFromBankCategory(r: BankCategory): PickedCategory {
  return {
    bankCategoryID: r.id,
    title: r.title,
    canonicalID: r.canonical_category_id ?? null,
    kind: r.kind as PickedCategory["kind"],
    emoji: r.emoji ?? null,
  };
}

// Rows carry the bank's own names only: they are matched against the bank's
// app here, and what a row is compared as is said on CB-03.
// Searchable popover select over the bank's category catalog (seeded from
// the knowledge base), with an inline «добавить свою» escape hatch for
// categories the bank introduced before the base learned them. Banks
// without a catalog fall back to the global canonical list.
export function CategoryPicker({
  bankID,
  bankName,
  bankColor,
  periodID,
  value,
  suggestTitle,
  suggestCanonicalID = null,
  rememberNew = false,
  onChange,
}: {
  bankID: number;
  bankName: string;
  bankColor?: string | null;
  periodID?: number; // enables the alias pre-suggestion in the custom form
  value: PickedCategory | null;
  // A title read off a screenshot that matched no catalog row.
  suggestTitle?: string;
  // The common category that title was linked to, for the form to start from.
  suggestCanonicalID?: number | null;
  // The form saves such a title as the user's own category by itself, so the
  // picker is only for replacing it with one the bank already has. Without
  // this, opening prefills the search with the title and «Добавить «X»» is
  // one tap: every recorded row cites a catalog row (00039).
  rememberNew?: boolean;
  onChange: (v: PickedCategory) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<BankCategory | null>(null);
  // ⚠️ Everything below is about one iOS behaviour (reports 2026-09-08/09):
  // a tap that opens the add form was closing the whole popover instead.
  // The synthesized mouse events arrive after touchend, carrying the blur
  // that dismisses the keyboard; the page reflows in between, so mousedown
  // and click hit-test at a point that is no longer over the button — the
  // outside-tap handler fires for a tap that was inside, and the click can
  // land on the trigger above and toggle the popover shut. Three guards:
  // the form's state flips on pointerup (before any of that), a ref says
  // «a form is open» to both closers, and the search field does not raise
  // a keyboard on touch, so there is nothing to dismiss in the first place.
  const formOpen = useRef(false);
  useEffect(() => {
    formOpen.current = adding || editing != null;
  }, [adding, editing]);
  const openAdd = () => {
    formOpen.current = true;
    setEditing(null);
    setAdding(true);
  };
  const openEdit = (r: BankCategory) => {
    formOpen.current = true;
    setAdding(false);
    setEditing(r);
  };
  const ref = useRef<HTMLDivElement>(null);
  const bankCats = useBankCategories(bankID);
  const categories = useCategories();
  const qc = useQueryClient();
  // Fallback mode: the bank has no catalog at all, so the canonical list
  // stands in for one. Picking from it creates the bank's row.
  const adopt = useMutation({
    mutationFn: async (c: { id: number; title_ru: string; emoji?: string | null }) =>
      unwrap(
        await api.POST("/api/v1/cashback/bank-categories", {
          body: { bank_id: bankID, title: c.title_ru, kind: "regular", canonical_category_id: c.id },
        }),
      ),
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ["bank-categories", bankID] });
      pick(pickFromBankCategory(r));
    },
  });
  // Deleting a row that is currently picked keeps its title minus the FK, so
  // the entry form does not cite a row that is gone; the trigger shows it as
  // «нет в списке банка».
  const remove = useMutation({
    mutationFn: async (r: BankCategory) =>
      unwrap(await api.DELETE("/api/v1/cashback/bank-categories/{id}", { params: { path: { id: r.id } } })),
    onSuccess: (_d, r) => {
      qc.invalidateQueries({ queryKey: ["bank-categories", bankID] });
      if (value?.bankCategoryID === r.id) {
        onChange({ title: value.title, canonicalID: value.canonicalID, emoji: value.emoji });
      }
    },
  });

  // ⚠️ pointerdown, NOT mousedown (iOS report 2026-09-08: tapping «Добавить
  // свою категорию» closed the popover instead of opening the form). On a
  // touch device the mouse events are synthesized after touchend, and the
  // blur they carry dismisses the keyboard the search field opened — the
  // layout reflows, and the synthesized mousedown hit-tests at coordinates
  // that are no longer over the button, so «outside» fired on a tap that
  // was inside. pointerdown lands first, at the element actually touched.
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      // A form with typed input is never dismissed by a stray tap.
      if (formOpen.current) return;
      if (!ref.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      // The form goes with the popover: left open behind it, formOpen would
      // make the trigger ignore every click and the picker never reopen.
      setOpen(false);
      setAdding(false);
      setEditing(null);
    };
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const catalog = bankCats.data ?? [];
  const fallbackMode = bankCats.isSuccess && catalog.length === 0;
  const nq = normalizeTitle(query);

  const rows = useMemo(
    () =>
      catalog.filter(
        (r) =>
          nq === "" ||
          normalizeTitle(r.title).includes(nq) ||
          (r.other_spelling != null && normalizeTitle(r.other_spelling).includes(nq)) ||
          (r.canonical_title_ru != null && normalizeTitle(r.canonical_title_ru).includes(nq)),
      ),
    [catalog, nq],
  );
  const fallbackRows = useMemo(
    () => (categories.data ?? []).filter((c) => nq === "" || normalizeTitle(c.title_ru).includes(nq)),
    [categories.data, nq],
  );

  // Only a value that cites a catalog row counts as picked.
  const picked = value?.bankCategoryID != null ? value : null;
  const missingTitle = (value?.title ?? suggestTitle ?? "").trim();

  const pick = (v: PickedCategory) => {
    onChange(v);
    setOpen(false);
    setQuery("");
    setAdding(false);
  };

  return (
    <div
      ref={ref}
      data-sid="W-02"
      className="relative"
      // The picker sits inside the row's own form, where Enter in any of its
      // fields would save and close that row.
      onKeyDown={(e) => {
        if (e.key === "Enter" && e.target instanceof HTMLInputElement) e.preventDefault();
      }}
    >
      <button
        type="button"
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => {
          // A click here while the form is open is the mis-targeted tail of
          // the tap that opened it, never an intent to close.
          if (formOpen.current) return;
          if (!open && !picked && missingTitle && !rememberNew) setQuery(missingTitle);
          setOpen(!open);
        }}
        className="flex h-11 w-full items-center gap-2 rounded-xl border border-brd2 bg-srf2 px-3 text-left leading-tight text-sm font-medium text-tx focus:border-acc focus:outline-none"
      >
        {picked ? (
          <>
            <span className="flex-none">{picked.emoji ?? FALLBACK_EMOJI}</span>
            <span className="min-w-0 flex-1 truncate">{picked.title}</span>
          </>
        ) : missingTitle ? (
          <>
            <span className="flex-none">{FALLBACK_EMOJI}</span>
            {/* On its own line: in CB-02's narrow row a long title truncated
                the one thing that says why the draft cannot be saved. */}
            <span className="min-w-0 flex-1">
              <span className={`block truncate ${rememberNew ? "" : "text-tx3"}`}>{missingTitle}</span>
              {rememberNew ? (
                <span className="block text-[10px] font-bold text-accl">новая, запомним её</span>
              ) : (
                <span className="block text-[10px] font-bold text-warn">нет в списке банка</span>
              )}
            </span>
          </>
        ) : (
          <span className="flex-1 text-tx4">Выбери категорию…</span>
        )}
        <Chevron open={open} />
      </button>

      {open && (
        <div className="absolute left-0 right-0 top-full z-30 mt-2 rounded-2xl border border-brd bg-srf p-3 shadow-[0_14px_40px_-12px_rgba(0,0,0,.55)]">
          <div className="mb-2 flex items-center gap-2">
            <BankBadge name={bankName} size={24} color={bankColor} />
            <span className="min-w-0 flex-1 truncate text-[11px] font-bold">{bankName}</span>
            <span className="text-[9.5px] font-medium text-tx4">
              {fallbackMode ? "общие категории" : "категории банка"}
            </span>
          </div>

          {adding || editing ? (
            <CustomRowForm
              bankID={bankID}
              periodID={periodID}
              initialTitle={query.trim() || (rememberNew && !picked ? missingTitle : "")}
              initialCanonicalID={rememberNew && !picked ? suggestCanonicalID : null}
              editing={editing}
              onCancel={() => {
                setAdding(false);
                setEditing(null);
              }}
              onSaved={(r) => {
                setEditing(null);
                pick(pickFromBankCategory(r));
              }}
            />
          ) : (
            <>
              <Input
                autoFocus={!coarsePointer}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Поиск…"
                className="!py-2"
              />
              <div className="mt-2 max-h-72 space-y-0.5 overflow-y-auto">
                {bankCats.isPending && <p className="px-2 py-3 text-center text-xs font-medium text-tx4">Загрузка…</p>}
                {!fallbackMode &&
                  rows.map((r) => {
                    const selected = value?.bankCategoryID === r.id;
                    // Canonical-less catalog rows (Альфа-Тревел, канальные…)
                    // are deliberate — ordinary categories without a
                    // cross-bank identity, no warning (2026-07-21).
                    return (
                      // A row of one's own gets its two actions beside the
                      // pick, not inside it — a button cannot nest buttons,
                      // and only these rows are the caller's to change.
                      <div
                        key={r.id}
                        className={`flex items-center rounded-[10px] ${selected ? "grad-acc text-white" : "hover:bg-srf2"}`}
                      >
                        <button
                          type="button"
                          onClick={() => pick(pickFromBankCategory(r))}
                          className={`flex min-w-0 flex-1 items-center gap-2 px-2 py-2 text-left ${
                            selected ? "font-bold text-white" : "font-semibold text-tx2"
                          }`}
                        >
                          <span className="flex-none text-[15px]">{r.emoji ?? FALLBACK_EMOJI}</span>
                          <span className="min-w-0 flex-1">
                            {/* ✎ and ✕ take most of a narrow popover, so a
                                custom row wraps and drops its badge below. */}
                            <span className={`block text-[13px] ${r.is_custom ? "break-words" : "truncate"}`}>{r.title}</span>
                            {r.is_custom && <Badge tone="slate">своя</Badge>}
                          </span>
                          {r.kind !== "regular" && <Badge tone="amber">{r.kind === "super" ? "барабан" : "спец"}</Badge>}
                        </button>
                        {r.is_custom && (
                          <span className="flex flex-none items-center gap-1 pr-1">
                            <button
                              type="button"
                              aria-label={`Изменить «${r.title}»`}
                              onPointerUp={() => openEdit(r)}
                              onTouchEnd={(e) => e.preventDefault()}
                              onClick={() => openEdit(r)}
                              className={`rounded-md px-2 py-2 text-[13px] ${selected ? "text-white/80 hover:text-white" : "text-tx4 hover:text-tx2"}`}
                            >
                              ✎
                            </button>
                            <button
                              type="button"
                              aria-label={`Удалить «${r.title}»`}
                              disabled={remove.isPending}
                              onClick={() => {
                                if (
                                  !window.confirm(
                                    `Удалить «${r.title}» из категорий ${bankName}? Если она записана в каком-то месяце, удалить не получится — переименуй её.`,
                                  )
                                )
                                  return;
                                remove.mutate(r);
                              }}
                              className={`rounded-md px-2 py-2 text-[13px] ${selected ? "text-white/80 hover:text-white" : "text-tx4 hover:text-warn"}`}
                            >
                              ✕
                            </button>
                          </span>
                        )}
                      </div>
                    );
                  })}
                {fallbackMode &&
                  fallbackRows.map((c) => {
                    const selected = value?.bankCategoryID == null && value?.canonicalID === c.id;
                    return (
                      <button
                        key={c.id}
                        type="button"
                        // A bank the base has no catalog for still needs one:
                        // picking here starts it, with the canonical's own
                        // title, rather than recording a row that cites
                        // nothing (00039).
                        disabled={adopt.isPending}
                        onClick={() => adopt.mutate(c)}
                        className={`flex w-full items-center gap-2 rounded-[10px] px-2 py-2 text-left ${
                          selected ? "grad-acc font-bold text-white" : "font-semibold text-tx2 hover:bg-srf2"
                        }`}
                      >
                        <span className="flex-none text-[15px]">{c.emoji ?? FALLBACK_EMOJI}</span>
                        <span className="min-w-0 flex-1 truncate text-[13px]">{c.title_ru}</span>
                      </button>
                    );
                  })}
                {!bankCats.isPending && (fallbackMode ? fallbackRows : rows).length === 0 && (
                  <p className="px-2 py-3 text-center text-xs font-medium text-tx4">Ничего не найдено</p>
                )}
              </div>
              <button
                type="button"
                onPointerUp={openAdd}
                // Cancels the synthesized mouse tail outright: pointerup has
                // already opened the form, and the mousedown/click that
                // would follow are the events landing in the wrong place.
                onTouchEnd={(e) => e.preventDefault()}
                onClick={openAdd}
                className="mt-2 flex w-full items-center gap-2 rounded-[10px] border border-dashed border-dash px-2 py-2 text-left text-[12.5px] font-semibold text-tx3 hover:bg-srf2"
              >
                <span className="text-tx4">＋</span>
                {query.trim() && (fallbackMode ? fallbackRows : rows).length === 0
                  ? `Добавить «${query.trim()}»`
                  : rememberNew && !picked && missingTitle
                    ? `Изменить «${missingTitle}»`
                    : "Добавить свою категорию"}
              </button>
              <ErrMsg error={remove.error ?? adopt.error} />
            </>
          )}
        </div>
      )}
    </div>
  );
}

// The escape hatch: the bank shows a category the base doesn't know yet.
// Creates a bank_category row (is_custom) visible to its author alone; the
// canonical mapping is optional — an unmapped row keeps the «не попадёт в
// „Какой картой?"» warning downstream. The canonical list itself is
// seed-managed and read-only: a category the taxonomy lacks is recorded
// without one. With `editing` set the same form edits that row instead —
// one form, because the fields and their rules are identical.
function CustomRowForm({
  bankID,
  periodID,
  initialTitle,
  initialCanonicalID = null,
  editing,
  onCancel,
  onSaved,
}: {
  bankID: number;
  periodID?: number;
  initialTitle: string;
  initialCanonicalID?: number | null;
  editing: BankCategory | null;
  onCancel: () => void;
  onSaved: (r: BankCategory) => void;
}) {
  const qc = useQueryClient();
  const categories = useCategories();
  const [title, setTitle] = useState(editing?.title ?? initialTitle.trim());
  const [emoji, setEmoji] = useState(editing?.emoji ?? "");
  const [canonicalID, setCanonicalID] = useState(String(editing?.canonical_category_id ?? initialCanonicalID ?? ""));
  // An edit never asks the alias table what it thinks the title means: the
  // mapping on screen is the one the row already has.
  const [canonicalTouched, setCanonicalTouched] = useState(editing != null);

  // Debounced alias pre-suggestion (S1) — a typed title the alias table
  // already knows pre-fills the canonical select.
  useEffect(() => {
    if (periodID == null || title.trim() === "" || canonicalTouched) return;
    const t = setTimeout(async () => {
      try {
        const res = unwrap(
          await api.GET("/api/v1/cashback/alias-suggestion", {
            params: { query: { offer_period_id: periodID, raw_title: title } },
          }),
        );
        if (res.suggestion) setCanonicalID(String(res.suggestion.id));
      } catch {
        // suggestion is best-effort; entry must never block on it
      }
    }, 400);
    return () => clearTimeout(t);
  }, [title, periodID, canonicalTouched]);

  const save = useMutation({
    mutationFn: async () => {
      const catID = canonicalID ? Number(canonicalID) : undefined;
      const fields = {
        title: title.trim(),
        ...(catID != null ? { canonical_category_id: catID } : {}),
        ...(emoji.trim() ? { emoji: emoji.trim() } : {}),
      };
      if (editing) {
        return unwrap(
          await api.PATCH("/api/v1/cashback/bank-categories/{id}", { params: { path: { id: editing.id } }, body: fields }),
        );
      }
      // Catalog rows are always kind=regular — canonical-less ones are
      // ordinary categories without a cross-bank identity, not «спец»
      // (2026-07-21; special is for granted bonus mechanics).
      return unwrap(await api.POST("/api/v1/cashback/bank-categories", { body: { bank_id: bankID, kind: "regular", ...fields } }));
    },
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ["bank-categories", bankID] });
      // Recorded menus follow an edited row's title and mapping.
      if (editing) {
        for (const key of ["period", "helper", "overview", "lookup", "mcc-board", "chain-board", "shop-cards"]) qc.invalidateQueries({ queryKey: [key] });
      }
      onSaved(r);
    },
  });

  const canSave = !save.isPending && title.trim() !== "";

  return (
    <div
      className="space-y-2.5"
      onKeyDown={(e) => {
        if (e.key === "Enter" && e.target instanceof HTMLInputElement && canSave) save.mutate();
      }}
    >
      <Field label="Название — как в приложении банка">
        <Input required autoFocus value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Кофейни" className="!py-2" />
      </Field>
      <div className="grid grid-cols-[64px_1fr] gap-2.5">
        <Field label="Emoji">
          {/* One emoji or nothing: anything else never enters the field, so
              the server's rule is never met as a rejected submit. */}
          <Input
            value={emoji}
            onChange={(e) => setEmoji((prev) => maskEmoji(e.target.value, prev))}
            placeholder="☕"
            inputMode="text"
            className="!py-2 text-center"
          />
        </Field>
        <Field label="Общая категория">
          <Select
            value={canonicalID}
            onChange={(e) => {
              setCanonicalID(e.target.value);
              setCanonicalTouched(true);
            }}
            className="!py-2"
          >
            <option value="">— без категории —</option>
            {(categories.data ?? []).map((c) => (
              <option key={c.id} value={c.id}>
                {c.title_ru}
              </option>
            ))}
          </Select>
        </Field>
      </div>
      <div className="flex gap-2">
        <Btn type="button" className="!px-3 !py-1.5 text-xs" disabled={!canSave} onClick={() => save.mutate()}>
          {editing ? "Сохранить" : "Добавить"}
        </Btn>
        <Btn type="button" variant="ghost" className="!px-3 !py-1.5 text-xs" onClick={onCancel}>
          Назад
        </Btn>
      </div>
      <ErrMsg error={save.error} />
    </div>
  );
}
