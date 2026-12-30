import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "../api/client";
import { useLogout, useMe } from "../auth";
import { CodeField, fieldProblem, formError, Problem, Resend, useEmailStep } from "../components/EmailCode";
import { Sheet } from "../components/Sheet";
import { BackButton, Btn, Card, ErrMsg, Field, Input } from "../components/ui";
import { PASSWORD_MIN } from "../lib";

function Buttons({ children, disabled, onClose }: { children: string; disabled: boolean; onClose: () => void }) {
  return (
    <div className="flex gap-2">
      <Btn type="submit" className="flex-1" disabled={disabled}>
        {children}
      </Btn>
      <Btn type="button" variant="ghost" onClick={onClose}>
        Отмена
      </Btn>
    </div>
  );
}

// SYS-08.n — the login is not here: friend search matches it exactly (CB-07)
// and the sidecar addresses roles by it, so a freed handle would be claimable
// by somebody else.
function NameSheet({ name, onClose }: { name: string; onClose: () => void }) {
  const qc = useQueryClient();
  const [value, setValue] = useState(name);
  const save = useMutation({
    mutationFn: async () => unwrap(await api.PATCH("/api/v1/auth/me", { body: { display_name: value.trim() } })),
    onSuccess: (me) => {
      qc.setQueryData(["me"], me);
      onClose();
    },
  });
  return (
    <Sheet onClose={onClose} title="Изменить имя" sid="SYS-08.n">
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <Field label="Имя">
          <Input required value={value} onChange={(e) => setValue(e.target.value)} maxLength={64} autoComplete="given-name" />
        </Field>
        <ErrMsg error={save.error} />
        <Buttons disabled={save.isPending || !value.trim()} onClose={onClose}>
          Сохранить
        </Buttons>
      </form>
    </Sheet>
  );
}

// SYS-08.e — the new address with the current password, then the code sent
// there. Until the code is entered the old address keeps working.
function EmailSheet({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [step, setStep] = useEmailStep("address");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const send = useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/auth/me/email", { body: { email, current_password: password } })),
    onSuccess: (sent) => setStep({ purpose: "address", id: sent.id, email: sent.email, sentAt: Date.now() }),
  });
  // «Отмена» drops the step. A tap beside the sheet only hides it: the code may
  // be on its way.
  const cancel = () => {
    setStep(null);
    onClose();
  };
  const confirm = useMutation({
    mutationFn: async (code: string) => unwrap(await api.POST("/api/v1/auth/me/email/confirm", { body: { id: step!.id, code } })),
    onSuccess: (me) => {
      qc.setQueryData(["me"], me);
      cancel();
    },
  });
  const emailProblem = fieldProblem(send.error, "email");
  const passwordProblem = fieldProblem(send.error, "current_password");
  return (
    <Sheet onClose={onClose} title="Сменить почту" sid="SYS-08.e">
      {step ? (
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            confirm.mutate(code);
          }}
        >
          <p className="text-sm font-medium text-tx2">
            Отправили код на <b className="font-bold break-words text-tx">{step.email}</b>.
          </p>
          <CodeField
            value={code}
            onChange={(v) => {
              setCode(v);
              confirm.reset();
            }}
            onFull={(full) => confirm.mutate(full)}
            sentAt={step.sentAt}
            problem={fieldProblem(confirm.error, "code")}
          />
          <ErrMsg error={formError(confirm.error, "code")} />
          <Buttons disabled={confirm.isPending} onClose={cancel}>
            Сменить почту
          </Buttons>
          <div className="text-center">
            <Resend
              step={step}
              onSent={(s) => {
                setStep(s);
                setCode("");
                confirm.reset();
              }}
            />
          </div>
        </form>
      ) : (
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            send.mutate();
          }}
        >
          <div>
            <Field label="Новая почта">
              <Input
                required
                type="email"
                value={email}
                onChange={(e) => {
                  setEmail(e.target.value);
                  send.reset();
                }}
                autoComplete="email"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                aria-invalid={emailProblem !== ""}
                aria-describedby="email-problem"
                className={emailProblem && "!border-warn"}
              />
            </Field>
            <Problem id="email-problem" text={emailProblem} />
          </div>
          <div>
            <Field label="Текущий пароль">
              <Input
                required
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(e) => {
                  setPassword(e.target.value);
                  send.reset();
                }}
                aria-invalid={passwordProblem !== ""}
                aria-describedby="current-password-problem"
                className={passwordProblem && "!border-warn"}
              />
            </Field>
            <Problem id="current-password-problem" text={passwordProblem} />
          </div>
          <ErrMsg error={formError(send.error, "email", "current_password")} />
          <Buttons disabled={send.isPending} onClose={cancel}>
            Получить код
          </Buttons>
        </form>
      )}
    </Sheet>
  );
}

