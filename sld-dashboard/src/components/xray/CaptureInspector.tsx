import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Loader2, Radar, RotateCw, Trash2, AlertTriangle } from "lucide-react";
import { v2, type ShareCapture } from "@/api/v2";
import { cn } from "@/lib/utils";

interface ReplayResult {
  status: number;
  duration_ms: number;
  content_type: string;
  location?: string;
  body_preview: string;
  truncated?: boolean;
}

function prettyBody(c: ShareCapture): string {
  if (!c.body) return "";
  if (
    (c.content_type || "").includes("json") ||
    c.body.trimStart().startsWith("{")
  ) {
    try {
      return JSON.stringify(JSON.parse(c.body), null, 2);
    } catch {
      /* not JSON after all */
    }
  }
  return c.body;
}

const statusClass = (s: number) =>
  s >= 500
    ? "text-red-400"
    : s >= 400
      ? "text-amber-400"
      : s >= 300
        ? "text-blue-400"
        : "text-emerald-400";

/**
 * Requests captured on Share tunnels (Share → Capture): full bodies and
 * webhook signature headers, replayable against the local app with the
 * exact original payload.
 */
export function CaptureInspector({
  site,
  search,
}: {
  site?: string;
  search: string;
}) {
  const queryClient = useQueryClient();
  const queryKey = ["v2", "xray", "captures", site ?? ""];
  const {
    data: captures = [],
    isLoading,
    error,
  } = useQuery({
    queryKey,
    queryFn: () => v2.xrayCaptures(site),
    refetchInterval: 3000,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return captures;
    return captures.filter((c) =>
      [
        c.method,
        c.uri,
        c.site,
        c.domain,
        c.body,
        ...Object.keys(c.headers ?? {}),
      ]
        .join(" ")
        .toLowerCase()
        .includes(q),
    );
  }, [captures, search]);

  const selected = captures.find((c) => c.id === selectedId) ?? null;

  const clear = async () => {
    await v2.clearXrayCaptures(site);
    setSelectedId(null);
    queryClient.invalidateQueries({ queryKey: ["v2", "xray", "captures"] });
  };

  return (
    <div className="flex-1 flex gap-4 min-h-0">
      <div className="w-1/2 flex flex-col bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-hidden">
        <div className="flex items-center justify-between px-4 py-2.5 border-b border-[var(--border)]">
          <span className="text-xs text-[var(--muted-foreground)]">
            {site ? (
              <>
                Captured on{" "}
                <span className="font-mono text-[var(--foreground)]">
                  {site}
                </span>{" "}
                ·{" "}
                <Link
                  to="/xray?mode=captures"
                  className="text-blue-400 hover:underline"
                >
                  all shares
                </Link>
              </>
            ) : (
              "Captured on all shares"
            )}{" "}
            · newest first · memory only
          </span>
          <button
            onClick={clear}
            disabled={captures.length === 0}
            className="flex items-center gap-1 text-xs text-[var(--muted-foreground)] hover:text-red-400 disabled:opacity-40"
            title="Forget captured requests"
          >
            <Trash2 size={13} /> Clear
          </button>
        </div>
        <div className="flex-1 overflow-y-auto">
          {isLoading && (
            <p className="p-4 text-sm text-[var(--muted-foreground)]">
              Loading…
            </p>
          )}
          {error && (
            <p className="p-4 text-sm text-red-400">
              {(error as Error).message}
            </p>
          )}
          {!isLoading && !error && filtered.length === 0 && (
            <div className="p-8 text-center text-sm text-[var(--muted-foreground)] space-y-2">
              <Radar size={28} className="mx-auto opacity-50" />
              <p>
                No captured requests{search ? " match this search" : " yet"}.
              </p>
              <p className="text-xs">
                On the{" "}
                <Link to="/share" className="text-blue-400 hover:underline">
                  Share
                </Link>{" "}
                page, turn on{" "}
                <span className="text-[var(--foreground)]">Capture</span> for a
                tunnel. Every POST/PUT/PATCH/DELETE sent to its public URL (e.g.
                a Stripe or Paystack webhook) shows up here with its body and
                signature headers.
              </p>
            </div>
          )}
          {filtered.map((c) => (
            <button
              key={c.id}
              onClick={() => setSelectedId(c.id)}
              className={cn(
                "w-full text-left px-4 py-2.5 border-b border-[var(--border)] hover:bg-[var(--card-hover)] transition-colors",
                selectedId === c.id && "bg-blue-500/10",
              )}
            >
              <div className="flex items-center gap-2 text-sm">
                <span className="font-mono font-semibold w-14 shrink-0">
                  {c.method}
                </span>
                <span
                  className={cn(
                    "font-mono text-xs w-9 shrink-0",
                    statusClass(c.status),
                  )}
                >
                  {c.status}
                </span>
                <span className="font-mono truncate flex-1">{c.uri}</span>
              </div>
              <div className="flex items-center gap-2 text-[11px] text-[var(--muted-foreground)] mt-0.5 pl-16">
                <span>{new Date(c.time).toLocaleTimeString()}</span>
                <span>·</span>
                <span className="truncate">{c.site}</span>
                {Object.keys(c.headers ?? {}).length > 0 && (
                  <span className="text-amber-400 truncate">
                    · {Object.keys(c.headers ?? {}).join(", ")}
                  </span>
                )}
              </div>
            </button>
          ))}
        </div>
      </div>

      <div className="w-1/2 bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-y-auto">
        {selected ? (
          <CaptureDetail key={selected.id} capture={selected} />
        ) : (
          <div className="h-full flex items-center justify-center text-sm text-[var(--muted-foreground)] p-8 text-center">
            Select a captured request to see its body and headers, then replay
            it against your local app.
          </div>
        )}
      </div>
    </div>
  );
}

