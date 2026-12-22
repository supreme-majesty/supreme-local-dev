import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from "react";
import { Check, Copy, KeyRound, Loader2 } from "lucide-react";
import { v2 } from "@/api/v2";
import { UNAUTHORIZED_EVENT } from "@/lib/fetch-interceptor";
import { queryClient } from "@/lib/react-query";
import { Button } from "@/components/ui/Button";

type State = "checking" | "signed-out" | "signed-in" | "unreachable";

const DEFAULT_CONTROL_PLANE_URL = "http://127.0.0.1:2025";
const CONTROL_PLANE_URL_KEY = "sld_control_plane_url";

function isTauriBundledOrigin(): boolean {
  const { hostname, protocol } = window.location;
  return hostname === "tauri.localhost" || protocol === "tauri:";
}

function loadControlPlaneUrl(): string {
  try {
    const saved = localStorage.getItem(CONTROL_PLANE_URL_KEY)?.trim();
    if (saved && /^https?:\/\//i.test(saved)) return saved.replace(/\/+$/, "");
  } catch {
    // Ignore storage errors
  }
  return DEFAULT_CONTROL_PLANE_URL;
}

/**
 * Shows the sign-in screen until the browser has a session, and again
 * whenever an API call answers 401 (expired session, server restarted).
 * When launched from the bundled Tauri desktop shell (tauri.localhost), probes
 * the local SLD control plane and hands off to it so same-origin cookies,
 * WebSockets, SSE, and previews all work natively.
 */
export function AuthGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<State>("checking");
  const [tokenCommand, setTokenCommand] = useState("");
  const [serverUrl, setServerUrl] = useState<string>(loadControlPlaneUrl);
  const tauriOrigin = isTauriBundledOrigin();

  const probeAndConnectTauri = useCallback(async (rawUrl: string) => {
    const clean = rawUrl.trim().replace(/\/+$/, "") || DEFAULT_CONTROL_PLANE_URL;
    if (!/^https?:\/\//i.test(clean)) {
      setState("unreachable");
      return;
    }
    try {
      localStorage.setItem(CONTROL_PLANE_URL_KEY, clean);
    } catch {
      // Ignore storage errors
    }
    setState("checking");
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 3000);
    try {
      // no-cors resolves whenever the local control plane accepts TCP+HTTP
      // (works with both current and older SLD containers), and rejects on
      // connection refused / timeout when the container is stopped.
      await fetch(`${clean}/api/health`, {
        mode: "no-cors",
        cache: "no-store",
        signal: controller.signal,
      });
      window.location.replace(clean);
    } catch {
      setState("unreachable");
    } finally {
      window.clearTimeout(timer);
    }
  }, []);

  const check = useCallback(() => {
    v2.authStatus()
      .then((s) => {
        if (s.token_command) setTokenCommand(s.token_command);
        setState(s.authenticated ? "signed-in" : "signed-out");
      })
      .catch(() => setState("unreachable"));
  }, []);

  const handleRetry = () => {
    if (tauriOrigin) {
      void probeAndConnectTauri(serverUrl);
    } else {
      check();
    }
  };

  useEffect(() => {
    if (tauriOrigin) {
      queueMicrotask(() => void probeAndConnectTauri(loadControlPlaneUrl()));
      return;
    }
    // A sign-in link (`sld token`) carries the token in the URL fragment, which
    // never reaches the server or its logs. Drop it from the address bar at
    // once, then sign in with it.
    const linkToken = new URLSearchParams(window.location.hash.slice(1)).get("token");
    if (linkToken) {
      window.history.replaceState(null, "", window.location.pathname + window.location.search);
      v2.login(linkToken)
        .then(() => queryClient.invalidateQueries())
        .catch(() => undefined)
        .finally(check);
    } else {
      check();
    }
    const onUnauthorized = () => setState("signed-out");
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, [tauriOrigin, probeAndConnectTauri, check]);

  if (state === "signed-in") return <>{children}</>;

  return (
    <div className="min-h-screen bg-[var(--background)] flex items-center justify-center p-4">
      <div className="w-full max-w-sm rounded-xl border border-[var(--border)] bg-[var(--card)] p-6 shadow-sm">
        <div className="flex items-center gap-3 mb-6">
          <div className="w-10 h-10 rounded-lg bg-gradient-to-br from-blue-500 to-indigo-600 flex items-center justify-center">
            <span className="text-white font-bold">S</span>
          </div>
          <div>
            <h1 className="text-lg font-semibold text-[var(--foreground)]">Supreme Local Dev</h1>
            <p className="text-xs text-[var(--muted-foreground)]">Sign in to manage your projects</p>
          </div>
        </div>
        {state === "checking" && (
          <div className="flex items-center gap-2 text-sm text-[var(--muted-foreground)]">
            <Loader2 className="animate-spin" size={16} />
            {tauriOrigin ? `Connecting to ${serverUrl}…` : "Connecting…"}
          </div>
        )}
        {state === "unreachable" && (
          <div className="space-y-3 text-sm">
            <p className="text-red-400">Cannot reach the SLD control plane.</p>
            <p className="text-[var(--muted-foreground)]">Check that the SLD container is running, then retry.</p>
            {tauriOrigin && (
              <div className="space-y-1">
                <label className="block text-xs text-[var(--muted-foreground)]" htmlFor="sld-server-url">
                  Control plane URL
                </label>
                <input
                  id="sld-server-url"
                  type="url"
                  value={serverUrl}
                  onChange={(e) => setServerUrl(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      void probeAndConnectTauri(serverUrl);
                    }
                  }}
                  placeholder={DEFAULT_CONTROL_PLANE_URL}
                  className="w-full h-9 px-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] font-mono text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
                />
              </div>
            )}
            <Button variant="secondary" onClick={handleRetry}>Retry</Button>
          </div>
        )}
        {state === "signed-out" && <SignInForm tokenCommand={tokenCommand} onSignedIn={() => { queryClient.invalidateQueries(); setState("signed-in"); }} />}
      </div>
    </div>
  );
}

