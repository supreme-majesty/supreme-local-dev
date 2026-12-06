import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Search, Trash2, Send, RefreshCw, Loader2, Eraser, Inbox, Radio, Square } from "lucide-react";
import { v2 } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface SoketiLiveEvent {
  id: string;
  time: string;
  event: string;
  channel: string;
  data: unknown;
}

export function PluginInspectors({
  hasMeili,
  hasRabbit,
  hasSoketi = false,
}: {
  hasMeili: boolean;
  hasRabbit: boolean;
  hasSoketi?: boolean;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [tab, setTab] = useState<"meili" | "rabbit" | "soketi">(hasMeili ? "meili" : hasRabbit ? "rabbit" : "soketi");
  // Derive the active tab so stopping the currently shown plugin automatically switches to another running one.
  const activeTab: "meili" | "rabbit" | "soketi" =
    (tab === "meili" && hasMeili) || (tab === "rabbit" && hasRabbit) || (tab === "soketi" && hasSoketi)
      ? tab
      : hasMeili
        ? "meili"
        : hasRabbit
          ? "rabbit"
          : "soketi";

  // Two-click confirmation for destructive Meilisearch / RabbitMQ actions.
  const [confirmKey, setConfirmKey] = useState<string | null>(null);
  const confirmTimerRef = useRef<number | null>(null);
  useEffect(
    () => () => {
      if (confirmTimerRef.current !== null) window.clearTimeout(confirmTimerRef.current);
    },
    [],
  );
  const requireConfirm = (key: string): boolean => {
    if (confirmKey === key) {
      if (confirmTimerRef.current !== null) window.clearTimeout(confirmTimerRef.current);
      confirmTimerRef.current = null;
      setConfirmKey(null);
      return true;
    }
    if (confirmTimerRef.current !== null) window.clearTimeout(confirmTimerRef.current);
    setConfirmKey(key);
    confirmTimerRef.current = window.setTimeout(() => {
      confirmTimerRef.current = null;
      setConfirmKey(null);
    }, 4000);
    return false;
  };

  // Meilisearch state
  const [selectedIndex, setSelectedIndex] = useState("");
  const [queryText, setQueryText] = useState("");
  const [searching, setSearching] = useState(false);
  const [searchResult, setSearchResult] = useState<{
    hits: Record<string, unknown>[];
    estimatedTotalHits?: number;
    processingTimeMs?: number;
  } | null>(null);

  // RabbitMQ state
  const [pubVHost, setPubVHost] = useState("/");
  const [pubExchange, setPubExchange] = useState("amq.default");
  const [pubRoutingKey, setPubRoutingKey] = useState("");
  const [pubPayload, setPubPayload] = useState('{"event":"test"}');
  const [publishing, setPublishing] = useState(false);

  // Soketi state
  const [soketiChannel, setSoketiChannel] = useState("orders");
  const [soketiEvent, setSoketiEvent] = useState("OrderUpdated");
  const [soketiData, setSoketiData] = useState('{"id":42,"status":"paid"}');
  const [triggering, setTriggering] = useState(false);
  const [listeningChannel, setListeningChannel] = useState<string | null>(null);
  const [liveEvents, setLiveEvents] = useState<SoketiLiveEvent[]>([]);
  const sseRef = useRef<EventSource | null>(null);

  useEffect(
    () => () => {
      sseRef.current?.close();
      sseRef.current = null;
    },
    [],
  );

  // Automatically close any open Soketi EventSource when Soketi is stopped.
  useEffect(() => {
    if (!hasSoketi && sseRef.current) {
      sseRef.current.close();
      sseRef.current = null;
      setListeningChannel(null);
    }
  }, [hasSoketi]);

  const meiliQuery = useQuery({
    queryKey: ["v2", "meili", "overview"],
    queryFn: v2.meiliOverview,
    enabled: hasMeili && activeTab === "meili",
    refetchInterval: 15000,
  });

  const rabbitQuery = useQuery({
    queryKey: ["v2", "rabbit", "overview"],
    queryFn: v2.rabbitOverview,
    enabled: hasRabbit && activeTab === "rabbit",
    refetchInterval: 15000,
  });

  const soketiQuery = useQuery({
    queryKey: ["v2", "soketi", "overview"],
    queryFn: v2.soketiOverview,
    enabled: hasSoketi && activeTab === "soketi",
    refetchInterval: 15000,
  });

  if (!hasMeili && !hasRabbit && !hasSoketi) return null;

  const indexes = meiliQuery.data?.indexes ?? [];
  const activeIndex = indexes.some((i) => i.uid === selectedIndex) ? selectedIndex : indexes[0]?.uid || "";

  const handleMeiliSearch = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeIndex) return;
    setSearching(true);
    try {
      const res = await v2.meiliSearch({ index: activeIndex, q: queryText, limit: 20 });
      setSearchResult(res);
    } catch (err) {
      toastError("Search failed", (err as Error).message);
    } finally {
      setSearching(false);
    }
  };

  const handleMeiliClearOrDelete = async (uid: string, documentsOnly: boolean) => {
    const key = `meili:${documentsOnly ? "clear" : "delete"}:${uid}`;
    if (!requireConfirm(key)) return;
    try {
      await v2.meiliDeleteIndex(uid, documentsOnly);
      queryClient.invalidateQueries({ queryKey: ["v2", "meili", "overview"] });
      setSearchResult(null);
      success(documentsOnly ? "Index cleared" : "Index deleted", uid);
    } catch (err) {
      toastError("Action failed", (err as Error).message);
    }
  };

  const handleRabbitPublish = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!pubRoutingKey.trim()) return;
    setPublishing(true);
    try {
      const res = await v2.rabbitPublish({
        vhost: pubVHost || "/",
        exchange: pubExchange,
        routing_key: pubRoutingKey.trim(),
        payload: pubPayload,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "rabbit", "overview"] });
      success("Message published", res.routed ? `Routed to ${pubRoutingKey}` : "Published (no queue matched routing key)");
    } catch (err) {
      toastError("Publish failed", (err as Error).message);
    } finally {
      setPublishing(false);
    }
  };

  const handleRabbitPurge = async (vhost: string, name: string) => {
    const key = `rabbit:purge:${vhost}:${name}`;
    if (!requireConfirm(key)) return;
    try {
      await v2.rabbitPurgeQueue({ vhost, name });
      queryClient.invalidateQueries({ queryKey: ["v2", "rabbit", "overview"] });
      success("Queue purged", name);
    } catch (err) {
      toastError("Purge failed", (err as Error).message);
    }
  };

  const rabbitVHosts = Array.from(
    new Set([
      "/",
      ...(rabbitQuery.data?.queues?.map((q) => q.vhost).filter(Boolean) ?? []),
      ...(rabbitQuery.data?.exchanges?.map((ex) => ex.vhost).filter(Boolean) ?? []),
    ]),
  );

  const stopSoketiStream = () => {
    sseRef.current?.close();
    sseRef.current = null;
    setListeningChannel(null);
  };

  const startSoketiStream = (channel: string) => {
    const ch = channel.trim();
    if (!ch) return;
    stopSoketiStream();
    const es = new EventSource(v2.soketiStreamUrl(ch));
    sseRef.current = es;
    setListeningChannel(ch);
    es.addEventListener("message", (evt) => {
      try {
        const parsed = JSON.parse((evt as MessageEvent).data) as Omit<SoketiLiveEvent, "id">;
        setLiveEvents((prev) => [{ ...parsed, id: Math.random().toString(36).slice(2, 10) }, ...prev].slice(0, 60));
      } catch {
        /* ignore */
      }
    });
    es.onerror = () => {
      stopSoketiStream();
      toastError("WebSocket stream disconnected", "Check that Soketi is running and the channel is public.");
    };
  };

  const handleSoketiTrigger = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!soketiChannel.trim() || !soketiEvent.trim()) return;
    setTriggering(true);
    try {
      await v2.soketiTrigger({
        channel: soketiChannel.trim(),
        event: soketiEvent.trim(),
        data: soketiData,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "soketi", "overview"] });
      success("Event broadcast", `${soketiEvent} → ${soketiChannel}`);
    } catch (err) {
      toastError("Trigger failed", (err as Error).message);
    } finally {
      setTriggering(false);
    }
  };

  return (
    <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 border-b border-[var(--border)] bg-[var(--background)]/40">
        <div className="flex items-center gap-2">
          <span className="text-sm font-semibold">Live Plugin Inspector</span>
          <div className="flex bg-[var(--background)] border border-[var(--border)] rounded-lg p-0.5 text-xs">
            {hasMeili && (
              <button
                type="button"
                onClick={() => setTab("meili")}
                className={cn(
                  "px-3 py-1 rounded-md font-medium transition-colors",
                  activeTab === "meili" ? "bg-[var(--primary)] text-primary-foreground" : "text-[var(--muted-foreground)]",
                )}
              >
                🔍 Meilisearch
              </button>
            )}
            {hasRabbit && (
              <button
                type="button"
                onClick={() => setTab("rabbit")}
                className={cn(
                  "px-3 py-1 rounded-md font-medium transition-colors",
                  activeTab === "rabbit" ? "bg-[var(--primary)] text-primary-foreground" : "text-[var(--muted-foreground)]",
                )}
              >
                🐇 RabbitMQ
              </button>
            )}
            {hasSoketi && (
              <button
                type="button"
                onClick={() => setTab("soketi")}
                className={cn(
                  "px-3 py-1 rounded-md font-medium transition-colors",
                  activeTab === "soketi" ? "bg-[var(--primary)] text-primary-foreground" : "text-[var(--muted-foreground)]",
                )}
              >
                🔌 Soketi
              </button>
            )}
          </div>
        </div>
        <button
          type="button"
          onClick={() =>
            queryClient.invalidateQueries({
              queryKey: ["v2", activeTab, "overview"],
            })
          }
          className="p-1.5 rounded-lg border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
          title="Refresh"
        >
          <RefreshCw size={14} />
        </button>
      </div>

      {activeTab === "meili" && hasMeili && (
        <div className="p-4 space-y-4">
          {!meiliQuery.data?.available ? (
            <div className="text-xs text-[var(--muted-foreground)]">
              {meiliQuery.isLoading ? "Connecting to Meilisearch…" : meiliQuery.data?.error || "Meilisearch unavailable."}
            </div>
          ) : (
            <>
              <div className="flex flex-wrap items-center gap-2">
                {indexes.length === 0 ? (
                  <span className="text-xs text-[var(--muted-foreground)]">
                    No indexes yet. Push documents from your app (e.g. Laravel Scout) and click Refresh.
                  </span>
                ) : (
                  indexes.map((idx) => (
                    <div
                      key={idx.uid}
                      className={cn(
                        "inline-flex items-center gap-2 px-3 py-1.5 rounded-lg border text-xs font-mono",
                        activeIndex === idx.uid
                          ? "bg-[var(--primary)]/15 border-[var(--primary)]/50 text-[var(--primary)]"
                          : "bg-[var(--background)] border-[var(--border)]",
                      )}
                    >
                      <button type="button" onClick={() => setSelectedIndex(idx.uid)} className="font-semibold">
                        {idx.uid}
                      </button>
                      <span className="opacity-70">{idx.documents} docs</span>
                      <button
                        type="button"
                        onClick={() => handleMeiliClearOrDelete(idx.uid, true)}
                        className={cn(
                          "inline-flex items-center gap-1 transition-colors",
                          confirmKey === `meili:clear:${idx.uid}`
                            ? "text-amber-400 font-semibold"
                            : "text-[var(--muted-foreground)] hover:text-amber-400",
                        )}
                        title="Clear all documents"
                      >
                        <Eraser size={12} />
                        {confirmKey === `meili:clear:${idx.uid}` && <span className="font-sans text-[10px]">Clear?</span>}
                      </button>
                      <button
                        type="button"
                        onClick={() => handleMeiliClearOrDelete(idx.uid, false)}
                        className={cn(
                          "inline-flex items-center gap-1 transition-colors",
                          confirmKey === `meili:delete:${idx.uid}`
                            ? "text-red-400 font-semibold"
                            : "text-[var(--muted-foreground)] hover:text-red-400",
                        )}
                        title="Delete index"
                      >
                        <Trash2 size={12} />
                        {confirmKey === `meili:delete:${idx.uid}` && <span className="font-sans text-[10px]">Delete?</span>}
                      </button>
                    </div>
                  ))
                )}
              </div>

              {activeIndex && (
                <form onSubmit={handleMeiliSearch} className="flex gap-2">
                  <div className="relative flex-1">
                    <Search size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
                    <input
                      type="text"
                      value={queryText}
                      onChange={(e) => setQueryText(e.target.value)}
                      placeholder={`Test search in "${activeIndex}"…`}
                      className="w-full h-9 pl-9 pr-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs"
                    />
                  </div>
                  <button
                    type="submit"
                    disabled={searching}
                    className="px-4 h-9 rounded-lg bg-[var(--primary)] text-primary-foreground text-xs font-semibold flex items-center gap-1.5"
                  >
                    {searching ? <Loader2 size={13} className="animate-spin" /> : <Search size={13} />}
                    Search
                  </button>
                </form>
              )}

              {searchResult && (
                <div className="space-y-2">
                  <div className="text-xs text-[var(--muted-foreground)] font-mono">
                    {searchResult.estimatedTotalHits ?? searchResult.hits.length} hit(s) in {searchResult.processingTimeMs ?? 0}ms
                  </div>
                  <pre className="p-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono max-h-64 overflow-y-auto whitespace-pre-wrap break-words">
                    {JSON.stringify(searchResult.hits, null, 2)}
                  </pre>
                </div>
              )}
            </>
          )}
        </div>
      )}

      {activeTab === "rabbit" && hasRabbit && (
        <div className="p-4 space-y-4">
          {!rabbitQuery.data?.available ? (
            <div className="text-xs text-[var(--muted-foreground)]">
              {rabbitQuery.isLoading ? "Connecting to RabbitMQ…" : rabbitQuery.data?.error || "RabbitMQ unavailable."}
            </div>
          ) : (
            <>
              <div className="space-y-2">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-semibold">
                    Queues ({rabbitQuery.data.queues.length})
                    {rabbitQuery.data.version && (
                      <span className="ml-2 font-mono font-normal text-[var(--muted-foreground)]">
                        RabbitMQ {rabbitQuery.data.version}
                      </span>
                    )}
                  </span>
                </div>
                {rabbitQuery.data.queues.length === 0 ? (
                  <div className="p-4 rounded-lg border border-[var(--border)] bg-[var(--background)]/40 text-xs text-[var(--muted-foreground)] flex items-center gap-2">
                    <Inbox size={14} /> No queues declared yet.
                  </div>
                ) : (
                  <div className="rounded-lg border border-[var(--border)] overflow-x-auto">
                    <table className="w-full text-xs">
                      <thead className="bg-[var(--background)]/60 text-[var(--muted-foreground)] text-[11px] uppercase">
                        <tr>
                          <th className="text-left px-3 py-2">Queue</th>
                          <th className="text-left px-3 py-2">VHost</th>
                          <th className="text-right px-3 py-2">Ready</th>
                          <th className="text-right px-3 py-2">Unacked</th>
                          <th className="text-right px-3 py-2">Consumers</th>
                          <th className="text-right px-3 py-2">Action</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--border)]/50 font-mono">
                        {rabbitQuery.data.queues.map((q) => (
                          <tr key={`${q.vhost}-${q.name}`}>
                            <td className="px-3 py-2 font-semibold">{q.name}</td>
                            <td className="px-3 py-2 text-[var(--muted-foreground)]">{q.vhost}</td>
                            <td className="px-3 py-2 text-right text-blue-400">{q.messages_ready}</td>
                            <td className="px-3 py-2 text-right text-amber-400">{q.messages_unacknowledged}</td>
                            <td className="px-3 py-2 text-right">{q.consumers}</td>
                            <td className="px-3 py-2 text-right">
                              <button
                                type="button"
                                onClick={() => handleRabbitPurge(q.vhost, q.name)}
                                className={cn(
                                  "px-2 py-0.5 rounded font-sans text-[11px] transition-colors",
                                  confirmKey === `rabbit:purge:${q.vhost}:${q.name}`
                                    ? "bg-red-600 text-white font-semibold"
                                    : "bg-red-500/10 text-red-400 hover:bg-red-500/20",
                                )}
                              >
                                {confirmKey === `rabbit:purge:${q.vhost}:${q.name}` ? "Confirm?" : "Purge"}
                              </button>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>

              <form onSubmit={handleRabbitPublish} className="rounded-lg border border-[var(--border)] bg-[var(--background)]/40 p-3 space-y-2">
                <div className="text-xs font-semibold">Publish Test Message</div>
                <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
                  <select
                    value={pubVHost}
                    onChange={(e) => setPubVHost(e.target.value)}
                    title="VHost"
                    className="h-8 px-2 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                  >
                    {rabbitVHosts.map((vh) => (
                      <option key={vh} value={vh}>
                        vhost: {vh}
                      </option>
                    ))}
                  </select>
                  <input
                    type="text"
                    value={pubExchange}
                    onChange={(e) => setPubExchange(e.target.value)}
                    placeholder="Exchange (amq.default)"
                    className="h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                  />
                  <input
                    type="text"
                    value={pubRoutingKey}
                    onChange={(e) => setPubRoutingKey(e.target.value)}
                    placeholder="Routing key / queue name"
                    required
                    className="h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                  />
                  <button
                    type="submit"
                    disabled={publishing || !pubRoutingKey.trim()}
                    className="h-8 px-3 rounded-md bg-[var(--primary)] text-primary-foreground text-xs font-semibold flex items-center justify-center gap-1.5 disabled:opacity-50"
                  >
                    {publishing ? <Loader2 size={12} className="animate-spin" /> : <Send size={12} />}
                    Publish
                  </button>
                </div>
                <textarea
                  rows={2}
                  value={pubPayload}
                  onChange={(e) => setPubPayload(e.target.value)}
                  className="w-full p-2 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                />
              </form>
            </>
          )}
        </div>
      )}
      {activeTab === "soketi" && hasSoketi && (
        <div className="p-4 space-y-4">
          {!soketiQuery.data?.available ? (
            <div className="text-xs text-[var(--muted-foreground)]">
              {soketiQuery.isLoading ? "Connecting to Soketi…" : soketiQuery.data?.error || "Soketi unavailable."}
            </div>
          ) : (
            <>
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <span className="font-semibold">
                  Active Channels ({soketiQuery.data.channels.length})
                  <span className="ml-2 font-mono font-normal text-[var(--muted-foreground)]">
                    app: {soketiQuery.data.app_id} · key: {soketiQuery.data.app_key}
                  </span>
                </span>
                <div className="flex items-center gap-2">
                  {listeningChannel ? (
                    <button
                      type="button"
                      onClick={stopSoketiStream}
                      className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-red-500/15 text-red-300 border border-red-500/30 font-medium"
                    >
                      <Square size={11} /> Stop listening ({listeningChannel})
                    </button>
                  ) : (
                    <button
                      type="button"
                      onClick={() => startSoketiStream(soketiChannel)}
                      disabled={!soketiChannel.trim()}
                      className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-emerald-500/15 text-emerald-300 border border-emerald-500/30 font-medium disabled:opacity-50"
                    >
                      <Radio size={12} /> Watch “{soketiChannel || "channel"}” live
                    </button>
                  )}
                </div>
              </div>

              {soketiQuery.data.channels.length > 0 && (
                <div className="flex flex-wrap gap-2">
                  {soketiQuery.data.channels.map((ch) => (
                    <button
                      key={ch.name}
                      type="button"
                      onClick={() => setSoketiChannel(ch.name)}
                      className={cn(
                        "inline-flex items-center gap-2 px-3 py-1 rounded-lg border text-xs font-mono",
                        soketiChannel === ch.name
                          ? "bg-[var(--primary)]/15 border-[var(--primary)]/50 text-[var(--primary)]"
                          : "bg-[var(--background)] border-[var(--border)]",
                      )}
                    >
                      <span className="font-semibold">{ch.name}</span>
                      <span className="opacity-70">{ch.subscription_count} sub(s)</span>
                    </button>
                  ))}
                </div>
              )}

              <form onSubmit={handleSoketiTrigger} className="rounded-lg border border-[var(--border)] bg-[var(--background)]/40 p-3 space-y-2">
                <div className="text-xs font-semibold">Trigger Test Broadcast Event</div>
                <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
                  <input
                    type="text"
                    value={soketiChannel}
                    onChange={(e) => setSoketiChannel(e.target.value)}
                    placeholder="Channel (e.g. orders)"
                    required
                    className="h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                  />
                  <input
                    type="text"
                    value={soketiEvent}
                    onChange={(e) => setSoketiEvent(e.target.value)}
                    placeholder="Event name (e.g. OrderUpdated)"
                    required
                    className="h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                  />
                  <button
                    type="submit"
                    disabled={triggering || !soketiChannel.trim() || !soketiEvent.trim()}
                    className="h-8 px-3 rounded-md bg-[var(--primary)] text-primary-foreground text-xs font-semibold flex items-center justify-center gap-1.5 disabled:opacity-50"
                  >
                    {triggering ? <Loader2 size={12} className="animate-spin" /> : <Send size={12} />}
                    Broadcast Event
                  </button>
                </div>
                <textarea
                  rows={2}
                  value={soketiData}
                  onChange={(e) => setSoketiData(e.target.value)}
                  className="w-full p-2 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
                />
              </form>

              {liveEvents.length > 0 && (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between text-xs">
                    <span className="font-semibold">Live Event Stream ({liveEvents.length})</span>
                    <button
                      type="button"
                      onClick={() => setLiveEvents([])}
                      className="text-[var(--muted-foreground)] hover:text-red-400"
                    >
                      Clear
                    </button>
                  </div>
                  <div className="rounded-lg border border-[var(--border)] divide-y divide-[var(--border)]/50 max-h-56 overflow-y-auto font-mono text-xs">
                    {liveEvents.map((ev) => (
                      <div key={ev.id} className="px-3 py-2 space-y-1">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-emerald-400 font-semibold">
                            {ev.event}
                            {ev.channel && <span className="ml-2 text-[var(--muted-foreground)]">@{ev.channel}</span>}
                          </span>
                          <span className="text-[10px] text-[var(--muted-foreground)]">
                            {new Date(ev.time).toLocaleTimeString()}
                          </span>
                        </div>
                        <pre className="text-[11px] text-[var(--muted-foreground)] whitespace-pre-wrap break-words">
                          {typeof ev.data === "string" ? ev.data : JSON.stringify(ev.data)}
                        </pre>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
}

