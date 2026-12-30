import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router-dom";
import { ApiError, UserError, api, attachmentURL, unwrap, uploadAttachment } from "../api/client";
import { useBankCategories, useCategories, useClients, usePeriods, useTierMap } from "../hooks";
import { BackButton, Badge, BankBadge, Btn, Card, ErrMsg, errorText, Field, Hint, Input, Select, Spinner } from "../components/ui";
import { CategoryPicker, type PickedCategory } from "../components/CategoryPicker";
import { Lightbox } from "../components/Lightbox";
import {
  clearJob,
  commitDraft,
  phaseCaption,
  saveJob,
  startJob,
  stopJob,
  useRecognition,
  useRecognitionPoll,
  type JobState,
  type ReviewRow,
} from "../recognition";
import { showSavedMonth } from "../month";
import ProgressRing from "../components/ProgressRing";
import { coversToday, groupDigits, hasPercent, isoDate, leastPurchase, monthNameOf, monthRange, normalizeTitle, parseMonthHints, plural, quarterRange } from "../lib";

// CB-02 «Добавить категории» (redesign 2h): dates are gone from the UI — the month
// is known from context (?month=, else today) and the program's period_type
// derives the range silently (МКБ quarter: filling August fills the whole
// quarter, one offer_period spanning it). The API still takes explicit
// dates; this screen just stops asking the user to retype the calendar.
//
// Recognize mode (spec cashback-recognizer.md, CB-02): the same screen is
// also the recognizer flow — form → recognizing → review. The job id lives
// in ?job=…, and the draft itself in the localStorage store (../recognition)
// so it survives leaving the screen, closing the app, and a refresh
// mid-commit; the shell chip is what brings you back.

export default function PeriodNew() {
  const [params] = useSearchParams();
  const jobID = params.get("job");
  if (jobID) return <RecognizeFlow jobID={jobID} />;
  return <PeriodForm />;
}

// Nothing recorded yet in any bank: the one time the month screens explain
// themselves. Unknown says no.
function useFirstMonth(): boolean {
  const periods = usePeriods();
  return periods.data != null && periods.data.every((p) => p.offer_count === 0);
}

