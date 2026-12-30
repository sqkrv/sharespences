// The step waiting for a code from a letter: a registration, a new password or
// a new address. It is kept in localStorage because iOS may close the app
// while the person is reading Mail, and the code would then have no screen to
// go to. The code and the passwords are never stored.

export type EmailStep = {
  purpose: "registration" | "password" | "address";
  id: string;
  email: string;
  // When the last letter went out, for the countdown to the next one.
  sentAt: number;
  // What sign-in continues to (AuthState).
  from?: string;
  invite?: boolean;
};

const KEY = "email-code";
// The server forgets a step within a day; an hour is long enough to come back.
const KEEP_MS = 60 * 60_000;

export function readEmailStep(purpose: EmailStep["purpose"]): EmailStep | null {
  try {
    const step = JSON.parse(localStorage.getItem(KEY) ?? "null") as EmailStep | null;
    return step?.purpose === purpose && Date.now() - step.sentAt < KEEP_MS ? step : null;
  } catch {
    return null;
  }
}

export function saveEmailStep(step: EmailStep | null) {
  if (step) localStorage.setItem(KEY, JSON.stringify(step));
  else localStorage.removeItem(KEY);
}
