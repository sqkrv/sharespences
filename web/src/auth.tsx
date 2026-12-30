import { useEffect, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Navigate, useLocation, useNavigate } from "react-router-dom";
import { api, unwrap, ApiError, type Schemas } from "./api/client";
import { readEmailStep, saveEmailStep } from "./emailCode";
import { clearAllRecognitions } from "./recognition";
import { Spinner, ErrMsg } from "./components/ui";

// The runtime cache holding this user's API responses — must match cacheName
// in web/vite.config.ts. Only this one is personal: `legal` holds the public
// policy pages, and Workbox's own precache holds the app shell.
const API_CACHE = "api-v1";

// purgeResponseCaches drops the cached API responses. The service worker keeps
// read endpoints NetworkFirst with ignoreVary (scs stamps Vary: Cookie, which
// would otherwise defeat the cache — docs/specs/pwa.md), so entries are keyed
// by URL alone and carry no notion of whose data they hold. Logout clears them;
// sign-in has to clear them too, because a user who just closes the tab never
// triggers logout, and a slow network on the next sign-in would then answer
// from their data.
//
// ⚠️ Deliberately NOT `caches.keys()` — that also returns Workbox's precache
// (app shell, hashed assets, the bundled font) and the `legal` cache. Workbox
// only repopulates the precache during a service-worker `install`, which does
// not re-run for an already-activated worker, so wiping it breaks offline
// launch until the next deploy.
//
// Recognition drafts are left to logout: they are the user's own unfinished
// work, and a returning user would lose it.
export async function purgeResponseCaches() {
  if (!("caches" in window)) return;
  await caches.delete(API_CACHE);
}

export function useMe() {
  return useQuery({
    queryKey: ["me"],
    queryFn: async () => unwrap(await api.GET("/api/v1/auth/me")),
    retry: false,
    staleTime: 5 * 60_000,
  });
}

// RequireAuth gates the app shell: 401 → /login (the session cookie is
// HttpOnly; the API answer is the only source of truth). The interrupted
// location rides along as router state — in memory only, never storage —
// so an invite link (/friends/join/:token) survives the login round-trip.
// The gate's own pending and error states render INSTEAD of the Shell, so
// they are the one place in the app that has to clear the status bar itself:
// a standalone PWA draws edge-to-edge (viewport-fit=cover, index.html) and an
// unpadded page starts underneath the clock. The Shell pads its <main> the
// same way; these two never reached it.
function OutsideShell({ children }: { children: ReactNode }) {
  // Additive for the same reason as the Shell: content on the status bar's
  // edge sits inside the scroll-edge blur iOS draws there.
  return <div className="mx-auto max-w-md px-4 pt-[calc(env(safe-area-inset-top)+1rem)]">{children}</div>;
}

// An installed app always starts at «/», so a step left at its code is
// reopened from there, once per start.
let started = false;

export function RequireAuth({ children }: { children: ReactNode }) {
  const me = useMe();
  const location = useLocation();
  const resume = !started && location.pathname === "/";
  useEffect(() => {
    if (!me.isPending) started = true;
  }, [me.isPending]);
  if (me.isPending)
    return (
      <OutsideShell>
        <Spinner />
      </OutsideShell>
    );
  if (me.isError) {
    if (me.error instanceof ApiError && me.error.status === 401) {
      if (resume && readEmailStep("registration")) return <Navigate to="/register" replace />;
      if (resume && readEmailStep("password")) return <Navigate to="/password" replace />;
      // Signed in until a moment ago means a returning user: straight to the
      // form. Anyone else first reads what the app is.
      return <Navigate to={me.data ? "/login" : "/welcome"} replace state={{ from: location.pathname + location.search }} />;
    }
    // A failed refetch keeps the account already loaded. Replacing the app
    // with the error would throw away whatever is typed on the open screen.
    if (me.data == null) {
      return (
        <OutsideShell>
          <ErrMsg error={me.error} />
        </OutsideShell>
      );
    }
  }
  if (resume && readEmailStep("address")) return <Navigate to="/account" replace />;
  return children;
}

// useSignedIn takes over after the server has signed someone in, whichever way
// they came: by password, by registering or by setting a new password.
export function useSignedIn() {
  const qc = useQueryClient();
  const navigate = useNavigate();
  return async (user: Schemas["UserDTO"], { from = "/", invite }: { from?: string; invite?: boolean }) => {
    // A previous user may have closed the tab without signing out, leaving
    // their responses in the offline cache (keyed by URL only) — drop them
    // before this session can be served from them.
    await purgeResponseCaches();
    // Whatever the previous account left in the query cache would otherwise
    // render for this one until each query refetched.
    qc.clear();
    qc.setQueryData(["me"], user);
    saveEmailStep(null);
    navigate(from, { replace: true, state: { claim: invite } });
  };
}

export function useLogout() {
  const qc = useQueryClient();
  const navigate = useNavigate();
  return useMutation({
    mutationFn: async () => unwrap(await api.POST("/api/v1/auth/logout")),
    onSuccess: async () => {
      qc.clear();
      // Same rule for recognition drafts: they hold the bank client, the
      // screenshot ids and the read menu itself.
      clearAllRecognitions();
      saveEmailStep(null);
      // Offline-read caches hold personal data (держатели, last-4) — they
      // must not survive logout on a shared device (docs/specs/pwa.md).
      await purgeResponseCaches();
      navigate("/login");
    },
  });
}