function PeriodForm() {
  const firstMonth = useFirstMonth();
  const clients = useClients();
  const tierMap = useTierMap();
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const qc = useQueryClient();

  // The month being viewed on the overview (?month=YYYY-MM), so «Добавить»
  // backfills THAT month, not today (2026-07-15). Mid-month day-15
  // dodges any timezone edge; monthRange/quarterRange only read year+month.
  const monthParam = params.get("month");
  const baseDate = useMemo(
    () => (monthParam ? new Date(Number(monthParam.slice(0, 4)), Number(monthParam.slice(5, 7)) - 1, 15) : new Date()),
    [monthParam],
  );

  const [clientID, setClientID] = useState(params.get("client") ?? "");
  const [files, setFiles] = useState<File[]>([]);

  const client = (clients.data ?? []).find((c) => String(c.id) === clientID);

  // The range never shows as dates: month + the program's period_type derive
  // it (МКБ → the month's whole quarter, one period covering all three).
  // The period type is the bank's, so a client without a tariff has it too.
  const info = [...(tierMap.data?.values() ?? [])].find((t) => t.program.bank_id === client?.bank_id);
  // Read past the service worker's store and never from an earlier visit: a
  // month deleted a moment ago must not count as recorded.
  const recordedPeriods = useQuery({
    queryKey: ["periods", clientID],
    queryFn: async () =>
      unwrap(await api.GET("/api/v1/cashback/offer-periods", { params: { query: { bank_client_id: Number(clientID) } }, cache: "no-store" })) ?? [],
    enabled: clientID !== "",
    gcTime: 0,
  });
  const periods = recordedPeriods.data ?? [];
  // Single months already recorded inside the quarter leave only the month
  // itself to fill.
  const quarter = quarterRange(baseDate);
  const splitQuarter = periods.some(
    (p) => p.period_start <= quarter.end && p.period_end >= quarter.start && !(p.period_start <= quarter.start && p.period_end >= quarter.end),
  );
  const isQuarter = info?.program.period_type === "quarter" && !splitQuarter;
  const range = isQuarter ? quarter : monthRange(baseDate);
  const { start, end } = range;
  const monthISO = isoDate(baseDate);

  // The month may already exist: created here and left empty, or fully
  // written. Creating it again is refused, so an empty one is filled and a
  // written one is opened.
  const existing = periods.find((p) => p.period_start <= start && p.period_end >= end);
  const recorded = existing != null && existing.offer_count > 0;

  const create = useMutation({
    mutationFn: async () => {
      const attachmentIDs: string[] = [];
      for (const f of files) {
        attachmentIDs.push((await uploadAttachment(f)).id);
      }
      if (existing) {
        for (const aid of attachmentIDs) {
          unwrap(
            await api.POST("/api/v1/cashback/offer-periods/{id}/attachments", {
              params: { path: { id: existing.id } },
              body: { attachment_id: aid },
            }),
          );
        }
        return existing;
      }
      return unwrap(
        await api.POST("/api/v1/cashback/offer-periods", {
          body: {
            bank_client_id: Number(clientID),
            period_start: start,
            period_end: end,
            ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
          },
        }),
      );
    },
    onSuccess: (p) => {
      qc.invalidateQueries({ queryKey: ["overview"] });
      // The month picker's dots come from ["periods"] — refresh so the new
      // month is marked immediately, not after staleness kicks in.
      qc.invalidateQueries({ queryKey: ["periods"] });
      // replace: the spent form must not sit in history — «назад» from the
      // created period returns to where the flow started, not to the form.
      navigate(`/periods/${p.id}`, { replace: true });
    },
  });

  // Upload the same screenshots, but hand them to the recognizer first —
  // the period itself is created later, on review commit.
  const recognize = useMutation({
    mutationFn: async () => {
      const attachmentIDs: string[] = [];
      for (const f of files) {
        attachmentIDs.push((await uploadAttachment(f)).id);
      }
      const job = unwrap(
        await api.POST("/api/v1/cashback/recognitions", {
          body: { bank_client_id: Number(clientID), attachment_ids: attachmentIDs },
        }),
      );
      return { job, attachmentIDs };
    },
    onSuccess: ({ job, attachmentIDs }) => {
      startJob(job.id, { clientID, start, end, attachmentIDs });
      const next = new URLSearchParams(params);
      next.set("job", job.id);
      // Takes the form's place, so «Назад» from the saved month does not
      // land on an empty form.
      setParams(next, { replace: true });
    },
  });

  // Vision absent is honest degradation, not a fault — manual entry is
  // always the fallback path.
  const recognizeError =
    recognize.error instanceof ApiError && recognize.error.status === 503
      ? new UserError("Распознавание сейчас недоступно — заполни категории вручную, скриншоты всё равно приложатся")
      : recognize.error;

  if (clients.isPending) return <Spinner />;

  return (
    <>
      <div className="flex items-center gap-2.5">
        {!firstMonth && <BackButton small />}
        <h1 className="min-w-0 flex-1 truncate text-lg font-extrabold tracking-tight">Добавить категории</h1>
        {/* The first visit is a step after «Какие карты у тебя есть?» and is
            put off the same way; the feed lists the banks left to fill. */}
        {firstMonth && (
          <button type="button" className="px-1 py-1.5 text-sm font-semibold text-accl" onClick={() => navigate("/", { replace: true })}>
            Позже
          </button>
        )}
      </div>

      <Card className="p-4" data-sid="CB-02.a">
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
        >
          <div className="flex items-center gap-2.5">
            <div className="min-w-0 flex-1">
              <p className="text-[17px] font-extrabold tracking-tight">Категории на {monthNameOf(monthISO)}</p>
              <p className="mt-0.5 text-[11px] font-medium text-tx4">
                {client ? "лимит и число категорий подставятся по тарифу" : "выбери банк, месяц уже известен"}
              </p>
            </div>
            {isQuarter && (
              <Badge tone="amber">
                квартал · {monthNameOf(start)}–{monthNameOf(end)}
              </Badge>
            )}
          </div>
          <Field label="Банк">
            <span className="relative block">
              {client && (
                <span className="pointer-events-none absolute inset-y-0 left-3 z-10 flex items-center">
                  <BankBadge name={client.bank_name ?? ""} size={26} />
                </span>
              )}
              <Select required value={clientID} onChange={(e) => setClientID(e.target.value)} className={client ? "!pl-12" : ""}>
                <option value="">— выбери —</option>
                {(clients.data ?? []).map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.bank_name}
                    {c.label ? ` · ${c.label}` : ""}
                  </option>
                ))}
              </Select>
            </span>
          </Field>
          {isQuarter && (
            <p className="flex items-center gap-2 rounded-xl border border-acc/25 bg-acc/10 px-3 py-2 text-[11px] leading-snug font-medium text-tx2">
              <span className="h-1.5 w-1.5 flex-none rounded-full bg-acc" />
              У {client?.bank_name} категории на квартал: заполни {monthNameOf(monthISO)} — весь квартал заполнится так же
            </p>
          )}
          <label className="flex cursor-pointer flex-col items-center gap-1.5 rounded-xl border border-dashed border-dash px-3 py-6 text-center">
            <svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="var(--t-accl)" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
              <rect x="3.5" y="5" width="17" height="14" rx="3" />
              <circle cx="9" cy="10" r="1.5" />
              <path d="m5 17 5-4 3 2.5 3-3 4 4" />
            </svg>
            <span className="text-[13px] font-bold text-accl">
              {files.length > 0
                ? `${files.length} ${plural(files.length, "скриншот", "скриншота", "скриншотов")}, выбрать другие`
                : "Добавить скриншоты"}
            </span>
            <span className="text-[11px] font-medium text-tx4">Список кешбэка из приложения банка</span>
            {/* The recognizer decodes PNG/JPEG/WebP; HEIC and PDF would only
                skip with a note, so the picker doesn't offer them. */}
            <input type="file" accept="image/png,image/jpeg,image/webp" multiple className="hidden" onChange={(e) => setFiles([...(e.target.files ?? [])])} />
          </label>
          {firstMonth && !recorded && files.length === 0 && (
            <Hint title="Сними список кешбэка" sid="CB-02.h">
              Открой его в приложении банка, сделай скриншот и добавь сюда. Категории и проценты прочитаем сами.
            </Hint>
          )}
          {/* Recognize leads (the ritual's main path); manual is the honest
              fallback and creates the period straight away. The recognize
              button shows even with no files picked (disabled): it IS how
              one learns the screenshots can be read automatically. */}
          {recorded && (
            <div className="rounded-xl border border-acc/25 bg-acc/10 px-3 py-2.5">
              <p className="text-[11px] leading-snug font-medium text-tx2">
                Категории на {monthNameOf(monthISO)} уже добавлены: {existing.offer_count}{" "}
                {plural(existing.offer_count, "категория", "категории", "категорий")}. Исправить их можно на странице месяца.
              </p>
              <Btn type="button" className="mt-2 w-full" onClick={() => navigate(`/periods/${existing.id}`)}>
                Открыть категории
              </Btn>
            </div>
          )}
          <Btn
            type="button"
            disabled={recorded || recordedPeriods.isLoading || create.isPending || recognize.isPending || !clientID || files.length === 0}
            className="w-full"
            onClick={() => recognize.mutate()}
            title={files.length === 0 ? "Сначала приложи скриншоты выше" : undefined}
          >
            {recognize.isPending ? "Загрузка скриншотов…" : "Распознать"}
          </Btn>
          <Btn type="submit" variant="soft" disabled={recorded || recordedPeriods.isLoading || create.isPending || recognize.isPending || !clientID} className="w-full">
            {create.isPending ? "Создание…" : "Заполнить вручную"}
          </Btn>
          <p className="text-center text-[11px] font-medium text-tx4">Скриншоты читает наш сервер, около 30 секунд на каждый.</p>
          <ErrMsg error={create.error} />
          <ErrMsg error={recognizeError} />
        </form>
      </Card>
    </>
  );
}

