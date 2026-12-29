import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, KeyRound, Layers, RefreshCw, Search, Trash2, AlertTriangle } from "lucide-react";
import { v2, type RedisKeySummary } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

function formatTTL(ttl: number): string {
  if (ttl === -1) return "no expiry";
  if (ttl < 0) return "expired";
  if (ttl < 60) return `${ttl}s`;
  if (ttl < 3600) return `${Math.floor(ttl / 60)}m ${ttl % 60}s`;
  return `${Math.floor(ttl / 3600)}h ${Math.floor((ttl % 3600) / 60)}m`;
}

function formatRedisValue(val: unknown): string {
  if (typeof val === "string") {
    const trimmed = val.trimStart();
    if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
      try {
        return JSON.stringify(JSON.parse(val), null, 2);
      } catch {
        /* plain string */
      }
    }
    return val;
  }
  try {
    return JSON.stringify(val, null, 2);
  } catch {
    return String(val);
  }
}

const typeBadge: Record<string, string> = {
  string: "bg-blue-500/15 text-blue-400 border-blue-500/30",
  hash: "bg-purple-500/15 text-purple-400 border-purple-500/30",
  list: "bg-emerald-500/15 text-emerald-400 border-emerald-500/30",
  set: "bg-amber-500/15 text-amber-400 border-amber-500/30",
  zset: "bg-pink-500/15 text-pink-400 border-pink-500/30",
};

