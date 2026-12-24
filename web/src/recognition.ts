import { useEffect, useSyncExternalStore } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError, UserError, api, unwrap, type RecognitionDraft } from "./api/client";
import { coversToday, nowISO } from "./lib";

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
  createdID?: number;
  slotsDone?: boolean;
  offersDone?: Record<number, number>; // row key → created offer id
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
  const which = total > 1 ? `скрин ${job.image} из ${total} · ` : "";
  const what = job.pass === "slots" ? "считаем, сколько категорий можно выбрать" : "читаем меню";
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

// Writes the reviewed draft into its month. The month on the server is read
// first and only the difference is written, so a second attempt after a
// failure carries over what was corrected in between, and a request whose
// answer was lost is not repeated.
export async function commitDraft(jobID: string, state: JobState, tierSlots: number | null): Promise<number> {
  let s = loadJob(jobID) ?? state;
  const save = (patch: Partial<JobState>) => {
    s = { ...s, ...patch };
    saveJob(jobID, s);
  };
  const rows = (s.rows ?? []).filter((r) => r.bankCategoryID != null);

  let month = s.createdID != null ? await readMonth(s.createdID) : null;
  if (s.createdID != null && month == null) {
    // Deleted since the last attempt: start the month over.
    save({ createdID: undefined, slotsDone: undefined, offersDone: undefined });
  }
  let existing: { id: number; offer_count: number; max_categories_override?: number | null } | undefined;
  if (month == null) {
    const periods =
      unwrap(
        await api.GET("/api/v1/cashback/offer-periods", { params: { query: { bank_client_id: Number(s.clientID) } }, ...fresh }),
      ) ?? [];
    existing = periods.find((p) => p.period_start <= s.end && p.period_end >= s.start);
  }

  // Checked before anything is written: the server would refuse the first
  // extra pick only after the whole menu is in.
  const slots = s.slots ?? (month ?? existing)?.max_categories_override ?? tierSlots;
  const picks = rows.filter((r) => r.picked && r.kind === "regular").length;
  if (slots != null && picks > slots) {
    throw new UserError(`Отмечено категорий: ${picks}, а выбрать можно ${slots}. Сними лишние отметки или исправь «Категорий можно выбрать»`);
  }

  let periodID = s.createdID;
  if (periodID == null) {
    if (existing && existing.offer_count > 0) {
      throw new UserError("Меню этого месяца уже записано. Открой его из «Обзора», чтобы исправить, или удали и сохрани черновик снова");
    }
    periodID =
      existing?.id ??
      unwrap(
        await api.POST("/api/v1/cashback/offer-periods", {
          body: { bank_client_id: Number(s.clientID), period_start: s.start, period_end: s.end },
        }),
      ).id;
    save({ createdID: periodID });
  }

  const path = { id: periodID };
  month ??= await readMonth(periodID);
  if (month == null) throw new UserError("Месяц удалён, пока сохранялся черновик. Нажми ещё раз — он создастся заново");
  for (const aid of s.attachmentIDs) {
    if ((month.attachment_ids ?? []).includes(aid)) continue;
    try {
      unwrap(await api.POST("/api/v1/cashback/offer-periods/{id}/attachments", { params: { path }, body: { attachment_id: aid } }));
    } catch (e) {
      // A screenshot is gone once the month it hung on is deleted; the menu
      // is still worth saving without it.
      if (!isGone(e)) throw e;
    }
  }

  const written = new Map((month.offers ?? []).map((o) => [o.id, o]));
  const done = { ...(s.offersDone ?? {}) };

  // Rows taken out of the draft after they were written.
  for (const [key, id] of Object.entries(done)) {
    if (rows.some((r) => r.key === Number(key))) continue;
    written.delete(id);
    try {
      unwrap(await api.DELETE("/api/v1/cashback/category-offers/{id}", { params: { path: { id } } }));
    } catch (e) {
      if (!isGone(e)) throw e;
    }
    delete done[Number(key)];
    save({ offersDone: { ...done } });
  }

  // Unticked rows go first: they free the slots the new ticks need.
  const claimed = new Set(Object.values(done));
  for (const row of rows) {
    if (done[row.key] == null) {
      const twin = [...written.values()]
        .filter((o) => !claimed.has(o.id) && o.bank_category_id === row.bankCategoryID)
        .sort((a, b) => Number(sameNumber(b.percent, row.percent)) - Number(sameNumber(a.percent, row.percent)))[0];
      if (twin) {
        done[row.key] = twin.id;
        claimed.add(twin.id);
      }
    }
    const offer = written.get(done[row.key]);
    if (offer?.selection_id != null && !row.picked) {
      unwrap(await api.DELETE("/api/v1/cashback/selections/{id}", { params: { path: { id: offer.selection_id } } }));
    }
  }
  save({ offersDone: { ...done } });

  if ((s.slots != null || s.slotsDone) && (month.max_categories_override ?? null) !== (s.slots ?? null)) {
    unwrap(
      await api.PUT("/api/v1/cashback/offer-periods/{id}/max-categories", { params: { path }, body: { value: s.slots ?? null } }),
    );
  }
  save({ slotsDone: s.slots != null });

  for (const row of rows) {
    const body = {
      raw_title: row.title.trim(),
      ...(row.percent.trim() ? { percent: row.percent.trim() } : {}),
      ...(row.cap.trim() ? { cap_value: row.cap.trim() } : {}),
      ...(row.subtitle.trim() ? { notes: row.subtitle.trim() } : {}),
      kind: row.kind,
      bank_category_id: row.bankCategoryID!,
      ...(row.canonicalID != null ? { canonical_category_id: row.canonicalID } : {}),
    };
    const offer = written.get(done[row.key]);
    if (
      offer &&
      offer.raw_title === body.raw_title &&
      offer.bank_category_id === row.bankCategoryID &&
      offer.kind === row.kind &&
      sameNumber(offer.percent, row.percent) &&
      sameNumber(offer.cap_value, row.cap)
    ) {
      continue;
    }
    let stored = done[row.key] != null;
    if (stored) {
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
      save({ offersDone: { ...done } });
    }
  }

  // A pick dated today would fall outside a month filled in later — the same
  // «задним числом» rule the month page applies.
  const backfill = !coversToday(s.start, s.end);
  for (const row of rows) {
    if (!row.picked || written.get(done[row.key])?.selection_id != null) continue;
    unwrap(
      await api.POST("/api/v1/cashback/selections", {
        body: { category_offer_id: done[row.key], selected_at: nowISO(), ...(backfill ? { backfill_override: true } : {}) },
      }),
    );
  }
  return periodID;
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
    const d = poll.data.draft;
    saveJob(job.id, {
      ...job.state,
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
  }, [poll.data, job, captured]);

  return poll;
}
