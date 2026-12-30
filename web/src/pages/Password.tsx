import { useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useLocation, useNavigate } from "react-router-dom";
import { api, unwrap } from "../api/client";
import { useSignedIn } from "../auth";
import { CodeField, fieldProblem, formError, Problem, Resend, TextBtn, useEmailStep } from "../components/EmailCode";
import { Btn, Card, ErrMsg, Field, Input } from "../components/ui";
import { PASSWORD_MIN, passwordError } from "../lib";
import { BrandMark, type AuthState } from "./Login";
import DevChip from "../dev/DevChip";

// SYS-07 — a new password for someone who can't sign in: the address, then the
// code from the letter together with the password.
export default function Password() {
  const navigate = useNavigate();
  const signedIn = useSignedIn();
  const location = useLocation();
  const { email: typed = "", ...way } = (location.state as (AuthState & { email?: string }) | null) ?? {};
  const [step, setStep] = useEmailStep("password");
  const [email, setEmail] = useState(step?.email ?? typed);
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [passwordDone, setPasswordDone] = useState(false);
  const passwordInput = useRef<HTMLInputElement>(null);
  const passwordProblem = passwordError(password, passwordDone);

  const send = useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/auth/password/forgot", { body: { email } })),
    onSuccess: (sent) => setStep({ purpose: "password", id: sent.id, email: sent.email, ...way, sentAt: Date.now() }),
  });
  const save = useMutation({
    mutationFn: async () =>
      unwrap(await api.POST("/api/v1/auth/password/reset", { body: { id: step!.id, code, new_password: password } })),
    onSuccess: (user) => signedIn(user, step!),
  });
  const emailProblem = fieldProblem(send.error, "email");

  return (
    <div className="mx-auto min-h-dvh max-w-sm p-4 pt-[calc(env(safe-area-inset-top)+2.5rem)]">
      <BrandMark />
      <Card className="p-5">
        {step ? (
          <form
            className="space-y-3"
            data-sid="SYS-07.b"
            onSubmit={(e) => {
              e.preventDefault();
              save.mutate();
            }}
          >
            <h1 className="text-xl font-extrabold tracking-tight">Новый пароль</h1>
            <p className="text-sm font-medium text-tx2">
              Отправили код на <b className="font-bold break-words text-tx">{step.email}</b>. Если письма нет, посмотри в спаме.
            </p>
            <CodeField
              value={code}
              onChange={(v) => {
                setCode(v);
                save.reset();
              }}
              onFull={() => passwordInput.current?.focus()}
              sentAt={step.sentAt}
              problem={fieldProblem(save.error, "code")}
            />
            <div>
              <Field label="Новый пароль">
                <Input
                  ref={passwordInput}
                  type="password"
                  required
                  minLength={PASSWORD_MIN}
                  value={password}
                  onChange={(e) => {
                    setPasswordDone(false);
                    setPassword(e.target.value);
                  }}
                  onBlur={() => setPasswordDone(true)}
                  autoComplete="new-password"
                  aria-invalid={passwordProblem !== ""}
                  aria-describedby="password-problem"
                  className={passwordProblem && "!border-warn"}
                />
              </Field>
              <Problem id="password-problem" text={passwordProblem} />
            </div>
            <Btn type="submit" className="w-full" disabled={save.isPending}>
              Сохранить и войти
            </Btn>
            <ErrMsg error={formError(save.error, "code")} />
            <p className="text-[12.5px] leading-snug font-medium text-tx3">На других устройствах придётся войти заново.</p>
            <div className="flex flex-col items-center">
              <Resend
                step={step}
                onSent={(s) => {
                  setStep(s);
                  setCode("");
                  save.reset();
                }}
              />
              <TextBtn
                onClick={() => {
                  setStep(null);
                  setCode("");
                  save.reset();
                }}
              >
                Изменить почту
              </TextBtn>
            </div>
          </form>
        ) : (
          <form
            className="space-y-3"
            data-sid="SYS-07.a"
            onSubmit={(e) => {
              e.preventDefault();
              send.mutate();
            }}
          >
            <h1 className="text-xl font-extrabold tracking-tight">Новый пароль</h1>
            <p className="text-sm font-medium text-tx2">Пришлём код на почту, с которой ты входишь.</p>
            <div>
              <Field label="Email">
                <Input
                  type="email"
                  required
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
            <Btn type="submit" className="w-full" disabled={send.isPending}>
              Получить код
            </Btn>
            <ErrMsg error={formError(send.error, "email")} />
            <div className="text-center">
              <TextBtn onClick={() => navigate("/login", { replace: true, state: way })}>Назад ко входу</TextBtn>
            </div>
          </form>
        )}
      </Card>
      <DevChip />
    </div>
  );
}
