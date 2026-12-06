import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, Loader2, Plus, Power, Server, Trash2 } from "lucide-react";
import { v2, type MockHit, type MockRoute } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "ANY"] as const;

const PRESETS = [
  {
    label: "Stripe PaymentIntent",
    name: "Stripe PaymentIntent",
    method: "POST",
    path: "/v1/payment_intents",
    status: 200,
    delay_ms: 80,
    body: JSON.stringify({ id: "pi_mock_12345", object: "payment_intent", status: "succeeded", amount: 5000, currency: "usd" }, null, 2),
  },
  {
    label: "Paystack Initialize",
    name: "Paystack Transaction Init",
    method: "POST",
    path: "/transaction/initialize",
    status: 200,
    delay_ms: 60,
    body: JSON.stringify(
      {
        status: true,
        message: "Authorization URL created",
        data: { authorization_url: "https://checkout.paystack.com/mock_ref", access_code: "mock_acc_01", reference: "ref_local_001" },
      },
      null,
      2,
    ),
  },
  {
    label: "User by :id",
    name: "User Detail",
    method: "GET",
    path: "/v1/users/:id",
    status: 200,
    delay_ms: 0,
    body: JSON.stringify({ id: 42, name: "Ada Lovelace", email: "ada@example.test", role: "admin" }, null, 2),
  },
  {
    label: "Rate Limit 429",
    name: "Simulated 429",
    method: "ANY",
    path: "/v1/limited/*",
    status: 429,
    delay_ms: 150,
    body: JSON.stringify({ error: "rate_limit_exceeded", retry_after: 30 }, null, 2),
  },
];

