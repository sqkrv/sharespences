import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { ApiError, api, unwrap } from "../api/client";
import { readEmailStep, saveEmailStep, type EmailStep } from "../emailCode";
import { ErrMsg, Field, Input } from "./ui";

// What is wrong with a field, in a line under it. The element stays when there
// is nothing to say, so a screen reader announces the text once it appears.
export function Problem({ id, text }: { id: string; text: string }) {
  return (
    <p id={id} aria-live="polite" className="text-[12px] leading-snug font-medium text-warn">
      {text && <span className="block pt-1.5">{text}</span>}
    </p>
  );
}

// The server's words about one field; the rest of an error goes to ErrMsg.
export function fieldProblem(error: unknown, field: string): string {
  if (!(error instanceof ApiError)) return "";
  return error.body?.errors?.find((e) => e.location === `body.${field}`)?.message ?? "";
}

// An error that no field on the form shows.
export function formError(error: unknown, ...fields: string[]): unknown {
  return fields.some((f) => fieldProblem(error, f)) ? null : error;
}

// The unfinished step of this screen, kept through a restart of the app.
export function useEmailStep(purpose: EmailStep["purpose"]) {
  const [step, setStep] = useState(() => readEmailStep(purpose));
  return [
    step,
    (next: EmailStep | null) => {
      saveEmailStep(next);
      setStep(next);
    },
  ] as const;
}

// onFull gets the code once all six digits are in, but only once per letter
// (`sentAt`): correcting a wrong code digit by digit fills the field again and
// again, and each try counts towards the limit.
export function CodeField({
  value,
  onChange,
  onFull,
  sentAt,
  problem,
}: {
  value: string;
  onChange: (code: string) => void;
  onFull: (code: string) => void;
  sentAt: number;
  problem: string;
}) {
  const filledFor = useRef(0);
  return (
    <div>
      <Field label="Код">
        {/* Digits are filtered here and not by maxLength, which would cut a
            code pasted with a space in it. */}
        <Input
          required
          value={value}
          onChange={(e) => {
            const code = e.target.value.replace(/\D/g, "").slice(0, 6);
            onChange(code);
            if (code.length < 6 || filledFor.current === sentAt) return;
            filledFor.current = sentAt;
            onFull(code);
          }}
          inputMode="numeric"
          autoComplete="one-time-code"
          pattern="[0-9]{6}"
          title="В коде 6 цифр"
          placeholder="000000"
          aria-invalid={problem !== ""}
          aria-describedby="code-problem"
          className={`!text-2xl !font-bold tracking-[.22em] tabular-nums ${problem && "!border-warn"}`}
        />
      </Field>
      <Problem id="code-problem" text={problem} />
    </div>
  );
}

const PAUSE_S = 60;

// «Отправить ещё раз», counting down first. onSent gets the step with the time
// of the new letter.
export function Resend({ step, onSent }: { step: EmailStep; onSent: (step: EmailStep) => void }) {
  const [now, setNow] = useState(Date.now);
  // A clock set back would otherwise stretch the pause.
  const left = Math.min(PAUSE_S, PAUSE_S - Math.floor((now - step.sentAt) / 1000));
  useEffect(() => {
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [step.sentAt]);
  const resend = useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/auth/code/resend", { body: { id: step.id } })),
    onSuccess: () => onSent({ ...step, sentAt: Date.now() }),
  });
  // A limit takes the button's place: pressing it again would not help.
  if (resend.error instanceof ApiError && resend.error.status === 429)
    return <p className="py-2 text-center text-sm font-medium text-tx3">{resend.error.message}</p>;
  if (left > 0) return <p className="py-2 text-center text-sm font-medium text-tx3">Отправить ещё раз через {left} с</p>;
  return (
    <>
      <TextBtn onClick={() => resend.mutate()} disabled={resend.isPending}>
        Отправить ещё раз
      </TextBtn>
      <ErrMsg error={resend.error} />
    </>
  );
}

export function TextBtn(props: React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return <button type="button" {...props} className={`px-1.5 py-2 text-sm font-semibold text-accl disabled:opacity-40 ${props.className ?? ""}`} />;
}
