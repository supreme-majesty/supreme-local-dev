import { useEffect, useMemo, useRef, useState } from "react";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { RefreshCw, Terminal as TerminalIcon, Trash2 } from "lucide-react";
import { type ProjectView } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { cn } from "@/lib/utils";

interface Props {
  project: ProjectView;
}

type ConnState = "connecting" | "connected" | "disconnected" | "error";

export function WebShell({ project }: Props) {
  const runningContainers = useMemo(
    () => (project.services ?? []).filter((s) => s.state === "running"),
    [project.services],
  );

  // Pick a sensible default container (prefer main app runtime over sidecars/workers).
  const defaultContainer = useMemo(() => {
    const preferred = runningContainers.find((s) => {
      const svc = s.service.toLowerCase();
      return (
        svc === "php" ||
        svc === "app" ||
        svc === "web" ||
        svc === "node" ||
        svc === "python" ||
        svc === "ruby" ||
        svc === "go" ||
        svc === "image" ||
        svc === "dockerfile" ||
        svc.startsWith("app-")
      );
    });
    return preferred?.name ?? runningContainers[0]?.name ?? "";
  }, [runningContainers]);

  const [selectedContainer, setSelectedContainer] = useState(defaultContainer);
  const [connState, setConnState] = useState<ConnState>("connecting");
  const [sessionKey, setSessionKey] = useState(0);

  const hostRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<XTerm | null>(null);
  const wsRef = useRef<WebSocket | null>(null);

  // Keep selected container valid when containers start/stop.
  useEffect(() => {
    if (!selectedContainer || !runningContainers.some((c) => c.name === selectedContainer)) {
      setSelectedContainer(defaultContainer);
    }
  }, [defaultContainer, runningContainers, selectedContainer]);

  const sendInput = (text: string) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(new TextEncoder().encode(text));
    }
  };

  useEffect(() => {
    if (!selectedContainer || !hostRef.current) return;

    const term = new XTerm({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: 'ui-monospace, SFMono-Regular, "JetBrains Mono", Menlo, Consolas, monospace',
      scrollback: 5000,
      theme: {
        background: "#0b0f19",
        foreground: "#e2e8f0",
        cursor: "#60a5fa",
        selectionBackground: "#2563eb66",
        black: "#1e293b",
        red: "#f87171",
        green: "#4ade80",
        yellow: "#facc15",
        blue: "#60a5fa",
        magenta: "#c084fc",
        cyan: "#22d3ee",
        white: "#f1f5f9",
      },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(hostRef.current);
    fit.fit();
    termRef.current = term;

    setConnState("connecting");
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const params = new URLSearchParams({
      container: selectedContainer,
      cols: String(Math.max(20, term.cols)),
      rows: String(Math.max(5, term.rows)),
    });
    const url = `${proto}//${window.location.host}/api/v2/projects/${encodeURIComponent(project.id)}/shell?${params}`;
    const ws = new WebSocket(url);
    ws.binaryType = "arraybuffer";
    wsRef.current = ws;

    const sendResize = () => {
      try {
        fit.fit();
      } catch {
        return;
      }
      if (ws.readyState === WebSocket.OPEN) {
        const cols = Math.max(20, Math.min(400, term.cols));
        const rows = Math.max(5, Math.min(150, term.rows));
        ws.send(JSON.stringify({ type: "resize", cols, rows }));
      }
    };

    // Support Ctrl+Shift+C / Ctrl+Shift+V for clipboard without interfering with Ctrl+C (SIGINT).
    term.attachCustomKeyEventHandler((ev) => {
      if (ev.type === "keydown" && ev.ctrlKey && ev.shiftKey) {
        const key = ev.key.toLowerCase();
        if (key === "c") {
          const sel = term.getSelection();
          if (sel) navigator.clipboard?.writeText(sel).catch(() => undefined);
          return false;
        }
        if (key === "v") {
          navigator.clipboard?.readText().then((txt) => {
            if (txt && ws.readyState === WebSocket.OPEN) {
              ws.send(encoder.encode(txt));
            }
          }).catch(() => undefined);
          return false;
        }
      }
      return true;
    });

    const encoder = new TextEncoder();
    const onDataDisposable = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(encoder.encode(data));
      }
    });

    let disposed = false;

    ws.onopen = () => {
      if (disposed) return;
      setConnState("connected");
      term.focus();
      sendResize();
    };
    ws.onmessage = (event) => {
      if (disposed) return;
      if (event.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(event.data));
      } else if (typeof event.data === "string") {
        term.write(event.data);
      }
    };
    ws.onerror = () => {
      if (!disposed) setConnState("error");
    };
    ws.onclose = (ev) => {
      if (disposed) return;
      setConnState("disconnected");
      if (ev.reason) {
        term.writeln(`\r\n\x1b[90m[${ev.reason}]\x1b[0m`);
      } else {
        term.writeln("\r\n\x1b[90m[Connection closed — click Reconnect to start a new shell]\x1b[0m");
      }
    };

    const ro = new ResizeObserver(() => {
      if (!disposed) sendResize();
    });
    ro.observe(hostRef.current);

    return () => {
      disposed = true;
      ro.disconnect();
      onDataDisposable.dispose();
      ws.close();
      wsRef.current = null;
      term.dispose();
      termRef.current = null;
    };
  }, [project.id, selectedContainer, sessionKey]);

  const hasPhp = (project.apps ?? []).some((a) => a.runtime === "php");
  const hasNode = (project.apps ?? []).some((a) => a.runtime === "node");

  if (runningContainers.length === 0) {
    return (
      <div className="rounded-lg border border-dashed border-[var(--border)] bg-[var(--card)] p-8 text-center space-y-2">
        <TerminalIcon size={28} className="mx-auto text-[var(--muted-foreground)] opacity-60" />
        <p className="text-sm font-medium text-[var(--foreground)]">No running containers</p>
        <p className="text-xs text-[var(--muted-foreground)]">
          Start this project first to open an interactive shell inside its containers.
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2">
        <div className="flex flex-wrap items-center gap-2.5">
          <label className="flex items-center gap-2 text-xs text-[var(--muted-foreground)]">
            <TerminalIcon size={14} className="text-blue-400" />
            <span>Container:</span>
            <select
              value={selectedContainer}
              onChange={(e) => setSelectedContainer(e.target.value)}
              className="rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1 text-xs font-mono text-[var(--foreground)]"
            >
              {runningContainers.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.service} ({c.name})
                </option>
              ))}
            </select>
          </label>
          <span
            className={cn(
              "inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-[11px] font-medium",
              connState === "connected"
                ? "bg-emerald-500/15 text-emerald-400"
                : connState === "connecting"
                ? "bg-amber-500/15 text-amber-400"
                : "bg-red-500/15 text-red-400",
            )}
          >
            <span
              className={cn(
                "w-1.5 h-1.5 rounded-full",
                connState === "connected"
                  ? "bg-emerald-400"
                  : connState === "connecting"
                  ? "bg-amber-400 animate-pulse"
                  : "bg-red-400",
              )}
            />
            {connState === "connected"
              ? "Connected"
              : connState === "connecting"
              ? "Connecting…"
              : connState === "error"
              ? "Error"
              : "Disconnected"}
          </span>
        </div>

        <div className="flex items-center gap-1.5">
          <Button
            size="sm"
            variant="ghost"
            onClick={() => termRef.current?.clear()}
            title="Clear terminal screen"
          >
            <Trash2 size={13} /> Clear
          </Button>
          <Button
            size="sm"
            variant="secondary"
            onClick={() => setSessionKey((k) => k + 1)}
            title="Start a fresh shell session"
          >
            <RefreshCw size={13} /> Reconnect
          </Button>
        </div>
      </div>

      {/* Quick command snippets */}
      <div className="flex flex-wrap items-center gap-1.5 text-xs">
        <span className="text-[var(--muted-foreground)] mr-1">Quick run:</span>
        {[
          ...(hasPhp ? ["php artisan tinker", "php artisan migrate:status", "composer dump-autoload"] : []),
          ...(hasNode ? ["npm run build", "node -v"] : []),
          "ls -la",
        ].map((cmd) => (
          <button
            key={cmd}
            type="button"
            disabled={connState !== "connected"}
            onClick={() => {
              sendInput(cmd + "\n");
              termRef.current?.focus();
            }}
            className="px-2 py-1 rounded border border-[var(--border)] bg-[var(--card)] font-mono text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:border-blue-500/40 disabled:opacity-40 transition-colors"
          >
            {cmd}
          </button>
        ))}
      </div>

      <div
        className="rounded-xl border border-[var(--border)] bg-[#0b0f19] p-2.5 shadow-inner overflow-hidden"
        style={{ height: "480px" }}
      >
        <div ref={hostRef} className="w-full h-full" />
      </div>
    </div>
  );
}

export default WebShell;