function SignInForm({ tokenCommand, onSignedIn }: { tokenCommand: string; onSignedIn: () => void }) {
  const [token, setToken] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const command = tokenCommand || "docker exec <sld-container> sld token";

  const copyCommand = () => {
    navigator.clipboard?.writeText(command).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    }).catch(() => undefined);
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await v2.login(token.trim());
      onSignedIn();
    } catch {
      setError("That token was not accepted.");
    } finally {
      setBusy(false);
    }
  };

  return (
    <form onSubmit={submit} className="space-y-4">
      <label className="block text-sm font-medium text-[var(--foreground)]" htmlFor="sld-token">
        Admin token
      </label>
      <div className="relative">
        <KeyRound size={16} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
        <input
          id="sld-token"
          type="password"
          autoComplete="current-password"
          autoFocus
          value={token}
          onChange={(e) => setToken(e.target.value)}
          className="w-full h-10 pl-9 pr-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          placeholder="Paste your admin token"
        />
      </div>
      {error && <p className="text-sm text-red-400">{error}</p>}
      <Button type="submit" className="w-full" loading={busy} disabled={!token.trim()}>
        Sign in
      </Button>
      <div className="space-y-1.5 text-xs text-[var(--muted-foreground)] leading-relaxed">
        <p>Lost it? Run this on your machine for a new token and a sign-in link:</p>
        <div className="flex items-center gap-2">
          <code className="flex-1 min-w-0 truncate px-2 py-1 rounded bg-[var(--secondary)] text-[var(--foreground)]" title={command}>
            {command}
          </code>
          <button
            type="button"
            onClick={copyCommand}
            className="shrink-0 inline-flex items-center gap-1 px-2 py-1 rounded border border-[var(--border)] hover:bg-[var(--secondary)]"
            aria-label="Copy command"
          >
            {copied ? <Check size={12} /> : <Copy size={12} />}
            {copied ? "Copied" : "Copy"}
          </button>
        </div>
      </div>
    </form>
  );
}
