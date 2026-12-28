import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { api, unwrap } from "../api/client";
import { purgeResponseCaches } from "../auth";
import { Btn, Card, Field, Input, ErrMsg, validityProps } from "../components/ui";
import { USERNAME_MAX, USERNAME_MIN, USERNAME_PATTERN, usernameError, usernameFromName } from "../lib";
import { BrandMark, LegalFooter, type AuthState } from "./Login";
import DevChip from "../dev/DevChip";

const PASSWORD_MIN = 8;

// What is wrong with a field, in a line under it. The element stays when there
// is nothing to say, so a screen reader announces the text once it appears.
function Problem({ id, text }: { id: string; text: string }) {
  return (
    <p id={id} aria-live="polite" className="text-[12px] leading-snug font-medium text-warn">
      {text && <span className="block pt-1.5">{text}</span>}
    </p>
  );
}

export default function Register() {
  const [form, setForm] = useState({ username: "", display_name: "", email: "", password: "" });
  const qc = useQueryClient();
  const navigate = useNavigate();
  const location = useLocation();
  const { from = "/", invite } = (location.state as AuthState | null) ?? {};
  // The логин follows the name until it is edited by hand.
  const [ownUsername, setOwnUsername] = useState(false);
  // Set on leaving either field, since a short name also makes a short логин,
  // and dropped again by the next edit.
  const [usernameDone, setUsernameDone] = useState(false);
  const usernameProblem = usernameError(form.username, usernameDone);
  const [passwordDone, setPasswordDone] = useState(false);
  const passwordProblem =
    passwordDone && form.password && form.password.length < PASSWORD_MIN ? `Нужно хотя бы ${PASSWORD_MIN} символов` : "";
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setForm((f) => ({ ...f, [k]: e.target.value }));
  // The логин field lowercases as it is typed rather than rejecting capitals:
  // the server folds case anyway, and mobile keyboards capitalize the first
  // letter — a field stricter than the server would fail on its own default.
  const setUsername = (e: React.ChangeEvent<HTMLInputElement>) => {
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
    onSuccess: async (user) => {
      // Registration signs in (server sets the session cookie). Same reason
      // as sign-in: whoever used this browser last may not have signed out.
      await purgeResponseCaches();
      // Whatever the previous account left in the query cache would otherwise
      // render for this one until each query refetched.
      qc.clear();
      qc.setQueryData(["me"], user);
      navigate(from, { replace: true, state: { claim: invite } });
      // A new account has no banks yet. The feed stays behind in history, so
      // «назад» leads there and not to this form.
      if (from === "/") navigate("/banks/new");
    },
  });

  return (
    <div className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center p-4">
      <BrandMark />
      <Card className="p-5">
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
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
          <Field label="Email">
            <Input type="email" required value={form.email} onChange={set("email")} autoComplete="email" />
          </Field>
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
          <ErrMsg error={register.error} />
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