// SYS-08.p — the current password proves the device, so other devices are
// left signed in: a session carries a user id, not a credential.
function PasswordSheet({ onClose }: { onClose: () => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const save = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/api/v1/auth/me/password", { body: { current_password: current, new_password: next } })),
    onSuccess: onClose,
  });
  return (
    <Sheet onClose={onClose} title="Смена пароля" sid="SYS-08.p">
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <Field label="Текущий пароль">
          <Input required type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
        </Field>
        <Field label="Новый пароль">
          <Input
            required
            type="password"
            autoComplete="new-password"
            minLength={PASSWORD_MIN}
            value={next}
            onChange={(e) => setNext(e.target.value)}
          />
        </Field>
        <p className="text-[11px] leading-snug font-medium text-tx4">От 8 символов. Другие устройства останутся в аккаунте.</p>
        <ErrMsg error={save.error} />
        <Buttons disabled={save.isPending || current === "" || next.length < PASSWORD_MIN} onClose={onClose}>
          Сохранить
        </Buttons>
      </form>
    </Sheet>
  );
}

const rowCls = "flex min-h-12 w-full items-center gap-3 border-brd text-left text-sm not-first:border-t";

function Row({ label, value, onClick }: { label: string; value?: string; onClick: () => void }) {
  return (
    <button type="button" className={rowCls} onClick={onClick}>
      <span className="flex-none font-semibold">{label}</span>
      <span className="min-w-0 flex-1 truncate text-right font-medium text-tx2">{value}</span>
      <span className="flex-none font-bold text-tx4" aria-hidden="true">
        ›
      </span>
    </button>
  );
}

export default function Account() {
  const me = useMe();
  const logout = useLogout();
  // A step left at its code reopens the sheet: the app may have been closed
  // while the person was reading the letter.
  const [pending] = useEmailStep("address");
  const [editing, setEditing] = useState<"name" | "email" | "password" | null>(pending && "email");
  const [copied, setCopied] = useState(false);
  if (!me.data) return null;
  const close = () => setEditing(null);
  return (
    <>
      <div className="flex items-center gap-3">
        <BackButton fallback="/services" />
        <h1 className="text-[25px] font-extrabold tracking-tight">Аккаунт</h1>
      </div>
      <Card className="px-4 py-0.5" data-sid="SYS-08.a">
        <Row label="Имя" value={me.data.display_name} onClick={() => setEditing("name")} />
        {/* The login is how friends find you (CB-07 searches the exact
            login and nothing else). */}
        <div className="border-t border-brd pb-2.5">
          <div className="flex min-h-11 items-center gap-3 text-sm">
            <span className="flex-none font-semibold">Логин</span>
            <span className="min-w-0 flex-1 text-right font-medium break-all text-tx2">@{me.data.username}</span>
            <button
              type="button"
              className="min-h-11 flex-none text-[13px] font-semibold text-accl"
              onClick={async () => {
                await navigator.clipboard.writeText(me.data.username);
                setCopied(true);
              }}
            >
              {copied ? "Скопировано" : "Скопировать"}
            </button>
          </div>
          <p className="-mt-1.5 text-[11px] leading-snug font-medium text-tx3">По нему тебя находят друзья</p>
        </div>
        <Row label="Почта" value={me.data.email} onClick={() => setEditing("email")} />
        <Row label="Пароль" onClick={() => setEditing("password")} />
      </Card>
      <Card className="px-4" data-sid="SYS-08.o">
        <button
          type="button"
          className="min-h-12 w-full text-left text-sm font-semibold text-warn disabled:opacity-40"
          disabled={logout.isPending}
          onClick={() => logout.mutate()}
        >
          Выйти
        </button>
      </Card>
      {/* Signing out ends a server session and clears the cached responses —
          neither happens without the network, and the tap used to look like
          it had worked. The session cookie is HttpOnly, so there is no
          local-only sign-out to fall back to: say it failed. */}
      <ErrMsg error={logout.error} />

      {editing === "name" && <NameSheet name={me.data.display_name} onClose={close} />}
      {editing === "email" && <EmailSheet onClose={close} />}
      {editing === "password" && <PasswordSheet onClose={close} />}
    </>
  );
}