export default function RedisBrowser() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [instance, setInstance] = useState("");
  const [db, setDb] = useState(0);
  const [matchInput, setMatchInput] = useState("*");
  const [match, setMatch] = useState("*");
  const [cursor, setCursor] = useState("0");
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [confirmFlush, setConfirmFlush] = useState(false);
  const [busy, setBusy] = useState(false);

  const instancesQuery = useQuery({
    queryKey: ["v2", "redis", "instances"],
    queryFn: v2.redisInstances,
    refetchInterval: 15000,
  });
  const instances = useMemo(() => instancesQuery.data?.instances ?? [], [instancesQuery.data?.instances]);

  useEffect(() => {
    if (instances.length === 0) return;
    const stillExists = instance && instances.some((i) => i.id === instance);
    if (!stillExists) {
      const running = instances.find((i) => i.state === "running") ?? instances[0];
      setInstance(running.id);
    }
  }, [instances, instance]);

  const keysQuery = useQuery({
    queryKey: ["v2", "redis", "keys", instance, db, match, cursor],
    queryFn: () => v2.redisKeys({ instance, db, match, cursor }),
    enabled: Boolean(instance),
    refetchInterval: 10000,
  });

  const detailQuery = useQuery({
    queryKey: ["v2", "redis", "key", instance, db, selectedKey],
    queryFn: () => v2.redisKey(instance, db, selectedKey!),
    enabled: Boolean(instance && selectedKey),
  });

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ["v2", "redis", "keys"] });
    if (selectedKey) {
      queryClient.invalidateQueries({ queryKey: ["v2", "redis", "key", instance, db, selectedKey] });
    }
  };

  const handleDeleteKey = async (key: string) => {
    setBusy(true);
    try {
      await v2.redisDeleteKey(instance, db, key);
      if (selectedKey === key) setSelectedKey(null);
      success("Key deleted", key);
      refresh();
    } catch (e) {
      toastError("Could not delete key", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const handleFlush = async () => {
    setBusy(true);
    try {
      await v2.redisFlushDB(instance, db);
      setConfirmFlush(false);
      setSelectedKey(null);
      setCursor("0");
      success("Redis DB flushed", `${instance} (db ${db})`);
      refresh();
    } catch (e) {
      toastError("Could not flush DB", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const keys: RedisKeySummary[] = keysQuery.data?.keys ?? [];
  const nextCursor = keysQuery.data?.next_cursor ?? "0";

  return (
    <div className="flex flex-col h-[calc(100vh-var(--topbar-height)-2rem)] space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 bg-[var(--card)] p-4 rounded-xl border border-[var(--border)]">
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-lg bg-red-500/10 flex items-center justify-center text-red-400">
            <Layers size={22} />
          </div>
          <div>
            <h1 className="text-xl font-bold">Redis Browser</h1>
            <p className="text-xs text-[var(--muted-foreground)]">
              Non-blocking key explorer, cache &amp; queue inspector
              {keysQuery.data && (
                <>
                  {" · "}
                  <span className="font-mono text-[var(--foreground)]">{keysQuery.data.dbsize} keys</span>
                  {keysQuery.data.used_memory && ` · ${keysQuery.data.used_memory} used`}
                </>
              )}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <select
            value={instance}
            onChange={(e) => {
              setInstance(e.target.value);
              setSelectedKey(null);
              setCursor("0");
            }}
            className="h-9 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs text-[var(--foreground)]"
            aria-label="Redis instance"
          >
            {instances.length === 0 && <option value="">No Redis running</option>}
            {instances.map((i) => (
              <option key={i.id} value={i.id}>
                {i.label} ({i.state})
              </option>
            ))}
          </select>

          <select
            value={db}
            onChange={(e) => {
              setDb(Number(e.target.value));
              setSelectedKey(null);
              setCursor("0");
            }}
            className="h-9 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono text-[var(--foreground)]"
            aria-label="Redis DB index"
          >
            {Array.from({ length: 16 }, (_, i) => (
              <option key={i} value={i}>
                db{i}
              </option>
            ))}
          </select>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              setCursor("0");
              setMatch(matchInput.trim() || "*");
            }}
            className="relative"
          >
            <Search size={14} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
            <input
              value={matchInput}
              onChange={(e) => setMatchInput(e.target.value)}
              placeholder="Pattern (e.g. queues:*)"
              className="h-9 w-48 pl-8 pr-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-mono text-[var(--foreground)]"
            />
          </form>

          <Button size="sm" variant="secondary" onClick={refresh} disabled={!instance}>
            <RefreshCw size={14} /> Refresh
          </Button>

          {confirmFlush ? (
            <div className="flex items-center gap-1">
              <Button size="sm" variant="danger" onClick={handleFlush} loading={busy}>
                <AlertTriangle size={13} /> Confirm Flush db{db}
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setConfirmFlush(false)}>
                Cancel
              </Button>
            </div>
          ) : (
            <Button
              size="sm"
              variant="ghost"
              disabled={!instance || busy}
              onClick={() => setConfirmFlush(true)}
              title={`Delete every key in db${db}`}
            >
              <Trash2 size={14} /> Flush DB
            </Button>
          )}
        </div>
      </div>

      {instancesQuery.isLoading ? (
        <div className="p-8 text-center text-sm text-[var(--muted-foreground)]">Discovering Redis instances…</div>
      ) : instances.length === 0 ? (
        <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-10 text-center space-y-2 text-sm text-[var(--muted-foreground)]">
          <Layers size={32} className="mx-auto opacity-50" />
          <p className="font-medium text-[var(--foreground)]">No Redis containers found</p>
          <p className="text-xs">Start Redis on the Plugins page or enable services.redis in a project&apos;s .sld/config.yaml.</p>
        </div>
      ) : (
        <div className="flex-1 flex gap-4 min-h-0">
          {/* Keys list */}
          <div className="w-1/2 flex flex-col bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-hidden">
            <div className="flex items-center justify-between px-4 py-2 border-b border-[var(--border)] text-xs text-[var(--muted-foreground)]">
              <span>
                Showing {keys.length} key{keys.length === 1 ? "" : "s"} matching <code className="font-mono">{match}</code>
              </span>
              <div className="flex items-center gap-2">
                {cursor !== "0" && (
                  <button onClick={() => setCursor("0")} className="text-blue-400 hover:underline">
                    First page
                  </button>
                )}
                {nextCursor !== "0" && (
                  <button onClick={() => setCursor(nextCursor)} className="text-blue-400 hover:underline">
                    Next page →
                  </button>
                )}
              </div>
            </div>

            <div className="flex-1 overflow-y-auto">
              {keysQuery.isLoading && <p className="p-4 text-sm text-[var(--muted-foreground)]">Scanning keys…</p>}
              {keysQuery.error && <p className="p-4 text-sm text-red-400">{(keysQuery.error as Error).message}</p>}
              {!keysQuery.isLoading && !keysQuery.error && keys.length === 0 && (
                <div className="p-10 text-center text-sm text-[var(--muted-foreground)]">
                  <KeyRound size={24} className="mx-auto mb-2 opacity-50" />
                  No keys in db{db} matching <code className="font-mono">{match}</code>.
                </div>
              )}
              {keys.map((k) => (
                <button
                  key={k.key}
                  onClick={() => setSelectedKey(k.key)}
                  className={cn(
                    "w-full text-left px-4 py-2.5 border-b border-[var(--border)] hover:bg-[var(--card-hover)] flex items-center justify-between gap-2 transition-colors",
                    selectedKey === k.key && "bg-blue-500/10",
                  )}
                >
                  <span className="font-mono text-xs text-[var(--foreground)] truncate">{k.key}</span>
                  <span className="flex items-center gap-2 shrink-0">
                    <span
                      className={cn(
                        "text-[10px] font-mono uppercase px-1.5 py-0.5 rounded border",
                        typeBadge[k.type] || "border-[var(--border)] text-[var(--muted-foreground)]",
                      )}
                    >
                      {k.type}
                    </span>
                    <span className="text-[11px] font-mono text-[var(--muted-foreground)] w-16 text-right">
                      {formatTTL(k.ttl)}
                    </span>
                  </span>
                </button>
              ))}
            </div>
          </div>

          {/* Key detail */}
          <div className="w-1/2 bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-y-auto p-4">
            {!selectedKey ? (
              <div className="h-full flex items-center justify-center text-sm text-[var(--muted-foreground)] text-center p-8">
                Select a Redis key to inspect its value, TTL, and length.
              </div>
            ) : detailQuery.isLoading ? (
              <p className="text-sm text-[var(--muted-foreground)]">Loading key…</p>
            ) : detailQuery.error ? (
              <p className="text-sm text-red-400">{(detailQuery.error as Error).message}</p>
            ) : detailQuery.data ? (
              <div className="space-y-3">
                <div className="flex flex-wrap items-start justify-between gap-2 border-b border-[var(--border)] pb-3">
                  <div className="min-w-0">
                    <h3 className="font-mono text-sm font-semibold text-[var(--foreground)] break-all">
                      {detailQuery.data.key}
                    </h3>
                    <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
                      type <span className="font-mono text-[var(--foreground)]">{detailQuery.data.type}</span> · TTL{" "}
                      <span className="font-mono">{formatTTL(detailQuery.data.ttl)}</span> · length{" "}
                      <span className="font-mono">{detailQuery.data.length}</span>
                    </p>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => {
                        navigator.clipboard.writeText(formatRedisValue(detailQuery.data!.value)).catch(() => undefined);
                        success("Value copied");
                      }}
                    >
                      <Copy size={13} /> Copy
                    </Button>
                    <Button
                      size="sm"
                      variant="danger"
                      disabled={busy}
                      onClick={() => handleDeleteKey(detailQuery.data!.key)}
                    >
                      <Trash2 size={13} /> Delete
                    </Button>
                  </div>
                </div>
                <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono whitespace-pre-wrap break-words text-[var(--foreground)] overflow-auto">
                  {formatRedisValue(detailQuery.data.value)}
                </pre>
              </div>
            ) : null}
          </div>
        </div>
      )}
    </div>
  );
}