function RecognizeFlow({ jobID }: { jobID: string }) {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const clients = useClients();
  // The store is the single source of truth — the shell chip reads the
  // same entry, so what you edit here and what it reports never diverge.
  const job = useRecognition(jobID);
  const state = job?.state ?? null;
  const persist = (s: JobState) => saveJob(jobID, s);
  const poll = useRecognitionPoll(job);

  // Leaving KEEPS the draft — the chip is what brings you back. Discarding
  // is a separate, explicit act.
  const backToForm = () => {
    const next = new URLSearchParams(params);
    next.delete("job");
    setParams(next, { replace: true });
  };
  const discard = () => {
    clearJob(jobID);
    backToForm();
  };
  // What was read before the stop goes to review; with nothing read there is
  // no draft to keep.
  const stop = useMutation({
    mutationFn: () => stopJob(jobID),
    onSuccess: (kept) => {
      if (!kept) discard();
    },
  });

  // What is being recognized — the wait is minutes long and the chip can
  // bring you back to it from anywhere, so the screen has to say which bank
  // client and which period the job belongs to. Read-only here; both are
  // editable one step later, on review.
  const client = (clients.data ?? []).find((c) => String(c.id) === state?.clientID);

  const header = (
    <div className="flex items-center gap-2.5">
      <BackButton small />
      <h1 className="min-w-0 flex-1 truncate text-lg font-extrabold tracking-tight">Распознавание</h1>
      {client && <BankBadge name={client.bank_name ?? ""} size={28} />}
    </div>
  );

  if (!state) {
    return (
      <>
        {header}
        <Card className="p-4" data-sid="CB-02.b">
          <p className="text-sm font-semibold">Черновик не найден</p>
          <p className="mt-1 text-[12px] font-medium text-tx3">
            Он уже сохранён, отменён или старше суток. Чтобы начать заново, скриншоты придётся выбрать ещё раз.
          </p>
          <Btn variant="soft" className="mt-3 w-full" onClick={backToForm}>
            Начать заново
          </Btn>
        </Card>
      </>
    );
  }

  if (state.rows == null) {
    const failed = poll.data?.status === "failed" || poll.data?.status === "cancelled";
    const notFound = poll.error instanceof ApiError && poll.error.status === 404;
    return (
      <>
        {header}
        <Card className="p-4" data-sid="CB-02.b">
          {failed || notFound || poll.error ? (
            <>
              <p className="text-sm font-semibold">Распознать не получилось</p>
              <p className="mt-1 text-[12px] font-medium text-tx3">
                {notFound
                  ? "Задание не найдено — истёк срок хранения или сервер перезапускался."
                  : (poll.data?.error ?? errorText(poll.error))}
              </p>
              <p className="mt-1 text-[12px] font-medium text-tx3">Категории всегда можно вписать вручную.</p>
              <Btn
                variant="soft"
                className="mt-3 w-full"
                onClick={() => {
                  // The status is unknown, not final: the job may still run.
                  if (!failed && !notFound) stopJob(jobID).catch(() => {});
                  discard();
                }}
              >
                Заполнить вручную
              </Btn>
            </>
          ) : (
            <div className="flex items-start gap-3">
              <ProgressRing done={poll.data?.done ?? 0} total={poll.data?.total ?? state.attachmentIDs.length} active />
              <div className="min-w-0 flex-1">
                <p className="text-sm font-semibold">Распознаём скриншоты</p>
                <p className="mt-0.5 text-[11px] font-medium text-tx3">
                  {[client && [client.bank_name, client.label].filter(Boolean).join(" · "), `категории на ${monthNameOf(state.start)}`]
                    .filter(Boolean)
                    .join(" · ")}
                </p>
                <p className="mt-0.5 text-[12px] font-semibold text-acc">{phaseCaption(poll.data)}</p>
                <p className="mt-0.5 text-[12px] font-medium text-tx3">
                  Локальная модель читает категории ≈30 секунд на скриншот. Можно уйти с экрана — плашка внизу покажет, когда будет
                  готово. Если закрыть приложение совсем, результат ждёт на сервере 30 минут.
                </p>
                <button
                  type="button"
                  disabled={stop.isPending}
                  className="mt-1.5 text-[11.5px] font-semibold text-tx4 underline"
                  onClick={() => stop.mutate()}
                >
                  {stop.isPending
                    ? "Останавливаем…"
                    : (poll.data?.done ?? 0) > 0
                      ? "Остановить и проверить, что уже прочитано"
                      : "Остановить распознавание"}
                </button>
                <ErrMsg error={stop.error} />
              </div>
            </div>
          )}
        </Card>
      </>
    );
  }

  // 7a: the partial-result gate — some screenshots were skipped, say so in
  // the same card before review. Nothing is written until review confirms;
  // the draft survives reload. Re-recognizing with extra screens stays out
  // (recognizer decision: no «дораспознать») — the re-shoot path starts
  // over from the form.
  const skippedIdx = (state.meta?.images ?? [])
    .map((im, i) => (im.skipped ? i : -1))
    .filter((i) => i >= 0);
  if (skippedIdx.length > 0 && !state.ackPartial) {
    const readCount = (state.rows ?? []).filter((r) => r.title.trim()).length;
    const list = skippedIdx.map((i) => i + 1).join(" и ");
    const skippedNotes = new Map<string, number[]>();
    for (const i of skippedIdx) {
      const note = state.meta?.images[i].note ?? "";
      skippedNotes.set(note, [...(skippedNotes.get(note) ?? []), i + 1]);
    }
    const allUnlike = skippedIdx.every((i) => state.meta?.images[i].screenType === "not_relevant");
    return (
      <>
        {header}
        <Card className="space-y-3 p-4" data-sid="CB-02.d">
          <div className="flex items-center gap-2.5">
            <div className="min-w-0 flex-1">
              <p className="text-[16px] font-extrabold tracking-tight">Категории на {monthNameOf(state.start)}</p>
              <p className="mt-0.5 text-[11px] font-semibold text-warn">распознавание · не всё получилось</p>
            </div>
            <span className="flex-none rounded-lg bg-inset px-2 py-1 text-[11px] font-bold text-tx3">
              {state.attachmentIDs.length} {plural(state.attachmentIDs.length, "скриншот", "скриншота", "скриншотов")}
            </span>
          </div>
          <div className="flex gap-2 overflow-x-auto">
            {state.attachmentIDs.map((aid, i) => (
              <div key={aid} className="relative flex-none">
                <img
                  src={attachmentURL(aid)}
                  alt={`скриншот ${i + 1}`}
                  className={`h-20 rounded-xl border object-cover ${skippedIdx.includes(i) ? "border-warn/40 opacity-50" : "border-brd"}`}
                />
                {skippedIdx.includes(i) && (
                  <span className="absolute -top-1.5 -right-1.5 flex h-5 w-5 items-center justify-center rounded-full border border-warn/40 bg-srf text-[10px] font-bold text-warn">
                    ✕
                  </span>
                )}
              </div>
            ))}
          </div>
          <p className="text-[12px] leading-snug font-medium text-tx2">
            {allUnlike
              ? `${skippedIdx.length === 1 ? `Скриншот ${list} не похож` : `Скриншоты ${list} не похожи`} на категории банка — возможно, это не тот экран или текст размыт. `
              : [...skippedNotes].map(([note, ns]) => `${ns.length === 1 ? "Скриншот" : "Скриншоты"} ${ns.join(", ")}: ${note}. `)}
            {readCount > 0
              ? `Из остальных ${readCount === 1 ? "прочитана 1 категория" : `прочитано ${readCount} ${plural(readCount, "категория", "категории", "категорий")}`}, черновик сохранён.`
              : "Прочитать не удалось ничего."}
          </p>
          {readCount > 0 ? (
            <>
              <Btn className="w-full" onClick={() => persist({ ...state, ackPartial: true })}>
                Продолжить с {readCount} {plural(readCount, "категорией", "категориями", "категориями")}
              </Btn>
              <Btn variant="ghost" className="w-full" onClick={discard}>
                Переснять заново
              </Btn>
            </>
          ) : (
            <Btn variant="soft" className="w-full" onClick={discard}>
              К форме — переснять или заполнить вручную
            </Btn>
          )}
          <p className="text-[10px] leading-snug font-medium text-tx4">
            Ничего не записано, пока не пройдена проверка распознанного.
          </p>
        </Card>
      </>
    );
  }

  return (
    <RecognizeReview
      jobID={jobID}
      state={state}
      persist={persist}
      discard={discard}
      client={(clients.data ?? []).find((c) => String(c.id) === state.clientID)}
      onCommitted={(periodID) => {
        qc.invalidateQueries({ queryKey: ["overview"] });
        qc.invalidateQueries({ queryKey: ["periods"] });
        qc.invalidateQueries({ queryKey: ["period", periodID] });
        // Titles the bank's list lacked became the user's own categories.
        qc.invalidateQueries({ queryKey: ["bank-categories"] });
        // The limits and descriptions are edited there. «Обзор» opens on the
        // same month afterwards.
        showSavedMonth(state.start, state.end);
        navigate(`/periods/${periodID}`, { replace: true });
      }}
    />
  );
}

