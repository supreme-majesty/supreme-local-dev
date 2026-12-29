import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { invoke, isTauri } from "@tauri-apps/api/core";
import { Check, Copy, FolderOpen, KeyRound, Loader2, Play, Sparkles } from "lucide-react";
import { v2 } from "@/api/v2";
import { UNAUTHORIZED_EVENT } from "@/lib/fetch-interceptor";
import { queryClient } from "@/lib/react-query";
import { Button } from "@/components/ui/Button";

type State = "checking" | "auto-signing-in" | "signed-out" | "signed-in" | "unreachable";

interface DesktopDockerStatus {
  docker_installed: boolean;
  docker_running: boolean;
  container_name: string | null;
  container_running: boolean;
  default_workspace: string;
  error: string | null;
}

const DEFAULT_CONTROL_PLANE_URL = "http://127.0.0.1:2025";
const CONTROL_PLANE_URL_KEY = "sld_control_plane_url";
const MANUAL_SIGNOUT_KEY = "sld_manual_signout";

function isTauriBundledOrigin(): boolean {
  const { hostname, protocol } = window.location;
  return hostname === "tauri.localhost" || protocol === "tauri:";
}

function hasTauriIpc(): boolean {
  try {
    return isTauri();
  } catch {
    return false;
  }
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

function extractContainerName(tokenCommand: string): string | null {
  const match = tokenCommand.match(/^docker\s+exec\s+([a-zA-Z0-9][a-zA-Z0-9_.-]*)\s+sld\s+token\b/);
  return match ? match[1] : null;
}

async function pingHealth(baseUrl: string, timeoutMs = 3000): Promise<boolean> {
  const controller = new AbortController();
  const timer = window.setTimeout(() => controller.abort(), timeoutMs);
  try {
    // Prefer CORS-verified /api/health so we confirm this is genuinely SLD
    // rather than an unrelated server listening on the port.
    const res = await fetch(`${baseUrl}/api/health`, {
      mode: "cors",
      cache: "no-store",
      signal: controller.signal,
    });
    if (!res.ok) return false;
    const data = (await res.json().catch(() => null)) as { status?: string } | null;
    return data?.status === "ok";
  } catch {
    // Fallback for older SLD containers that predate Tauri CORS headers on /api/health.
    try {
      const fbController = new AbortController();
      const fbTimer = window.setTimeout(() => fbController.abort(), 1500);
      try {
        await fetch(`${baseUrl}/api/health`, {
          mode: "no-cors",
          cache: "no-store",
          signal: fbController.signal,
        });
        return true;
      } finally {
        window.clearTimeout(fbTimer);
      }
    } catch {
      return false;
    }
  } finally {
    window.clearTimeout(timer);
  }
}

/**
 * Shows the sign-in screen until the browser has a session, and again
 * whenever an API call answers 401 (expired session, server restarted).
 *
 * Inside the native Tauri desktop app:
 * - On the bundled origin (tauri.localhost), probes the local SLD control
 *   plane and hands off to it — or offers 1-click container startup if SLD
 *   is not running yet.
 * - On the local control plane origin, offers automatic 1-click Docker
 *   sign-in via Tauri IPC so desktop users never need to paste a token.
 */
export function AuthGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<State>("checking");
  const [tokenCommand, setTokenCommand] = useState("");
  const [serverUrl, setServerUrl] = useState<string>(loadControlPlaneUrl);
  const [dockerStatus, setDockerStatus] = useState<DesktopDockerStatus | null>(null);
  const [workspacePath, setWorkspacePath] = useState("");
  const [startingSld, setStartingSld] = useState(false);
  const [startError, setStartError] = useState("");
  const [showCustomUrl, setShowCustomUrl] = useState(false);
  const [autoSignInError, setAutoSignInError] = useState("");
  const autoAttemptedRef = useRef(false);

  const tauriOrigin = isTauriBundledOrigin();
  const desktopIpc = hasTauriIpc();

  const refreshDockerStatus = useCallback(async () => {
    if (!desktopIpc) return;
    try {
      const status = await invoke<DesktopDockerStatus>("desktop_docker_status");
      setDockerStatus(status);
      setWorkspacePath((prev) => prev || status.default_workspace || "");
    } catch {
      // Ignore if Tauri command is unavailable
    }
  }, [desktopIpc]);

  const probeAndConnectTauri = useCallback(
    async (rawUrl: string) => {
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
      setStartError("");
      const reachable = await pingHealth(clean, 3000);
      if (reachable) {
        window.location.replace(clean);
        return;
      }
      await refreshDockerStatus();
      setState("unreachable");
    },
    [refreshDockerStatus],
  );

  const handleStartSldContainer = async () => {
    setStartingSld(true);
    setStartError("");
    try {
      await invoke<string>("desktop_start_sld", {
        workspacePath: workspacePath.trim() || null,
      });
      const target = serverUrl.trim().replace(/\/+$/, "") || DEFAULT_CONTROL_PLANE_URL;
      // Wait up to 45s for the freshly started container to listen on /api/health
      for (let i = 0; i < 45; i++) {
        if (await pingHealth(target, 1500)) {
          window.location.replace(target);
          return;
        }
        await new Promise((r) => window.setTimeout(r, 1000));
      }
      setStartError("SLD container started, but did not respond on /api/health yet. Click Retry in a moment.");
      await refreshDockerStatus();
    } catch (err) {
      setStartError(typeof err === "string" ? err : err instanceof Error ? err.message : "Failed to start SLD.");
      await refreshDockerStatus();
    } finally {
      setStartingSld(false);
    }
  };

  const signInWithDesktopDocker = useCallback(
    async (cmdHint?: string) => {
      setAutoSignInError("");
      setState("auto-signing-in");
      try {
        const containerName = extractContainerName(cmdHint ?? tokenCommand);
        const token = await invoke<string>("desktop_fetch_token", { containerName });
        await v2.login(token.trim());
        try {
          sessionStorage.removeItem(MANUAL_SIGNOUT_KEY);
        } catch {
          // Ignore storage errors
        }
        queryClient.invalidateQueries();
        setState("signed-in");
      } catch (err) {
        const msg =
          typeof err === "string"
            ? err
            : err instanceof Error
              ? err.message
              : "Automatic sign-in failed.";
        setAutoSignInError(msg);
        setState("signed-out");
      }
    },
    [tokenCommand],
  );

  const check = useCallback(() => {
    v2.authStatus()
      .then((s) => {
        if (s.token_command) setTokenCommand(s.token_command);
        if (s.authenticated) {
          try {
            sessionStorage.removeItem(MANUAL_SIGNOUT_KEY);
          } catch {
            // Ignore storage errors
          }
          setState("signed-in");
          return;
        }

        let manualSignOut = false;
        try {
          manualSignOut = sessionStorage.getItem(MANUAL_SIGNOUT_KEY) === "1";
        } catch {
          // Ignore storage errors
        }

        if (desktopIpc && !manualSignOut && !autoAttemptedRef.current) {
          autoAttemptedRef.current = true;
          void signInWithDesktopDocker(s.token_command);
          return;
        }
        setState("signed-out");
      })
      .catch(() => {
        if (desktopIpc) void refreshDockerStatus();
        setState("unreachable");
      });
  }, [desktopIpc, signInWithDesktopDocker, refreshDockerStatus]);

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
          <img
            src="/sld-logo.png"
            alt="Supreme Local Dev"
            className="w-10 h-10 rounded-xl flex-shrink-0 select-none shadow-md"
          />
          <div>
            <h1 className="text-lg font-semibold text-[var(--foreground)]">Supreme Local Dev</h1>
            <p className="text-xs text-[var(--muted-foreground)]">Sign in to manage your projects</p>
          </div>
        </div>
        {(state === "checking" || state === "auto-signing-in") && (
          <div className="flex items-center gap-2 text-sm text-[var(--muted-foreground)]">
            <Loader2 className="animate-spin" size={16} />
            {state === "auto-signing-in"
              ? "Signing in via Docker…"
              : tauriOrigin
                ? `Connecting to ${serverUrl}…`
                : "Connecting…"}
          </div>
        )}
        {state === "unreachable" && (
          <div className="space-y-4 text-sm">
            {desktopIpc && dockerStatus ? (
              !dockerStatus.docker_installed ? (
                <div className="space-y-2">
                  <p className="font-medium text-[var(--foreground)]">Docker is required</p>
                  <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
                    Install and start Docker Desktop (or OrbStack / Docker Engine), then click Retry.
                  </p>
                </div>
              ) : !dockerStatus.docker_running ? (
                <div className="space-y-2">
                  <p className="font-medium text-amber-400">Docker isn&apos;t running yet</p>
                  <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
                    Start Docker Desktop on your machine, then click Retry.
                  </p>
                  {dockerStatus.error && (
                    <p className="text-[11px] font-mono text-[var(--muted-foreground)] break-words">
                      {dockerStatus.error}
                    </p>
                  )}
                </div>
              ) : dockerStatus.container_name && dockerStatus.container_running ? (
                <div className="space-y-2">
                  <p className="font-medium text-[var(--foreground)]">
                    SLD container is starting…
                  </p>
                  <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
                    <code className="text-[var(--foreground)]">{dockerStatus.container_name}</code> is running,
                    but <code className="text-[var(--foreground)]">{serverUrl}</code> isn&apos;t answering yet.
                    Wait a moment and click Retry, or verify the port below.
                  </p>
                </div>
              ) : dockerStatus.container_name && !dockerStatus.container_running ? (
                <div className="space-y-3">
                  <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
                    Your SLD container (<code className="text-[var(--foreground)]">{dockerStatus.container_name}</code>) is stopped.
                  </p>
                  <Button
                    className="w-full"
                    loading={startingSld}
                    onClick={() => void handleStartSldContainer()}
                  >
                    <Play size={15} />
                    Start SLD ({dockerStatus.container_name})
                  </Button>
                </div>
              ) : (
                <div className="space-y-3">
                  <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
                    Start the SLD control plane container in Docker to manage your local projects.
                  </p>
                  <div className="space-y-1.5">
                    <label
                      className="flex items-center gap-1.5 text-xs font-medium text-[var(--foreground)]"
                      htmlFor="sld-workspace-path"
                    >
                      <FolderOpen size={13} className="text-[var(--muted-foreground)]" />
                      Projects folder
                    </label>
                    <input
                      id="sld-workspace-path"
                      type="text"
                      value={workspacePath}
                      onChange={(e) => setWorkspacePath(e.target.value)}
                      placeholder={dockerStatus.default_workspace || "~/Projects"}
                      className="w-full h-9 px-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] font-mono text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
                    />
                  </div>
                  <Button
                    className="w-full"
                    loading={startingSld}
                    onClick={() => void handleStartSldContainer()}
                  >
                    <Play size={15} />
                    {startingSld ? "Starting SLD container…" : "Start SLD Container"}
                  </Button>
                </div>
              )
            ) : (
              <div className="space-y-2">
                <p className="text-red-400">Cannot reach the SLD control plane.</p>
                <p className="text-[var(--muted-foreground)]">
                  Check that the SLD container is running, then retry.
                </p>
              </div>
            )}

            {startError && <p className="text-xs text-red-400 leading-relaxed">{startError}</p>}

            {tauriOrigin && (
              <div className="pt-1 border-t border-[var(--border)] space-y-2">
                <button
                  type="button"
                  onClick={() => setShowCustomUrl((v) => !v)}
                  className="text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] transition-colors"
                >
                  {showCustomUrl ? "Hide custom server URL" : "Use a custom server URL…"}
                </button>
                {showCustomUrl && (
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
              </div>
            )}

            <Button variant="secondary" className="w-full" disabled={startingSld} onClick={handleRetry}>
              Retry
            </Button>
          </div>
        )}
        {state === "signed-out" && (
          <SignInForm
            tokenCommand={tokenCommand}
            desktopIpc={desktopIpc}
            autoSignInError={autoSignInError}
            onDesktopSignIn={() => void signInWithDesktopDocker()}
            onSignedIn={() => {
              try {
                sessionStorage.removeItem(MANUAL_SIGNOUT_KEY);
              } catch {
                // Ignore storage errors
              }
              queryClient.invalidateQueries();
              setState("signed-in");
            }}
          />
        )}
      </div>
    </div>
  );
}

function SignInForm({
  tokenCommand,
  desktopIpc,
  autoSignInError,
  onDesktopSignIn,
  onSignedIn,
}: {
  tokenCommand: string;
  desktopIpc: boolean;
  autoSignInError: string;
  onDesktopSignIn: () => void;
  onSignedIn: () => void;
}) {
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
      {desktopIpc && (
        <div className="space-y-2">
          <Button type="button" className="w-full" onClick={onDesktopSignIn}>
            <Sparkles size={15} />
            Sign in automatically
          </Button>
          {autoSignInError && (
            <p className="text-xs text-amber-400 leading-relaxed">{autoSignInError}</p>
          )}
          <div className="relative py-1">
            <div className="absolute inset-0 flex items-center">
              <div className="w-full border-t border-[var(--border)]" />
            </div>
            <div className="relative flex justify-center text-[11px] uppercase">
              <span className="bg-[var(--card)] px-2 text-[var(--muted-foreground)]">
                or paste admin token
              </span>
            </div>
          </div>
        </div>
      )}

      <label className="block text-sm font-medium text-[var(--foreground)]" htmlFor="sld-token">
        Admin token
      </label>
      <div className="relative">
        <KeyRound size={16} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
        <input
          id="sld-token"
          type="password"
          autoComplete="current-password"
          autoFocus={!desktopIpc}
          value={token}
          onChange={(e) => setToken(e.target.value)}
          className="w-full h-10 pl-9 pr-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          placeholder="Paste your admin token"
        />
      </div>
      {error && <p className="text-sm text-red-400">{error}</p>}
      <Button
        type="submit"
        variant={desktopIpc ? "secondary" : "primary"}
        className="w-full"
        loading={busy}
        disabled={!token.trim()}
      >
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
