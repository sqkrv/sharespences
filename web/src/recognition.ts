import { useEffect, useSyncExternalStore } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError, UserError, api, unwrap, type RecognitionDraft } from "./api/client";
import { coversToday, monthNameOf, normalizeTitle, nowISO } from "./lib";

// Client-side state for screenshot-recognition jobs (spec:
// cashback-recognizer.md). Two jobs of its own:
//
//  1. **Survive leaving the screen.** The server job is a goroutine that
//     runs whether or not anyone is looking, but its result is held in
//     memory for 30 minutes only. Storage is therefore localStorage, not
//     sessionStorage: closing the installed PWA must not orphan a job
//     you are still waiting for.
//  2. **Be findable without the URL.** The job id lives in ?job=…, which
//     is gone the moment you navigate away. This module keeps an index
//     so the shell chip (components/RecognitionChip) can surface a
//     running or finished job from anywhere in the app.
//
// Once a finished draft is captured here, the server job is irrelevant —
// commit replays the four ordinary write endpoints and never touches it.

export type ReviewRow = {
  key: number;
  title: string;
  // The bank's grey line under the title, verbatim — commits as the
  // offer's notes, and on screen it is what separates two rows the bank
  // lists under the same title («3% АЗС» offered vs «5% АЗС» already
  // running за хранение остатков).
  subtitle: string;
  percent: string;
  cap: string;
  // The smallest purchase the row pays for. Absent in drafts saved before it
  // was read.
  min?: string;
  kind: "regular" | "super" | "special";
  picked: boolean;
  bankCategoryID: number | null;
  canonicalID: number | null;
  mappedTitle: string | null;
  needsReview: boolean;
  notes: string[];
  conflictPercents: string[];
  conflictCaps: string[];
};

export type JobMeta = {
  notes: string[];
  periodTexts: string[];
  slotCandidates: { value: number; source_image: number }[];
  images: { screenType: string; skipped: boolean; note: string }[];
};

export type JobState = {
  clientID: string;
  start: string;
  end: string;
  attachmentIDs: string[];
  rows?: ReviewRow[];
  slots?: number | null;
  meta?: JobMeta;
  // 7a: some screenshots were skipped and the user chose to continue with
  // what was read — the partial-result gate doesn't ask twice.
  ackPartial?: boolean;
} & Progress;

// What an unfinished save has already written. slotsWritten and offersWritten
// are the draft's own last confirmed values: a difference between them and
// the month is a correction made elsewhere, which a second attempt keeps.
type Progress = {
  createdID?: number;
  slotsDone?: boolean; // the number was sent at least once
  slotsWritten?: number | null;
  offersDone?: Record<number, number>; // row key → created offer id
  offersWritten?: Record<number, { body: string; picked: boolean }>;
};

export type Recognition = { id: string; startedAt: number; state: JobState };

const INDEX_KEY = "recognize-jobs";
const stateKey = (id: string) => `recognize-${id}`;
// An uncommitted draft older than this is abandoned, not pending — drop it
// rather than let the chip nag forever.
const MAX_AGE_MS = 24 * 60 * 60 * 1000;

type IndexEntry = { id: string; startedAt: number };