export function MockServerPanel({ search }: { search?: string }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const { data, isLoading } = useQuery({
    queryKey: ["v2", "mocks"],
    queryFn: v2.mocks,
    refetchInterval: 4000,
  });

  const [editId, setEditId] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [method, setMethod] = useState<string>("GET");
  const [path, setPath] = useState("/v1/example");
  const [status, setStatus] = useState(200);
  const [delayMs, setDelayMs] = useState(0);
  const [contentType, setContentType] = useState("application/json");
  const [headersText, setHeadersText] = useState("");
  const [body, setBody] = useState('{\n  "ok": true\n}');
  const [saving, setSaving] = useState(false);
  const [copiedUrl, setCopiedUrl] = useState(false);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [selectedHit, setSelectedHit] = useState<MockHit | null>(null);
  const copyTimerRef = useRef<number | null>(null);
  const deleteTimerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      if (deleteTimerRef.current !== null) window.clearTimeout(deleteTimerRef.current);
    },
    [],
  );

  const mockUrl = data?.mock_url || "http://mock.sld.test";
  const routes = data?.routes ?? [];
  const hits = data?.hits ?? [];
  const q = (search || "").trim().toLowerCase();
  const filteredHits = q
    ? hits.filter((h) => h.path.toLowerCase().includes(q) || h.method.toLowerCase().includes(q) || (h.matched_name || "").toLowerCase().includes(q))
    : hits;

  const resetForm = () => {
    setEditId(null);
    setName("");
    setMethod("GET");
    setPath("/v1/example");
    setStatus(200);
    setDelayMs(0);
    setContentType("application/json");
    setHeadersText("");
    setBody('{\n  "ok": true\n}');
  };

  const loadRoute = (r: MockRoute) => {
    setEditId(r.id);
    setName(r.name);
    setMethod(r.method);
    setPath(r.path);
    setStatus(r.status);
    setDelayMs(r.delay_ms);
    setContentType(r.content_type || "application/json");
    setHeadersText(
      Object.entries(r.headers ?? {})
        .map(([k, v]) => `${k}: ${v}`)
        .join("\n"),
    );
    setBody(r.body || "");
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      const headers: Record<string, string> = {};
      for (const rawLine of headersText.split("\n")) {
        const line = rawLine.trim();
        const idx = line.indexOf(":");
        if (idx > 0) {
          headers[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
        }
      }
      await v2.saveMock({
        id: editId ?? undefined,
        name: name.trim() || `${method} ${path}`,
        enabled: true,
        method,
        path: path.startsWith("/") ? path : `/${path}`,
        status,
        delay_ms: delayMs,
        content_type: contentType,
        headers: Object.keys(headers).length > 0 ? headers : undefined,
        body,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "mocks"] });
      success(editId ? "Mock route updated" : "Mock route created", `${method} ${path}`);
      resetForm();
    } catch (err) {
      toastError("Could not save mock route", (err as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleToggle = async (r: MockRoute) => {
    try {
      await v2.saveMock({
        id: r.id,
        name: r.name,
        enabled: !r.enabled,
        method: r.method,
        path: r.path,
        status: r.status,
        delay_ms: r.delay_ms,
        content_type: r.content_type,
        headers: r.headers,
        body: r.body,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "mocks"] });
    } catch (err) {
      toastError("Could not toggle route", (err as Error).message);
    }
  };

  const handleDelete = async (id: string) => {
    if (confirmDeleteId !== id) {
      setConfirmDeleteId(id);
      if (deleteTimerRef.current !== null) window.clearTimeout(deleteTimerRef.current);
      deleteTimerRef.current = window.setTimeout(() => {
        deleteTimerRef.current = null;
        setConfirmDeleteId(null);
      }, 4000);
      return;
    }
    if (deleteTimerRef.current !== null) {
      window.clearTimeout(deleteTimerRef.current);
      deleteTimerRef.current = null;
    }
    setConfirmDeleteId(null);
    try {
      await v2.deleteMock(id);
      if (editId === id) resetForm();
      queryClient.invalidateQueries({ queryKey: ["v2", "mocks"] });
      success("Mock route removed");
    } catch (err) {
      toastError("Could not delete route", (err as Error).message);
    }
  };

  const copyBase = async () => {
    try {
      await navigator.clipboard.writeText(mockUrl);
      setCopiedUrl(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopiedUrl(false);
      }, 1800);
    } catch {
      /* ignore */
    }
  };

  return (
    <div className="flex-1 flex flex-col gap-4 overflow-y-auto pr-1">
      {/* Banner */}
      <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-0.5">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <Server size={16} className="text-violet-400" />
            Local Mock API Server
          </div>
          <p className="text-xs text-[var(--muted-foreground)]">
            Point third-party SDK base URLs (Stripe, Paystack, OAuth, webhooks) at{" "}
            <code className="font-mono text-violet-300">{mockUrl}</code> to test offline with zero external calls. Supports exact paths,{" "}
            <code className="font-mono">:param</code>, and <code className="font-mono">/*</code> wildcards.
          </p>
        </div>
        <button
          type="button"
          onClick={copyBase}
          className="inline-flex items-center gap-1.5 h-8 px-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-mono hover:bg-[var(--card-hover)]"
        >
          {copiedUrl ? <Check size={13} className="text-emerald-400" /> : <Copy size={13} />}
          {mockUrl}
        </button>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        {/* Left: Route Editor + Route List */}
        <div className="space-y-4">
          <form onSubmit={handleSave} className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                {editId ? "Edit Mock Route" : "New Mock Route"}
              </span>
              <div className="flex flex-wrap gap-1">
                {PRESETS.map((p) => (
                  <button
                    key={p.label}
                    type="button"
                    onClick={() => {
                      setEditId(null);
                      setName(p.name);
                      setMethod(p.method);
                      setPath(p.path);
                      setStatus(p.status);
                      setDelayMs(p.delay_ms);
                      setContentType("application/json");
                      setHeadersText("");
                      setBody(p.body);
                    }}
                    className="px-2 py-0.5 rounded border border-[var(--border)] bg-[var(--background)] text-[10px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    + {p.label}
                  </button>
                ))}
              </div>
            </div>

            <div className="grid grid-cols-[95px_1fr] gap-2">
              <select
                value={method}
                onChange={(e) => setMethod(e.target.value)}
                className="h-9 px-2 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono font-bold"
              >
                {METHODS.map((m) => (
                  <option key={m} value={m}>
                    {m}
                  </option>
                ))}
              </select>
              <input
                type="text"
                value={path}
                onChange={(e) => setPath(e.target.value)}
                placeholder="/v1/payment_intents"
                required
                className="h-9 px-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
              />
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2 text-xs">
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Label (optional)"
                className="h-8 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)]"
              />
              <label className="flex items-center gap-1.5 px-2 rounded-lg bg-[var(--background)] border border-[var(--border)]">
                <span className="text-[var(--muted-foreground)]">HTTP</span>
                <input
                  type="number"
                  min={100}
                  max={599}
                  value={status}
                  onChange={(e) => setStatus(Number(e.target.value))}
                  className="w-full h-8 bg-transparent font-mono focus:outline-none"
                />
              </label>
              <label className="flex items-center gap-1.5 px-2 rounded-lg bg-[var(--background)] border border-[var(--border)]">
                <span className="text-[var(--muted-foreground)]">Delay</span>
                <input
                  type="number"
                  min={0}
                  max={10000}
                  step={50}
                  value={delayMs}
                  onChange={(e) => setDelayMs(Number(e.target.value))}
                  className="w-full h-8 bg-transparent font-mono focus:outline-none"
                />
                <span className="text-[var(--muted-foreground)]">ms</span>
              </label>
            </div>

            <textarea
              rows={5}
              value={body}
              onChange={(e) => setBody(e.target.value)}
              placeholder='{"ok": true}'
              className="w-full p-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
            />

            <details className="text-xs">
              <summary className="cursor-pointer text-[var(--muted-foreground)] hover:text-[var(--foreground)]">
                Optional Response Headers
              </summary>
              <textarea
                rows={2}
                value={headersText}
                onChange={(e) => setHeadersText(e.target.value)}
                placeholder={"X-RateLimit-Remaining: 99\nCache-Control: no-store"}
                className="mt-1.5 w-full p-2 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
              />
            </details>

            <div className="flex items-center justify-between gap-2">
              <input
                type="text"
                value={contentType}
                onChange={(e) => setContentType(e.target.value)}
                placeholder="application/json"
                className="h-8 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono w-48"
              />
              <div className="flex items-center gap-2">
                {editId && (
                  <button
                    type="button"
                    onClick={resetForm}
                    className="h-8 px-3 rounded-lg text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    Cancel
                  </button>
                )}
                <button
                  type="submit"
                  disabled={saving}
                  className="inline-flex items-center gap-1.5 h-8 px-3.5 rounded-lg bg-[var(--primary)] text-primary-foreground text-xs font-semibold hover:opacity-90 disabled:opacity-50"
                >
                  {saving ? <Loader2 size={13} className="animate-spin" /> : <Plus size={13} />}
                  {editId ? "Update Route" : "Save Route"}
                </button>
              </div>
            </div>
          </form>

          {/* Saved Routes */}
          <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] overflow-hidden">
            <div className="px-4 py-2.5 border-b border-[var(--border)] bg-[var(--background)]/40 text-xs font-semibold">
              Active Mock Routes ({routes.length})
            </div>
            {isLoading ? (
              <div className="p-4 text-xs text-[var(--muted-foreground)]">Loading mock routes…</div>
            ) : routes.length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--muted-foreground)]">
                No mock routes defined yet. Pick a preset or save a route above to activate <code className="font-mono">{mockUrl}</code>.
              </div>
            ) : (
              <div className="divide-y divide-[var(--border)]/60">
                {routes.map((r) => (
                  <div key={r.id} className={cn("px-4 py-2.5 flex items-center justify-between gap-2 text-xs", !r.enabled && "opacity-55")}>
                    <button type="button" onClick={() => loadRoute(r)} className="text-left min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="px-1.5 py-0.5 rounded bg-violet-500/15 text-violet-300 font-mono text-[10px] font-bold">
                          {r.method}
                        </span>
                        <span className="font-mono font-semibold truncate">{r.path}</span>
                        <span className="text-[10px] font-mono text-[var(--muted-foreground)]">→ {r.status}</span>
                        {r.delay_ms > 0 && <span className="text-[10px] font-mono text-amber-400">+{r.delay_ms}ms</span>}
                      </div>
                      <div className="text-[11px] text-[var(--muted-foreground)] truncate mt-0.5">
                        {r.name} · {r.hits} hit{r.hits === 1 ? "" : "s"}
                      </div>
                    </button>
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() => handleToggle(r)}
                        title={r.enabled ? "Pause route" : "Enable route"}
                        className={cn(
                          "p-1.5 rounded-md border border-[var(--border)]",
                          r.enabled ? "text-emerald-400 hover:bg-emerald-500/10" : "text-[var(--muted-foreground)] hover:bg-[var(--card-hover)]",
                        )}
                      >
                        <Power size={13} />
                      </button>
                      <button
                        type="button"
                        onClick={() => handleDelete(r.id)}
                        title="Delete route"
                        className={cn(
                          "px-2 py-1 rounded-md border text-[11px] inline-flex items-center gap-1 transition-colors",
                          confirmDeleteId === r.id
                            ? "border-red-500 bg-red-600 text-white font-semibold"
                            : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-red-400 hover:bg-red-500/10",
                        )}
                      >
                        <Trash2 size={13} />
                        {confirmDeleteId === r.id && <span>Confirm?</span>}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Right: Incoming Mock Request Inspector */}
        <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] flex flex-col overflow-hidden min-h-[420px]">
          <div className="px-4 py-2.5 border-b border-[var(--border)] bg-[var(--background)]/40 flex items-center justify-between text-xs">
            <span className="font-semibold">Incoming Mock Requests ({filteredHits.length})</span>
            {hits.length > 0 && (
              <button
                type="button"
                onClick={async () => {
                  await v2.clearMockHits();
                  setSelectedHit(null);
                  queryClient.invalidateQueries({ queryKey: ["v2", "mocks"] });
                }}
                className="text-[var(--muted-foreground)] hover:text-red-400 flex items-center gap-1"
              >
                <Trash2 size={12} /> Clear
              </button>
            )}
          </div>
          <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/50">
            {filteredHits.length === 0 ? (
              <div className="p-8 text-center text-xs text-[var(--muted-foreground)]">
                No requests received at <code className="font-mono">{mockUrl}</code> yet.
              </div>
            ) : (
              filteredHits.map((h) => (
                <div
                  key={h.id}
                  onClick={() => setSelectedHit(selectedHit?.id === h.id ? null : h)}
                  className={cn(
                    "px-4 py-2.5 cursor-pointer hover:bg-[var(--card-hover)] text-xs space-y-1.5",
                    selectedHit?.id === h.id && "bg-[var(--card-hover)]",
                  )}
                >
                  <div className="flex items-center justify-between gap-2 font-mono">
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="font-bold text-blue-400">{h.method}</span>
                      <span className="truncate">
                        {h.path}
                        {h.query ? `?${h.query}` : ""}
                      </span>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <span
                        className={cn(
                          "px-1.5 py-0.5 rounded text-[10px] font-bold",
                          h.status < 400 ? "bg-emerald-500/15 text-emerald-400" : "bg-red-500/15 text-red-400",
                        )}
                      >
                        {h.status}
                      </span>
                      <span className="text-[10px] text-[var(--muted-foreground)]">{h.duration_ms}ms</span>
                    </div>
                  </div>
                  <div className="flex items-center justify-between text-[11px] text-[var(--muted-foreground)]">
                    <span>{h.matched_name ? `Matched: ${h.matched_name}` : "Unmatched (404)"}</span>
                    <div className="flex items-center gap-2">
                      {!h.matched_id && (
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            setEditId(null);
                            setName(`${h.method} ${h.path}`);
                            setMethod(h.method);
                            setPath(h.path);
                            setStatus(200);
                          }}
                          className="text-violet-400 hover:underline"
                        >
                          Stub this route
                        </button>
                      )}
                      <span>{new Date(h.time).toLocaleTimeString()}</span>
                    </div>
                  </div>
                  {selectedHit?.id === h.id && (
                    <div className="mt-2 pt-2 border-t border-[var(--border)]/60 space-y-2">
                      {h.body && (
                        <pre className="p-2 rounded bg-[var(--background)] border border-[var(--border)] text-[11px] font-mono overflow-x-auto max-h-40 whitespace-pre-wrap break-words">
                          {h.body}
                        </pre>
                      )}
                      {h.headers && Object.keys(h.headers).length > 0 && (
                        <details className="text-[11px]">
                          <summary className="cursor-pointer text-[var(--muted-foreground)]">Request Headers</summary>
                          <pre className="mt-1 p-2 rounded bg-[var(--background)] border border-[var(--border)] font-mono overflow-x-auto max-h-32">
                            {Object.entries(h.headers)
                              .map(([k, v]) => `${k}: ${v}`)
                              .join("\n")}
                          </pre>
                        </details>
                      )}
                    </div>
                  )}
                </div>
              ))
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