function CaptureDetail({ capture }: { capture: ShareCapture }) {
  const [body, setBody] = useState(() => capture.body);
  const [replaying, setReplaying] = useState(false);
  const [result, setResult] = useState<ReplayResult | null>(null);
  const [replayError, setReplayError] = useState<string | null>(null);
  const headers = capture.headers ?? {};

  const replay = async () => {
    setReplaying(true);
    setResult(null);
    setReplayError(null);
    try {
      const res = await v2.xrayReplay({
        host: capture.domain,
        method: capture.method,
        uri: capture.uri,
        // It arrived over the HTTPS tunnel: keep the app's view of scheme and host.
        scheme: "https",
        public_host: capture.public_host,
        content_type: capture.content_type || undefined,
        body: body || undefined,
        headers: Object.keys(headers).length > 0 ? headers : undefined,
      });
      setResult(res);
    } catch (e) {
      setReplayError((e as Error).message);
    } finally {
      setReplaying(false);
    }
  };

  const edited = body !== capture.body;

  return (
    <div className="p-4 space-y-4 text-sm">
      <div>
        <div className="flex items-center gap-2">
          <span className="font-mono font-semibold">{capture.method}</span>
          <span className="font-mono break-all">{capture.uri}</span>
        </div>
        <p className="text-xs text-[var(--muted-foreground)] mt-1">
          {new Date(capture.time).toLocaleString()} · {capture.public_host} →{" "}
          {capture.domain || "?"} ·{" "}
          <span className={statusClass(capture.status)}>{capture.status}</span>{" "}
          in {capture.duration_ms} ms
        </p>
      </div>

      <section>
        <h3 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)] mb-1.5">
          Headers
        </h3>
        <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 font-mono text-xs space-y-0.5">
          {capture.content_type && (
            <div>content-type: {capture.content_type}</div>
          )}
          {capture.user_agent && <div>user-agent: {capture.user_agent}</div>}
          {Object.entries(headers).map(([k, v]) => (
            <div key={k} className="break-all">
              <span className="text-amber-400">{k}</span>: {v}
            </div>
          ))}
          {Object.keys(headers).length === 0 && (
            <div className="text-[var(--muted-foreground)]">
              No webhook signature headers.
            </div>
          )}
        </div>
      </section>

      <section>
        <div className="flex items-center justify-between mb-1.5">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
            Body ({capture.body_bytes} bytes)
          </h3>
          <span className="flex items-center gap-2">
            {body &&
              body === capture.body &&
              prettyBody(capture) !== capture.body && (
                <button
                  className="text-xs text-blue-400 hover:underline"
                  onClick={() => setBody(prettyBody(capture))}
                >
                  Pretty-print
                </button>
              )}
            {edited && (
              <button
                className="text-xs text-blue-400 hover:underline"
                onClick={() => setBody(capture.body)}
              >
                Reset to original
              </button>
            )}
          </span>
        </div>
        {capture.body_truncated ? (
          <p className="flex items-center gap-1.5 text-xs text-amber-400">
            <AlertTriangle size={13} /> The body was larger than 1 MB, so it was
            not captured.
          </p>
        ) : (
          <textarea
            value={body}
            onChange={(e) => setBody(e.target.value)}
            spellCheck={false}
            rows={Math.min(18, Math.max(4, body.split("\n").length))}
            className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 font-mono text-xs focus:outline-none focus:ring-2 focus:ring-blue-500/20"
          />
        )}
        {edited && (
          <p className="text-[11px] text-amber-400 mt-1">
            Edited: signature headers no longer match this body, so signature
            checks will fail.
          </p>
        )}
      </section>

      <button
        onClick={replay}
        disabled={replaying || !capture.domain}
        className="w-full flex items-center justify-center gap-2 px-4 py-2 rounded-lg bg-blue-500 text-white text-sm font-medium hover:bg-blue-600 disabled:opacity-50"
      >
        {replaying ? (
          <Loader2 size={15} className="animate-spin" />
        ) : (
          <RotateCw size={15} />
        )}
        {replaying
          ? "Replaying…"
          : `Replay ${capture.method} to ${capture.domain || "app"}`}
      </button>

      {replayError && <p className="text-xs text-red-400">{replayError}</p>}
      {result && (
        <section className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 space-y-1.5">
          <div className="text-xs">
            <span
              className={cn(
                "font-mono font-semibold",
                statusClass(result.status),
              )}
            >
              {result.status}
            </span>{" "}
            in {result.duration_ms} ms{" "}
            {result.content_type && (
              <span className="text-[var(--muted-foreground)]">
                · {result.content_type}
              </span>
            )}
            {result.location && (
              <span className="text-[var(--muted-foreground)]">
                {" "}
                · → {result.location}
              </span>
            )}
          </div>
          <pre className="max-h-64 overflow-auto text-[11px] font-mono whitespace-pre-wrap break-all">
            {result.body_preview}
            {result.truncated && "\n… (truncated)"}
          </pre>
        </section>
      )}
    </div>
  );
}