function readIndex(): IndexEntry[] {
  try {
    const parsed = JSON.parse(localStorage.getItem(INDEX_KEY) ?? "[]");
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

const writeIndex = (entries: IndexEntry[]) => localStorage.setItem(INDEX_KEY, JSON.stringify(entries));

export function loadJob(id: string): JobState | null {
  try {
    const raw = localStorage.getItem(stateKey(id));
    return raw ? (JSON.parse(raw) as JobState) : null;
  } catch {
    return null;
  }
}

// useSyncExternalStore compares snapshots by reference — recompute only on
// an actual write, never inside the getter.
let snapshot: Recognition[] = [];
const subs = new Set<() => void>();

function refresh() {
  const now = Date.now();
  snapshot = readIndex()
    .map((e) => {
      const state = loadJob(e.id);
      return state && now - e.startedAt < MAX_AGE_MS ? { ...e, state } : null;
    })
    .filter((e): e is Recognition => e != null);
  subs.forEach((cb) => cb());
}

// Drop expired / orphaned entries from storage. Deliberately NOT part of
// refresh(): a write inside a `storage`-event handler would ping-pong
// between tabs.
function prune() {
  writeIndex(
    readIndex().filter((e) => {
      const live = Date.now() - e.startedAt < MAX_AGE_MS && loadJob(e.id) != null;
      if (!live) localStorage.removeItem(stateKey(e.id));
      return live;
    }),
  );
}

export function startJob(id: string, state: JobState) {
  localStorage.setItem(stateKey(id), JSON.stringify(state));
  writeIndex([{ id, startedAt: Date.now() }, ...readIndex().filter((e) => e.id !== id)]);
  refresh();
}

export function saveJob(id: string, state: JobState) {
  localStorage.setItem(stateKey(id), JSON.stringify(state));
  refresh();
}

export function clearJob(id: string) {
  localStorage.removeItem(stateKey(id));
  writeIndex(readIndex().filter((e) => e.id !== id));
  refresh();
}

// Drafts carry personal data (bank client, screenshot ids, the menu
// itself) — they follow the same shared-device rule as the offline caches
// (docs/specs/pwa.md) and must not survive logout.
export function clearAllRecognitions() {
  for (const e of readIndex()) localStorage.removeItem(stateKey(e.id));
  localStorage.removeItem(INDEX_KEY);
  refresh();
}

prune();
refresh();

// Another tab committed or cancelled — don't leave a stale chip behind.
window.addEventListener("storage", (e) => {
  if (e.key == null || e.key === INDEX_KEY || e.key.startsWith("recognize-")) refresh();
});

function subscribe(cb: () => void) {
  subs.add(cb);
  return () => {
    subs.delete(cb);
  };
}

export function useRecognitions(): Recognition[] {
  return useSyncExternalStore(subscribe, () => snapshot);
}

// Newest first — the server allows one running job per user, so this is
// «the» job in practice; older entries are uncommitted drafts.
export function useActiveRecognition(): Recognition | null {
  return useRecognitions()[0] ?? null;
}

export function useRecognition(id: string): Recognition | null {
  return useRecognitions().find((r) => r.id === id) ?? null;
}

export type JobPhase = {
  done?: number;
  total?: number;
  image?: number;
  pass?: string;
  attempt?: number;
  reduced?: boolean;
};

// What the server is doing right now, in one line. Kept honest: a rung
// past the first means the model failed to answer in the expected shape
// and the request is being escalated — that is the reason a long wait got
// longer, and hiding it would make the job look stuck for no reason.
export function phaseCaption(job: JobPhase | undefined): string {
  if (!job?.image) return "готовим скриншоты…";
  const total = job.total ?? 0;
  const which = total > 1 ? `скриншот ${job.image} из ${total} · ` : "";
  const what = job.pass === "slots" ? "считаем, сколько категорий можно выбрать" : "читаем категории";
  const extra = [
    (job.attempt ?? 1) > 1 ? `попытка ${job.attempt} из 3` : "",
    job.reduced ? "картинка уменьшена" : "",
  ].filter(Boolean);
  return which + what + (extra.length ? ` · ${extra.join(" · ")}` : "");
}

export function draftRows(d: RecognitionDraft): ReviewRow[] {
  return (d.rows ?? []).map((r, i) => ({
    key: i,
    title: r.raw_title,
    subtitle: r.subtitle ?? "",
    percent: r.percent ?? "",
    cap: r.cap_value ?? "",
    min: r.min_amount ?? "",
    kind: (r.kind as ReviewRow["kind"]) || "regular",
    picked: r.checked,
    bankCategoryID: r.bank_category_id ?? null,
    canonicalID: r.canonical_category_id ?? null,
    mappedTitle: r.catalog_title ?? null,
    needsReview: r.needs_review,
    notes: r.review_notes ?? [],
    conflictPercents: r.conflict_percents ?? [],
    conflictCaps: r.conflict_caps ?? [],
  }));
}

const sameNumber = (a: string | null | undefined, b: string) => (a ?? "") === b.trim() || (!!a && !!b.trim() && Number(a) === Number(b));

// Writes the reviewed draft into its month, one run per draft at a time: a
// run outlives the screen that started it, and the same draft may be open in
// another tab. The draft is read inside the lock, so a run that had to wait
// carries on from what the previous one wrote. Browsers offer the lock on
// https and localhost only.
export async function commitDraft(jobID: string, tierSlots: number | null, bankID: number): Promise<number> {
  const run = async () => {
    const draft = loadJob(jobID);
    if (draft == null) {
      const id = committed.get(jobID);
      if (id == null) throw new UserError("Черновик уже сохранён или удалён");
      return id;
    }
    const id = await writeDraft(jobID, draft, tierSlots, bankID);
    committed.set(jobID, id);
    clearJob(jobID);
    return id;
  };
  return navigator.locks ? navigator.locks.request(stateKey(jobID), run) : run();
}

const committed = new Map<string, number>(); // drafts saved by this page → their month

// The month on the server is read first and only the difference is written,
// so a request whose answer was lost is not repeated. A second attempt after
// a failure carries over what was corrected in the draft in between, and
// leaves alone what was corrected on the month itself.
async function writeDraft(jobID: string, draft: JobState, tierSlots: number | null, bankID: number): Promise<number> {
  let progress: Progress = {
    createdID: draft.createdID,
    slotsDone: draft.slotsDone,
    slotsWritten: draft.slotsWritten,
    offersDone: draft.offersDone,
    offersWritten: draft.offersWritten,
  };
  const save = (patch: Progress) => {
    progress = { ...progress, ...patch };
    const stored = loadJob(jobID); // edited meanwhile, or discarded
    if (stored) saveJob(jobID, { ...stored, ...progress });
  };
  const rows = (draft.rows ?? []).filter((r) => r.bankCategoryID != null || r.title.trim() !== "").map((r) => ({ ...r }));

  let month = progress.createdID != null ? await readMonth(progress.createdID) : null;
  if (progress.createdID != null && month == null) {
    // Deleted since the last attempt: start the month over. Not stored until
    // there is a new month, because another account's month reads the same.
    progress = { createdID: undefined, slotsDone: undefined, slotsWritten: undefined, offersDone: undefined, offersWritten: undefined };
  }
  let existing: { id: number; offer_count: number; max_categories_override?: number | null } | undefined;
  if (month == null) {
    const periods =
      unwrap(
        await api.GET("/api/v1/cashback/offer-periods", { params: { query: { bank_client_id: Number(draft.clientID) } }, ...fresh }),
      ) ?? [];
    existing = periods.find((p) => p.period_start <= draft.start && p.period_end >= draft.end);
    const inTheWay = periods.filter((p) => p.period_start <= draft.end && p.period_end >= draft.start);
    if (!existing && inTheWay.length > 0) {
      const months = inTheWay.map((p) => monthNameOf(p.period_start)).reverse().join(", ");
      throw new UserError(
        `Отдельно уже записано: ${months}. Категории на весь срок поверх не сохранить: удали эти записи и нажми ещё раз или заполни оставшиеся месяцы вручную`,
      );
    }
  }

  // The number is sent when the draft has one of its own, or had one and
  // dropped it.
  const slots = draft.slots ?? null;
  const monthSlots = (month ?? existing)?.max_categories_override ?? null;
  const sendSlots = slots !== monthSlots && slots !== progress.slotsWritten && (slots != null || progress.slotsDone === true);

  // Checked before anything is written: the server would refuse the first
  // extra pick only after the whole menu is in.
  const limit = (sendSlots ? slots : monthSlots) ?? tierSlots;
  const picks = rows.filter((r) => r.picked && r.kind === "regular").length;
  if (limit != null && picks > limit) {
    throw new UserError(`Отмечено категорий: ${picks}, а выбрать можно ${limit}. Сними лишние отметки или исправь «Категорий можно выбрать»`);
  }

  let periodID = progress.createdID;
  if (periodID == null && existing && existing.offer_count > 0) {
    throw new UserError("Категории этого месяца уже записаны. Открой их из «Обзора», чтобы исправить, или удали и сохрани черновик снова");
  }

  // A title the bank's list does not have becomes the user's own category.
  // Its id goes into the draft at once, so a second attempt finds it there.
  for (const row of rows) {
    if (row.bankCategoryID != null) continue;
    row.bankCategoryID = await rememberCategory(bankID, row);
    const stored = loadJob(jobID);
    if (stored) {
      saveJob(jobID, {
        ...stored,
        rows: stored.rows?.map((r) => (r.key === row.key && r.bankCategoryID == null ? { ...r, bankCategoryID: row.bankCategoryID } : r)),
      });
    }
  }

  if (periodID == null) {
    periodID =
      existing?.id ??
      unwrap(
        await api.POST("/api/v1/cashback/offer-periods", {
          body: { bank_client_id: Number(draft.clientID), period_start: draft.start, period_end: draft.end },
        }),
      ).id;
    save({ createdID: periodID });
  }

  const path = { id: periodID };
  month ??= await readMonth(periodID);
  if (month == null) throw new UserError("Месяц удалён, пока сохранялся черновик. Нажми ещё раз — он создастся заново");
  for (const aid of draft.attachmentIDs) {
    if ((month.attachment_ids ?? []).includes(aid)) continue;
    try {
      unwrap(await api.POST("/api/v1/cashback/offer-periods/{id}/attachments", { params: { path }, body: { attachment_id: aid } }));
    } catch (e) {
      // A screenshot is gone once the month it hung on is deleted; the menu
      // is still worth saving without it.
      if (!isGone(e)) throw e;
    }
  }

  const offers = new Map((month.offers ?? []).map((o) => [o.id, o]));
  const done = { ...progress.offersDone };
  const written = { ...progress.offersWritten };
  const saveRows = () => save({ offersDone: { ...done }, offersWritten: { ...written } });

  // Rows taken out of the draft after they were written.
  for (const [k, id] of Object.entries(done)) {
    const key = Number(k);
    if (rows.some((r) => r.key === key)) continue;
    offers.delete(id);
    try {
      unwrap(await api.DELETE("/api/v1/cashback/category-offers/{id}", { params: { path: { id } } }));
    } catch (e) {
      if (!isGone(e)) throw e;
    }
    delete done[key];
    delete written[key];
    saveRows();
  }

  // Unticked rows go first: they free the slots the new ticks need.
  const claimed = new Set(Object.values(done));
  for (const row of rows) {
    if (done[row.key] == null) {
      const twin = [...offers.values()]
        .filter((o) => !claimed.has(o.id) && o.bank_category_id === row.bankCategoryID)
        .sort((a, b) => Number(sameNumber(b.percent, row.percent)) - Number(sameNumber(a.percent, row.percent)))[0];
      if (twin) {
        done[row.key] = twin.id;
        claimed.add(twin.id);
      }
    }
    const offer = offers.get(done[row.key]);
    if (offer?.selection_id != null && !row.picked && written[row.key]?.picked !== false) {
      unwrap(await api.DELETE("/api/v1/cashback/selections/{id}", { params: { path: { id: offer.selection_id } } }));
      offer.selection_id = undefined;
    }
    if (!row.picked && written[row.key]) written[row.key] = { ...written[row.key], picked: false };
  }
  saveRows();

  if (sendSlots) {
    save({ slotsDone: true });
    unwrap(await api.PUT("/api/v1/cashback/offer-periods/{id}/max-categories", { params: { path }, body: { value: slots } }));
  }
  if (sendSlots || (slots != null && slots === monthSlots)) save({ slotsDone: true, slotsWritten: slots });

  const removed = new Set<number>(); // rows deleted on the month page: they stay deleted
  for (const row of rows) {
    const body = {
      raw_title: row.title.trim(),
      ...(row.percent.trim() ? { percent: row.percent.trim() } : {}),
      ...(row.cap.trim() ? { cap_value: row.cap.trim() } : {}),
      ...(row.min?.trim() ? { min_amount: row.min.trim() } : {}),
      ...(row.subtitle.trim() ? { notes: row.subtitle.trim() } : {}),
      kind: row.kind,
      bank_category_id: row.bankCategoryID!,
      ...(row.canonicalID != null ? { canonical_category_id: row.canonicalID } : {}),
    };
    const text = JSON.stringify(body);
    const offer = offers.get(done[row.key]);
    if (written[row.key]?.body === text) {
      if (!offer) removed.add(row.key);
      continue;
    }
    const same =
      offer &&
      offer.raw_title === body.raw_title &&
      offer.bank_category_id === row.bankCategoryID &&
      offer.kind === row.kind &&
      sameNumber(offer.percent, row.percent) &&
      sameNumber(offer.cap_value, row.cap) &&
      sameNumber(offer.min_amount, row.min ?? "");
    let stored = done[row.key] != null;
    if (stored && !same) {
      // Only the server's own «not found» makes a stored row a new one.
      try {
        unwrap(await api.PUT("/api/v1/cashback/category-offers/{id}", { params: { path: { id: done[row.key] } }, body }));
      } catch (e) {
        if (!isGone(e)) throw e;
        stored = false;
      }
    }
    if (!stored) {
      const created = unwrap(await api.POST("/api/v1/cashback/category-offers", { body: { ...body, offer_period_id: periodID } }));
      done[row.key] = created.id;
      delete written[row.key];
    }
    written[row.key] = { body: text, picked: written[row.key]?.picked ?? offers.get(done[row.key])?.selection_id != null };
    saveRows();
  }

  // A pick dated today would fall outside a month filled in later — the same
  // «задним числом» rule the month page applies.
  const backfill = !coversToday(draft.start, draft.end);
  for (const row of rows) {
    if (!row.picked || removed.has(row.key)) continue;
    if (offers.get(done[row.key])?.selection_id == null && !written[row.key]?.picked) {
      unwrap(
        await api.POST("/api/v1/cashback/selections", {
          body: { category_offer_id: done[row.key], selected_at: nowISO(), ...(backfill ? { backfill_override: true } : {}) },
        }),
      );
    }
    written[row.key] = { ...written[row.key], picked: true };
    saveRows();
  }
  return periodID;
}

async function rememberCategory(bankID: number, row: ReviewRow): Promise<number> {
  const title = row.title.trim();
  try {
    return unwrap(
      await api.POST("/api/v1/cashback/bank-categories", {
        body: {
          bank_id: bankID,
          title,
          kind: "regular",
          ...(row.canonicalID != null ? { canonical_category_id: row.canonicalID } : {}),
        },
      }),
    ).id;
  } catch (e) {
    // Added since the screenshot was read, or by an attempt that got no answer.
    if (!(e instanceof ApiError && e.status === 409)) throw e;
    const known = unwrap(
      await api.GET("/api/v1/cashback/banks/{bank_id}/categories", { params: { path: { bank_id: bankID } }, ...fresh }),
    )?.find((c) => normalizeTitle(c.title) === normalizeTitle(title));
    if (!known) throw e;
    return known.id;
  }
}

const isGone = (e: unknown) => e instanceof ApiError && e.status === 404;

// The service worker answers a slow read with its stored copy (vite.config.ts),
// which may be older than the previous attempt. What to write is decided from
// the server's own answer or not at all.
const fresh = { cache: "no-store" } as const;

async function readMonth(id: number) {
  try {
    return unwrap(await api.GET("/api/v1/cashback/offer-periods/{id}", { params: { path: { id } }, ...fresh }));
  } catch (e) {
    if (isGone(e)) return null;
    throw e;
  }
}

// Stores a finished job's draft for review.
function captureDraft(id: string, d: RecognitionDraft) {
  const state = loadJob(id);
  if (state == null || state.rows != null) return; // discarded, or captured by the poll
  saveJob(id, {
    ...state,
    rows: draftRows(d),
    slots: d.slot_count ?? null,
    meta: {
      notes: d.notes ?? [],
      periodTexts: d.period_texts ?? [],
      slotCandidates: (d.slot_candidates ?? []).map((c) => ({ value: c.value, source_image: c.source_image })),
      images: (d.images ?? []).map((im) => ({
        screenType: im.screen_type ?? "",
        skipped: im.skipped ?? false,
        note: im.note ?? "",
      })),
    },
  });
}

// Stops the job on the server and tells whether anything was read before
// that: such a draft is kept for review. Forgetting the job here alone would
// leave it running and the next one refused as busy.
export async function stopJob(id: string): Promise<boolean> {
  try {
    const res = unwrap(await api.POST("/api/v1/cashback/recognitions/{id}/cancel", { params: { path: { id } } }));
    if (res.draft) {
      captureDraft(id, res.draft);
      return true;
    }
  } catch (e) {
    if (!isGone(e)) throw e; // it may still be running
  }
  return false;
}

// Poll a job until its draft is captured. Shared by the review screen and
// the shell chip: identical query keys mean TanStack runs ONE poll no
// matter how many of them are mounted, and whichever is alive captures
// the draft — so a job that finishes while you are on «Обзор» is saved
// locally before the server's 30-minute window can expire.
export function useRecognitionPoll(job: Recognition | null) {
  const id = job?.id;
  const captured = job?.state.rows != null;

  const poll = useQuery({
    queryKey: ["recognition", id],
    queryFn: async () => unwrap(await api.GET("/api/v1/cashback/recognitions/{id}", { params: { path: { id: id! } } })),
    enabled: id != null && !captured,
    refetchInterval: (q) => (q.state.data?.status === "running" ? 2000 : false),
    staleTime: 0,
    retry: false,
  });

  useEffect(() => {
    if (job == null || captured || poll.data?.status !== "done" || !poll.data.draft) return;
    captureDraft(job.id, poll.data.draft);
  }, [poll.data, job, captured]);

  return poll;
}
