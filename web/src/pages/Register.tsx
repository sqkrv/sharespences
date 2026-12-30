import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { api, unwrap } from "../api/client";
import { useSignedIn } from "../auth";
import { CodeField, fieldProblem, formError, Problem, Resend, TextBtn, useEmailStep } from "../components/EmailCode";
import { Btn, Card, Field, Input, ErrMsg, validityProps } from "../components/ui";
import {
  PASSWORD_MIN,
  passwordError,
  USERNAME_MAX,
  USERNAME_MIN,
  USERNAME_PATTERN,
  usernameError,
  usernameFromName,
} from "../lib";
import { BrandMark, LegalFooter, type AuthState } from "./Login";
import DevChip from "../dev/DevChip";

export default function Register() {
  const [step, setStep] = useEmailStep("registration");
  const [form, setForm] = useState({ username: "", display_name: "", email: step?.email ?? "", password: "" });
  const [code, setCode] = useState("");
  const signedIn = useSignedIn();
  const navigate = useNavigate();
  const location = useLocation();
  const { from = "/", invite } = (location.state as AuthState | null) ?? {};
  // The логин follows the name until it is edited by hand.
  const [ownUsername, setOwnUsername] = useState(false);
  // Set on leaving either field, since a short name also makes a short логин,
  // and dropped again by the next edit.
  const [usernameDone, setUsernameDone] = useState(false);
  const [passwordDone, setPasswordDone] = useState(false);
  const passwordProblem = passwordError(form.password, passwordDone);
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setForm((f) => ({ ...f, [k]: e.target.value }));
  // The логин field lowercases as it is typed rather than rejecting capitals:
  // the server folds case anyway, and mobile keyboards capitalize the first
  // letter — a field stricter than the server would fail on its own default.
  const setUsername = (e: React.ChangeEvent<HTMLInputElement>) => {
    forgetTaken();
    setOwnUsername(e.target.value !== "");
    setUsernameDone(false);
    setForm((f) => ({ ...f, username: e.target.value.toLowerCase() }));
  };
  const setName = (e: React.ChangeEvent<HTMLInputElement>) => {
    const name = e.target.value;
    setUsernameDone(false);
    setForm((f) => ({ ...f, display_name: name, ...(ownUsername ? {} : { username: usernameFromName(name) }) }));
  };

  const register = useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/auth/register", { body: form })),
    onSuccess: (sent) => setStep({ purpose: "registration", id: sent.id, email: sent.email, from, invite, sentAt: Date.now() }),
  });
  const confirm = useMutation({
    mutationFn: async (code: string) => unwrap(await api.POST("/api/v1/auth/register/confirm", { body: { id: step!.id, code } })),
    onSuccess: async (user) => {
      await signedIn(user, step!);
      // A new account has no banks yet. The feed stays behind in history, so
      // «назад» leads there and not to this form.
      if ((step!.from ?? "/") === "/") navigate("/banks/new");
    },
    onError: (error) => {
      // The логин or the address was taken while the letter was on its way:
      // back to the form, which shows it under the field.
      if (fieldProblem(error, "username") || fieldProblem(error, "email")) setStep(null);
    },
  });
  // Either request may answer that a field is taken; the later answer counts.
  const taken = (field: string) => fieldProblem(register.error, field) || fieldProblem(confirm.error, field);
  const forgetTaken = () => {
    register.reset();
    confirm.reset();
  };
  const usernameProblem = usernameError(form.username, usernameDone) || taken("username");
  const emailProblem = taken("email");

  if (step)
    return (
      <div className="mx-auto min-h-dvh max-w-sm p-4 pt-[calc(env(safe-area-inset-top)+2.5rem)]">
        <BrandMark />
        <Card className="p-5" data-sid="SYS-02.c">
          <form
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              confirm.mutate(code);
            }}
          >
            <h1 className="text-xl font-extrabold tracking-tight">Введи код из письма</h1>
            <p className="text-sm font-medium text-tx2">
              Отправили письмо на <b className="font-bold break-words text-tx">{step.email}</b>. Если его нет, посмотри в спаме.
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
            <Btn type="submit" className="w-full" disabled={confirm.isPending}>
              Подтвердить
            </Btn>
            <ErrMsg error={formError(confirm.error, "code")} />
            <div className="flex flex-col items-center">
              <Resend
                step={step}
                onSent={(s) => {
                  setStep(s);
                  setCode("");
                  confirm.reset();
                }}
              />
              <TextBtn
                onClick={() => {
                  setStep(null);
                  setCode("");
                  confirm.reset();
                }}
              >
                Изменить почту
              </TextBtn>
            </div>
          </form>
        </Card>
        <DevChip />
      </div>
    );

  return (
    <div className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center p-4">
      <BrandMark />
      <Card className="p-5">
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            confirm.reset();
            register.mutate();
          }}
        >
          <h1 className="text-xl font-extrabold tracking-tight">Создай аккаунт</h1>
          <Field label="Имя">
            <Input
              required
              maxLength={64}
              value={form.display_name}
              onChange={setName}
              onBlur={() => setUsernameDone(true)}
              autoComplete="given-name"
            />
          </Field>
          <div>
            <Field label="Логин">
              <Input
                required
                value={form.username}
                onChange={setUsername}
                onBlur={() => setUsernameDone(true)}
                autoComplete="username"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                minLength={USERNAME_MIN}
                maxLength={USERNAME_MAX}
                pattern={USERNAME_PATTERN}
                // validityProps shows this title when the form is sent with a
                // логин the pattern refuses.
                title={usernameError(form.username, true)}
                aria-invalid={usernameProblem !== ""}
                aria-describedby="username-problem"
                className={usernameProblem && "!border-warn"}
              />
            </Field>
            <Problem id="username-problem" text={usernameProblem} />
          </div>
          <div>
            <Field label="Email">
              <Input
                type="email"
                required
                value={form.email}
                onChange={(e) => {
                  forgetTaken();
                  set("email")(e);
                }}
                autoComplete="email"
                aria-invalid={emailProblem !== ""}
                aria-describedby="email-problem"
                className={emailProblem && "!border-warn"}
              />
            </Field>
            <Problem id="email-problem" text={emailProblem} />
          </div>
          <div>
            <Field label="Пароль">
              <Input
                type="password"
                required
                minLength={PASSWORD_MIN}
                value={form.password}
                onChange={(e) => {
                  setPasswordDone(false);
                  set("password")(e);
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
          {/*
            The tick accepts the Соглашение only. Processing rests on that
            contract (п. 5 ч. 1 ст. 6 ФЗ-152), so no consent is asked for; one
            would have to be separate from other documents anyway (ст. 9 ч. 1).
            The policy is linked in the footer below the card.
            `required` lets the browser block the submit — no state, no wiring.
          */}
          <label className="flex items-center gap-2.5 pt-1 text-[12px] leading-snug font-medium text-tx3">
            {/*
              Not the shared <Input> — that one carries the text-field styling.
              It only borrows the validity handlers, so the browser's own
              «Please check this box…» is replaced by Russian here too.
            */}
            <input
              type="checkbox"
              required
              {...validityProps<HTMLInputElement>()}
              className="h-4 w-4 flex-none accent-[var(--t-acc)]"
            />
            <span>
              Принимаю{" "}
              <a className="font-semibold text-accl" href="/terms" target="_blank" rel="noreferrer">
                Пользовательское соглашение
              </a>
            </span>
          </label>
          <Btn type="submit" className="w-full" disabled={register.isPending}>
            Создать аккаунт
          </Btn>
          <ErrMsg error={formError(register.error, "username", "email")} />
          <p className="text-center text-sm font-medium text-tx3">
            Уже есть аккаунт?{" "}
            <Link className="font-semibold text-accl" to="/login" state={location.state}>
              Войти
            </Link>
          </p>
        </form>
      </Card>
      <LegalFooter />
      <DevChip />
    </div>
  );
}