function RecognizeReview({
  jobID,
  state,
  persist,
  discard,
  client,
  onCommitted,
}: {
  jobID: string;
  state: JobState;
  persist: (s: JobState) => void;
  discard: () => void;
  client?: { bank_id: number; bank_name?: string; label?: string | null; program_tier_id?: number | null };
  onCommitted: (periodID: number) => void;
}) {
  const rows = state.rows ?? [];
  const meta = state.meta;
  const firstMonth = useFirstMonth();
  const [viewing, setViewing] = useState<number | null>(null);
  const setRows = (next: ReviewRow[]) => persist({ ...state, rows: next });
  const patchRow = (key: number, patch: Partial<ReviewRow>) => setRows(rows.map((r) => (r.key === key ? { ...r, ...patch } : r)));

  // The draft carries ids, not presentation — resolve the emoji and the
  // canonical title from the catalog at render time, the same way the
  // period screen does. Resolving here (rather than storing it on the row)
  // is what keeps the icon correct after a manual re-pick too, since the
  // picker's onChange only ever writes ids back.
  const bankCats = useBankCategories(client?.bank_id);
  const canonicals = useCategories();
  const mappingOf = (row: ReviewRow) => {
    // The API already resolves a catalog row's emoji (own, else canonical).
    const bc = row.bankCategoryID != null ? (bankCats.data ?? []).find((r) => r.id === row.bankCategoryID) : undefined;
    const canonID = bc?.canonical_category_id ?? row.canonicalID;
    const canon = canonID != null ? (canonicals.data ?? []).find((c) => c.id === canonID) : undefined;
    return {
      emoji: bc?.emoji ?? canon?.emoji ?? null,
    };
  };

  // A new title that is word for word a common category starts linked to it.
  // Once per visit, so that unlinking it by hand stays.
  const linked = useRef(false);
  useEffect(() => {
    if (linked.current || canonicals.data == null) return;
    linked.current = true;
    const byTitle = new Map(canonicals.data.map((c) => [normalizeTitle(c.title_ru), c.id]));
    const next = rows.map((r) =>
      r.bankCategoryID == null && r.canonicalID == null ? { ...r, canonicalID: byTitle.get(normalizeTitle(r.title)) ?? null } : r,
    );
    if (next.some((r, i) => r.canonicalID !== rows[i].canonicalID)) setRows(next);
  });

  // Distinct slot counts across the screenshots: one value means they
  // agree (the server already prefilled it), more means a real conflict.
  const slotDisagreement = useMemo(
    () => [...new Set((state.meta?.slotCandidates ?? []).map((c) => c.value))],
    [state.meta],
  );

  // «На скриншотах — июль, записываем в август»: month names hinted by the
  // screenshots vs the months the period covers (a quarter covers three).
  // Warn-only; the target month never changes silently.
  const monthMismatch = useMemo(() => {
    const hints = parseMonthHints(state.meta?.periodTexts ?? []);
    if (hints.length === 0) return null;
    const covered = new Set<number>();
    let d = new Date(Number(state.start.slice(0, 4)), Number(state.start.slice(5, 7)) - 1, 1);
    const endD = new Date(Number(state.end.slice(0, 4)), Number(state.end.slice(5, 7)) - 1, 1);
    while (d <= endD) {
      covered.add(d.getMonth());
      d = new Date(d.getFullYear(), d.getMonth() + 1, 1);
    }
    const foreign = hints.filter((m) => !covered.has(m));
    if (foreign.length === 0 || foreign.length < hints.length) return null; // some hint agrees → no alarm
    return foreign.map((m) => monthNameOf(`0000-${String(m + 1).padStart(2, "0")}-01`)).join(", ");
  }, [state.meta, state.start, state.end]);

  // A selection dated today would fall outside a backfilled period —
  // mirror the Period screen's «задним числом» switch automatically.
  const backfill = !coversToday(state.start, state.end);

  const tierMap = useTierMap();
  const tierSlots = client?.program_tier_id != null ? (tierMap.data?.get(client.program_tier_id)?.tier.max_categories ?? null) : null;
  // The currency is the bank's: a card without a tariff has it too.
  const program = [...(tierMap.data?.values() ?? [])].find((t) => t.program.bank_id === client?.bank_id)?.program;
  const capText = (cap: string) => `${groupDigits(cap)} ${program?.currency_kind === "points" ? "баллов" : "₽"}`;
  const commit = useMutation({
    mutationFn: () => commitDraft(jobID, tierSlots, client!.bank_id),
    onSuccess: onCommitted,
  });

  const titledCount = rows.filter((r) => r.title.trim()).length;
  // Bonuses the bank grants by itself do not count against the limit.
  const pickedCount = rows.filter((r) => r.picked && r.title.trim() && r.kind === "regular").length;
  const pickLimit = state.slots ?? tierSlots;
  const partial = state.createdID != null;
  // An empty row is not saved, so nothing is asked of it.
  const lacksPercent = (r: ReviewRow) => (r.bankCategoryID != null || r.title.trim() !== "") && !hasPercent(r.percent);
  const lacking = rows.filter(lacksPercent).length;

  return (
    <>
      <div className="flex items-center gap-2.5">
        {/* Leaving keeps the draft — the shell chip brings you back. */}
        <BackButton small />
        <h1 className="min-w-0 flex-1 truncate text-lg font-extrabold tracking-tight">Проверь категории</h1>
      </div>

      <Card className="p-4" data-sid="CB-02.c">
        <div className="space-y-3">
          <div className="flex items-center gap-2.5">
            {client && <BankBadge name={client.bank_name ?? ""} />}
            <div className="min-w-0 flex-1">
              <p className="text-[16px] font-extrabold tracking-tight">Категории на {monthNameOf(state.start)}</p>
              <p className="mt-0.5 text-[11px] font-medium text-tx4">
                {client && [client.bank_name, client.label].filter(Boolean).join(" · ")}
              </p>
            </div>
            <span
              className={`flex-none rounded-lg px-2 py-1 text-[11px] font-bold ${pickLimit != null && pickedCount > pickLimit ? "bg-warn/10 text-warn" : "bg-inset text-tx3"}`}
            >
              выбрано {pickedCount}
              {pickLimit != null && ` из ${pickLimit}`}
            </span>
          </div>
          {/* Month check without date fields (3b): the verbatim screenshot
              hints are compared against the month being written — a warning
              to read, never a silent change of the target month. */}
          {monthMismatch && (
            <p className="flex items-center gap-2 rounded-[10px] border border-warn/35 bg-warn/5 px-2.5 py-2 text-[11px] leading-snug font-medium text-warn">
              <span className="h-[5px] w-[5px] flex-none rounded-full bg-warn" />
              На скриншотах — {monthMismatch}. Записываем в {monthNameOf(state.start)}: проверь, те ли это категории
            </p>
          )}
          {meta != null && meta.periodTexts.length > 0 && (
            <p className="text-[11px] font-medium text-tx3">На скриншотах: {meta.periodTexts.join(" · ")}</p>
          )}

          <Field label="Категорий можно выбрать">
            <Input
              type="number"
              min={1}
              inputMode="numeric"
              placeholder="как в тарифе"
              value={state.slots ?? ""}
              onChange={(e) => persist({ ...state, slots: e.target.value === "" ? null : Number(e.target.value) })}
            />
          </Field>
          {/* Only when the screenshots actually DISAGREE — several shots of
              one menu normally report the same number, and calling that
              «расходятся» was crying wolf. */}
          {slotDisagreement.length > 1 && (
            <div className="flex flex-wrap items-center gap-1.5 text-[11px] font-medium text-warn">
              <span>Скриншоты расходятся:</span>
              {slotDisagreement.map((v) => (
                <button
                  key={v}
                  type="button"
                  onClick={() => persist({ ...state, slots: v })}
                  className={`rounded-full border px-2 py-0.5 ${state.slots === v ? "border-acc font-bold text-acc" : "border-warn/50"}`}
                >
                  {v} ({(meta?.slotCandidates ?? [])
                    .filter((c) => c.value === v)
                    .map((c) => `скриншот ${c.source_image}`)
                    .join(", ")})
                </button>
              ))}
            </div>
          )}
        </div>
      </Card>

      {/* The screenshots themselves, which this screen never showed: every
          row below is a claim about one of these pictures, and the notes
          address them by number («скриншот 2»), so the strip is numbered to
          match. Reviewing a prefill without the source is guesswork. */}
      {state.attachmentIDs.length > 0 && (
        <Card className="p-3" data-sid="CB-02.g">
          <p className="mb-1.5 text-[10.5px] font-semibold tracking-[.06em] text-tx4 uppercase">
            Скриншоты
          </p>
          <div className="flex gap-2 overflow-x-auto">
            {state.attachmentIDs.map((aid, n) => (
              <button
                key={aid}
                type="button"
                onClick={() => setViewing(n)}
                className="relative flex-none"
                aria-label={`Открыть скриншот ${n + 1}`}
              >
                <img
                  src={attachmentURL(aid)}
                  alt={`скриншот ${n + 1}`}
                  className="h-20 rounded-xl border border-brd object-cover"
                />
                <span className="absolute bottom-1 left-1 rounded bg-black/60 px-1 text-[9px] font-bold text-white">
                  {n + 1}
                </span>
              </button>
            ))}
          </div>
        </Card>
      )}
      {viewing != null && (
        <Lightbox
          ids={state.attachmentIDs}
          startIndex={viewing}
          alt="скриншот из банка"
          onClose={() => setViewing(null)}
        />
      )}

      {meta != null && (meta.notes.length > 0 || meta.images.some((im) => im.skipped)) && (
        <Card className="p-3" data-sid="CB-02.d">
          {meta.notes.map((n, i) => (
            <p key={i} className="text-[11.5px] font-medium text-warn">
              ⚠ {n}
            </p>
          ))}
          <p className="mt-1 text-[10.5px] font-medium text-tx4">
            {meta.images
              .map((im, i) => `скриншот ${i + 1} — ${im.skipped ? `пропущен${im.note ? ` (${im.note})` : ""}` : im.screenType || "прочитан"}`)
              .join(" · ")}
          </p>
        </Card>
      )}

      {firstMonth && !partial && (
        <Hint title="Сверь с приложением банка" sid="CB-02.i">
          Отмечено то, что там уже выбрано. Если что-то не так, поправь галочку или процент.
        </Hint>
      )}

      <div className="space-y-2" data-sid="CB-02.e">
        {rows.map((row) => (
          <div key={row.key} className={`rounded-xl border p-2.5 ${row.needsReview || lacksPercent(row) ? "border-warn/60 bg-warn/5" : "border-brd bg-srf"}`}>
            <div className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={row.picked}
                onChange={(e) => patchRow(row.key, { picked: e.target.checked })}
                className="h-5 w-5 flex-none accent-[var(--t-acc)]"
                aria-label="выбрана в банке"
              />
              {/* The row IS its catalog row since 00039: a free-typed title
                  was a second vocabulary for the same thing, and one no MCC
                  board could answer for. A title read off a screenshot that
                  matched nothing is saved as the user's own category. */}
              <div className="min-w-0 flex-1">
                {client ? (
                  <CategoryPicker
                    bankID={client.bank_id}
                    bankName={client.bank_name ?? ""}
                    periodID={state.createdID ?? undefined}
                    suggestTitle={row.title}
                    suggestCanonicalID={row.canonicalID}
                    rememberNew
                    value={
                      row.bankCategoryID != null
                        ? {
                            bankCategoryID: row.bankCategoryID,
                            title: row.mappedTitle ?? row.title,
                            canonicalID: row.canonicalID,
                            kind: row.kind,
                            ...mappingOf(row),
                          }
                        : null
                    }
                    onChange={(v: PickedCategory) =>
                      patchRow(row.key, {
                        bankCategoryID: v.bankCategoryID ?? null,
                        canonicalID: v.canonicalID ?? null,
                        title: v.title,
                        mappedTitle: v.title,
                        ...(row.kind === "regular" && v.kind && v.kind !== "regular" ? { kind: v.kind } : {}),
                      })
                    }
                  />
                ) : null}
              </div>
              <div className="relative w-[64px] flex-none">
                <Input
                  inputMode="decimal"
                  value={row.percent}
                  onChange={(e) => patchRow(row.key, { percent: e.target.value })}
                  className="h-11 !py-0 !pl-2 !pr-6 text-right text-[13px]"
                />
                <span className="pointer-events-none absolute inset-y-0 right-2.5 flex items-center text-[12px] text-tx4">%</span>
              </div>
              <button
                type="button"
                onClick={() => setRows(rows.filter((r) => r.key !== row.key))}
                className="flex h-11 w-9 flex-none items-center justify-center rounded-xl border border-brd2 text-[14px] text-tx3"
                aria-label="убрать строку"
              >
                ✕
              </button>
            </div>

            {/* The bank's own subtitle is the only thing distinguishing two
                rows it lists under one title. It, the smallest purchase and the
                limit are shown to be checked against the screenshot; all three
                are edited in the saved month. */}
            {(row.kind !== "regular" || row.subtitle || row.min || row.cap) && (
              <div className="mt-2 pl-7 text-[11px] leading-snug text-tx3">
                {row.kind !== "regular" && <Badge tone="amber">{row.kind === "super" ? "барабан" : "спец"}</Badge>}
                {row.subtitle && <p>{row.subtitle}</p>}
                {row.min && <p className="mt-0.5 font-semibold text-tx2">покупка {leastPurchase({ min_amount: row.min })}</p>}
                {row.cap && <p className="mt-0.5 font-semibold text-tx2">кешбэк до {capText(row.cap)}</p>}
              </div>
            )}

            {lacksPercent(row) && (
              <p className="mt-1.5 text-[11px] font-medium text-warn">Впиши процент или убери строку.</p>
            )}
            {row.conflictPercents.length > 0 && (
              <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] font-medium text-warn">
                <span>процент на скриншотах:</span>
                {row.conflictPercents.map((p) => (
                  <button
                    key={p}
                    type="button"
                    onClick={() => patchRow(row.key, { percent: p })}
                    className={`rounded-full border px-2 py-0.5 ${row.percent === p ? "border-acc font-bold text-acc" : "border-warn/50"}`}
                  >
                    {p}%
                  </button>
                ))}
              </div>
            )}
            {row.conflictCaps.length > 0 && (
              <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px] font-medium text-warn">
                <span>лимит на скриншотах:</span>
                {row.conflictCaps.map((c) => (
                  <button
                    key={c}
                    type="button"
                    onClick={() => patchRow(row.key, { cap: c })}
                    className={`rounded-full border px-2 py-0.5 ${row.cap === c ? "border-acc font-bold text-acc" : "border-warn/50"}`}
                  >
                    до {capText(c)}
                  </button>
                ))}
              </div>
            )}

            {row.notes.map((n, i) => (
              <p key={i} className="mt-1 text-[11px] font-medium text-warn">
                ⚠ {n}
              </p>
            ))}
          </div>
        ))}

        <Btn
          type="button"
          variant="soft"
          className="w-full"
          onClick={() =>
            setRows([
              ...rows,
              {
                key: rows.reduce((m, r) => Math.max(m, r.key), 0) + 1,
                title: "",
                subtitle: "",
                percent: "",
                cap: "",
                min: "",
                kind: "regular",
                picked: false,
                bankCategoryID: null,
                canonicalID: null,
                mappedTitle: null,
                needsReview: false,
                notes: [],
                conflictPercents: [],
                conflictCaps: [],
              },
            ])
          }
        >
          + Добавить строку
        </Btn>
      </div>

      <Card className="p-4" data-sid="CB-02.f">
        <Btn type="button" disabled={commit.isPending || titledCount === 0 || lacking > 0 || client == null} className="w-full" onClick={() => commit.mutate()}>
          {commit.isPending
            ? "Сохранение…"
            : partial
              ? "Продолжить сохранение"
              : "Сохранить"}
        </Btn>
        {lacking > 0 && (
          <p className="mt-1.5 text-center text-[11px] font-medium text-warn">
            {lacking} {plural(lacking, "категория", "категории", "категорий")} без процента. Впиши его или убери эти строки.
          </p>
        )}
        <p className="mt-1.5 text-center text-[10.5px] font-medium text-tx4">
          {state.attachmentIDs.length > 0 ? `Скриншоты (${state.attachmentIDs.length}) сохранятся вместе с категориями. ` : ""}
          {backfill ? "Отметки запишутся задним числом. " : ""}
          {partial ? "" : "Ничего не сохранится, пока не нажмёшь. "}Черновик ждёт, даже если закрыть приложение.
        </p>
        {partial && commit.error != null && (
          <p className="mt-1 text-center text-[11px] font-medium text-warn">Часть уже записана — повторная попытка допишет остальное вместе с исправлениями.</p>
        )}
        <ErrMsg error={commit.error} />
        {/* Explicit discard: the only thing that throws the draft away —
            «назад» and closing the app both keep it. Blocked once a period
            exists, since abandoning then would strand a half-filled one. */}
        {!partial && (
          <button
            type="button"
            className="mt-3 w-full text-center text-[11.5px] font-semibold text-tx4 underline"
            onClick={() => {
              if (window.confirm("Удалить распознанный черновик? Скриншоты останутся загруженными.")) discard();
            }}
          >
            Удалить черновик
          </button>
        )}
      </Card>
    </>
  );
}
