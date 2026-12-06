import { useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Send,
  Save,
  Trash2,
  Plus,
  KeyRound,
  Copy,
  Check,
  Loader2,
  Sparkles,
  FileJson,
  Bookmark,
} from "lucide-react";
import { v2, type SavedAPIRequest, type WebhookSignConfig } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"] as const;

const SIGN_PROVIDERS: { value: WebhookSignConfig["provider"]; label: string; hint: string }[] = [
  { value: "none", label: "No signature", hint: "" },
  { value: "paystack", label: "Paystack (HMAC-SHA512)", hint: "Header: X-Paystack-Signature" },
  { value: "stripe", label: "Stripe (t=,v1=)", hint: "Header: Stripe-Signature" },
  { value: "github", label: "GitHub (sha256=)", hint: "Header: X-Hub-Signature-256" },
  { value: "shopify", label: "Shopify (Base64)", hint: "Header: X-Shopify-Hmac-Sha256" },
  { value: "custom", label: "Custom HMAC-SHA256", hint: "Hex digest in custom header" },
];

const WEBHOOK_PRESETS = [
  {
    name: "Stripe checkout.session.completed",
    method: "POST",
    uri: "/webhooks/stripe",
    content_type: "application/json",
    provider: "stripe" as const,
    body: JSON.stringify(
      {
        id: "evt_test_123",
        type: "checkout.session.completed",
        data: { object: { id: "cs_test_123", amount_total: 4900, currency: "usd", payment_status: "paid" } },
      },
      null,
      2,
    ),
  },
  {
    name: "Paystack charge.success",
    method: "POST",
    uri: "/webhooks/paystack",
    content_type: "application/json",
    provider: "paystack" as const,
    body: JSON.stringify(
      {
        event: "charge.success",
        data: { reference: "ref_test_001", amount: 500000, currency: "NGN", status: "success" },
      },
      null,
      2,
    ),
  },
  {
    name: "GitHub push event",
    method: "POST",
    uri: "/webhooks/github",
    content_type: "application/json",
    provider: "github" as const,
    body: JSON.stringify(
      {
        ref: "refs/heads/main",
        repository: { full_name: "acme/app" },
        head_commit: { id: "a1b2c3d4", message: "Deploy update" },
      },
      null,
      2,
    ),
  },
];

interface LabResponse {
  status: number;
  duration_ms: number;
  content_type: string;
  location?: string;
  body_preview: string;
  truncated?: boolean;
  signed_header?: string;
  signed_value?: string;
}

function parseHeadersText(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const idx = line.indexOf(":");
    if (idx > 0) {
      out[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
    }
  }
  return out;
}

function formatHeadersText(headers?: Record<string, string>): string {
  if (!headers) return "";
  return Object.entries(headers)
    .map(([k, v]) => `${k}: ${v}`)
    .join("\n");
}

function prettyBody(raw: string, contentType: string): string {
  if (!raw) return "";
  if (contentType.toLowerCase().includes("json") || raw.trim().startsWith("{") || raw.trim().startsWith("[")) {
    try {
      return JSON.stringify(JSON.parse(raw), null, 2);
    } catch {
      return raw;
    }
  }
  return raw;
}

export function WebhookLab({ search }: { search: string }) {
  const [searchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const { data: projects = [] } = useQuery({
    queryKey: ["v2", "projects"],
    queryFn: () => v2.projects(),
  });
  const { data: savedList = [], isLoading: loadingSaved } = useQuery({
    queryKey: ["v2", "xray", "requests"],
    queryFn: () => v2.xrayRequests(),
  });

  const domainOptions = useMemo(() => {
    const opts: { host: string; project: string; scheme: "http" | "https"; running: boolean }[] = [];
    for (const p of projects) {
      if (!p.apps) continue;
      for (const app of p.apps) {
        if (!app.domain) continue;
        opts.push({
          host: app.domain,
          project: p.name,
          scheme: p.tls ? "https" : "http",
          running: p.status === "running",
        });
      }
    }
    return opts;
  }, [projects]);

  const [activeId, setActiveId] = useState<string | undefined>(undefined);
  const [name, setName] = useState("");
  const [host, setHost] = useState(() => searchParams.get("host") || "");
  const [scheme, setScheme] = useState<"http" | "https" | null>(() => {
    const s = searchParams.get("scheme");
    return s === "https" || s === "http" ? s : null;
  });
  const [method, setMethod] = useState<string>(() => (searchParams.get("method") || "POST").toUpperCase());
  const [uri, setUri] = useState(() => searchParams.get("uri") || "/api/webhook");
  const [contentType, setContentType] = useState("application/json");
  const [headersText, setHeadersText] = useState("Accept: application/json");
  const [body, setBody] = useState(() => searchParams.get("body") || '{\n  "event": "test"\n}');
  const [signProvider, setSignProvider] = useState<WebhookSignConfig["provider"]>("none");
  const [signHeader, setSignHeader] = useState("X-Webhook-Signature");
  const [signSecret, setSignSecret] = useState("");

  const [sending, setSending] = useState(false);
  const [saving, setSaving] = useState(false);
  const [response, setResponse] = useState<LabResponse | null>(null);
  const [sendError, setSendError] = useState<string | null>(null);
  const [copiedResp, setCopiedResp] = useState(false);

  const effectiveHost = host || domainOptions[0]?.host || "";
  const matchedDomain = domainOptions.find((d) => d.host === effectiveHost);
  const effectiveScheme: "http" | "https" = scheme ?? matchedDomain?.scheme ?? "http";

  const filteredSaved = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return savedList;
    return savedList.filter(
      (r) =>
        r.name.toLowerCase().includes(q) ||
        r.host.toLowerCase().includes(q) ||
        r.uri.toLowerCase().includes(q) ||
        (r.project || "").toLowerCase().includes(q),
    );
  }, [savedList, search]);

  const loadSaved = (item: SavedAPIRequest) => {
    setActiveId(item.id);
    setName(item.name);
    setHost(item.host);
    setScheme(item.scheme === "https" ? "https" : "http");
    setMethod(item.method || "GET");
    setUri(item.uri || "/");
    setContentType(item.content_type || "application/json");
    setHeadersText(formatHeadersText(item.headers));
    setBody(item.body || "");
    setSignProvider(item.sign?.provider || "none");
    setSignHeader(item.sign?.header || "X-Webhook-Signature");
    setSignSecret(item.sign?.secret || "");
    setResponse(null);
    setSendError(null);
  };

  const resetForm = () => {
    setActiveId(undefined);
    setName("");
    setMethod("POST");
    setUri("/api/webhook");
    setContentType("application/json");
    setHeadersText("Accept: application/json");
    setBody('{\n  "event": "test"\n}');
    setSignProvider("none");
    setSignHeader("X-Webhook-Signature");
    setSignSecret("");
    setResponse(null);
    setSendError(null);
  };

  const applyPreset = (preset: (typeof WEBHOOK_PRESETS)[number]) => {
    setActiveId(undefined);
    setName(preset.name);
    setMethod(preset.method);
    setUri(preset.uri);
    setContentType(preset.content_type);
    setBody(preset.body);
    setSignProvider(preset.provider);
    setResponse(null);
    setSendError(null);
  };

  const formatJsonBody = () => {
    try {
      setBody(JSON.stringify(JSON.parse(body), null, 2));
    } catch (e) {
      toastError("Invalid JSON", (e as Error).message);
    }
  };

  const handleSend = async () => {
    if (!effectiveHost) {
      setSendError("Select a local project domain first.");
      return;
    }
    setSending(true);
    setSendError(null);
    setResponse(null);
    try {
      const sign: WebhookSignConfig | undefined =
        signProvider && signProvider !== "none"
          ? { provider: signProvider, header: signProvider === "custom" ? signHeader : undefined, secret: signSecret }
          : undefined;
      const res = await v2.xrayReplay({
        host: effectiveHost,
        scheme: effectiveScheme,
        method,
        uri: uri.startsWith("/") ? uri : `/${uri}`,
        content_type: contentType || undefined,
        headers: parseHeadersText(headersText),
        body: method === "GET" || method === "HEAD" ? undefined : body,
        sign,
      });
      setResponse(res);
    } catch (e) {
      setSendError((e as Error).message);
    } finally {
      setSending(false);
    }
  };

  const handleSave = async () => {
    const label = name.trim() || `${method} ${uri}`;
    if (!effectiveHost) {
      toastError("Domain required", "Pick a local project domain before saving.");
      return;
    }
    setSaving(true);
    try {
      const saved = await v2.saveXRayRequest({
        id: activeId,
        name: label,
        project: matchedDomain?.project,
        host: effectiveHost,
        scheme: effectiveScheme,
        method,
        uri: uri.startsWith("/") ? uri : `/${uri}`,
        content_type: contentType,
        headers: parseHeadersText(headersText),
        body,
        sign:
          signProvider && signProvider !== "none"
            ? { provider: signProvider, header: signProvider === "custom" ? signHeader : undefined, secret: signSecret }
            : undefined,
      });
      setActiveId(saved.id);
      setName(saved.name);
      queryClient.invalidateQueries({ queryKey: ["v2", "xray", "requests"] });
      success("Request saved", saved.name);
    } catch (e) {
      toastError("Could not save request", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (id: string, e: React.MouseEvent) => {
    e.stopPropagation();
    try {
      await v2.deleteXRayRequest(id);
      if (activeId === id) setActiveId(undefined);
      queryClient.invalidateQueries({ queryKey: ["v2", "xray", "requests"] });
    } catch (err) {
      toastError("Could not delete request", (err as Error).message);
    }
  };

  const copyResponse = () => {
    if (!response) return;
    navigator.clipboard.writeText(prettyBody(response.body_preview, response.content_type));
    setCopiedResp(true);
    setTimeout(() => setCopiedResp(false), 1500);
  };

  const methodColor = (m: string) => {
    switch (m) {
      case "GET":
        return "text-emerald-400";
      case "POST":
        return "text-blue-400";
      case "PUT":
      case "PATCH":
        return "text-amber-400";
      case "DELETE":
        return "text-red-400";
      default:
        return "text-slate-400";
    }
  };

  return (
    <div className="flex-1 flex gap-4 overflow-hidden min-h-0">
      {/* Left Sidebar: Saved Collection & Starter Templates */}
      <div className="w-72 shrink-0 bg-[var(--card)] rounded-xl border border-[var(--border)] flex flex-col overflow-hidden">
        <div className="flex items-center justify-between px-3.5 py-3 border-b border-[var(--border)]">
          <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
            <Bookmark size={13} /> Saved Requests ({filteredSaved.length})
          </div>
          <button
            type="button"
            onClick={resetForm}
            className="flex items-center gap-1 px-2 py-1 rounded-md text-xs font-medium bg-[var(--muted)] hover:bg-[var(--primary)]/15 hover:text-[var(--primary)] transition-colors"
            title="New blank request"
          >
            <Plus size={12} /> New
          </button>
        </div>

        <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/50">
          {loadingSaved ? (
            <div className="p-4 text-xs text-[var(--muted-foreground)]">Loading saved requests…</div>
          ) : filteredSaved.length === 0 ? (
            <div className="p-4 text-xs text-[var(--muted-foreground)] space-y-2">
              <p>No saved requests yet. Compose a request on the right and click Save.</p>
            </div>
          ) : (
            filteredSaved.map((item) => (
              <div
                key={item.id}
                onClick={() => loadSaved(item)}
                className={cn(
                  "group flex items-start justify-between gap-2 px-3.5 py-2.5 cursor-pointer transition-colors hover:bg-[var(--muted)]/50",
                  activeId === item.id && "bg-[var(--primary)]/10 border-l-2 border-l-[var(--primary)]",
                )}
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <span className={cn("text-[10px] font-bold font-mono", methodColor(item.method))}>
                      {item.method}
                    </span>
                    <span className="text-xs font-medium text-[var(--foreground)] truncate">{item.name}</span>
                  </div>
                  <div className="text-[11px] font-mono text-[var(--muted-foreground)] truncate mt-0.5">
                    {item.host}
                    {item.uri}
                  </div>
                  {item.sign?.provider && item.sign.provider !== "none" && (
                    <span className="inline-flex items-center gap-1 mt-1 px-1.5 py-0.5 rounded bg-amber-500/10 text-amber-400 text-[10px]">
                      <KeyRound size={10} /> {item.sign.provider}
                    </span>
                  )}
                </div>
                <button
                  type="button"
                  onClick={(e) => handleDelete(item.id, e)}
                  className="opacity-0 group-hover:opacity-100 p-1 rounded text-[var(--muted-foreground)] hover:text-red-400 transition-opacity"
                  title="Delete saved request"
                >
                  <Trash2 size={13} />
                </button>
              </div>
            ))
          )}
        </div>

        {/* Starter Webhook Templates */}
        <div className="border-t border-[var(--border)] p-3 bg-[var(--background)]/40 space-y-1.5">
          <div className="flex items-center gap-1.5 text-[10px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
            <Sparkles size={11} className="text-blue-400" /> Webhook Starters
          </div>
          {WEBHOOK_PRESETS.map((p) => (
            <button
              key={p.name}
              type="button"
              onClick={() => applyPreset(p)}
              className="w-full text-left px-2.5 py-1.5 rounded-md text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--muted)]/60 transition-colors truncate"
            >
              {p.name}
            </button>
          ))}
        </div>
      </div>

      {/* Main Composer & Response */}
      <div className="flex-1 flex flex-col gap-3 min-w-0 overflow-y-auto pr-1">
        {/* Request Bar */}
        <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-4 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Request name (e.g. Stripe invoice paid)"
              className="flex-1 min-w-[200px] h-9 px-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-sm text-[var(--foreground)] focus:outline-none focus:border-[var(--primary)]"
            />
            <button
              type="button"
              onClick={handleSave}
              disabled={saving}
              className="flex items-center gap-1.5 h-9 px-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-medium hover:bg-[var(--muted)] transition-colors"
            >
              {saving ? <Loader2 size={14} className="animate-spin" /> : <Save size={14} />}
              {activeId ? "Update" : "Save"}
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <select
              value={method}
              onChange={(e) => setMethod(e.target.value)}
              className="h-9 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-bold font-mono text-[var(--foreground)]"
            >
              {METHODS.map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </select>

            <select
              value={effectiveScheme}
              onChange={(e) => setScheme(e.target.value === "https" ? "https" : "http")}
              className="h-9 px-2 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--muted-foreground)]"
            >
              <option value="http">http://</option>
              <option value="https">https://</option>
            </select>

            <select
              value={effectiveHost}
              onChange={(e) => {
                const nextHost = e.target.value;
                setHost(nextHost);
                const opt = domainOptions.find((d) => d.host === nextHost);
                if (opt) setScheme(opt.scheme);
              }}
              className="h-9 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)] min-w-[180px]"
            >
              {domainOptions.length === 0 && !effectiveHost && <option value="">No SLD domains found</option>}
              {effectiveHost && !matchedDomain && (
                <option value={effectiveHost}>{effectiveHost} (not discovered)</option>
              )}
              {domainOptions.map((opt) => (
                <option key={`${opt.project}-${opt.host}`} value={opt.host}>
                  {opt.host} ({opt.running ? "running" : "stopped"})
                </option>
              ))}
            </select>

            <input
              type="text"
              value={uri}
              onChange={(e) => setUri(e.target.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === "Enter") handleSend();
              }}
              placeholder="/webhooks/stripe"
              className="flex-1 min-w-[180px] h-9 px-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)] focus:outline-none focus:border-[var(--primary)]"
            />

            <button
              type="button"
              onClick={handleSend}
              disabled={sending || !effectiveHost}
              className="flex items-center gap-1.5 h-9 px-4 rounded-lg bg-[var(--primary)] text-primary-foreground text-xs font-semibold hover:opacity-90 disabled:opacity-50 transition-opacity"
            >
              {sending ? <Loader2 size={14} className="animate-spin" /> : <Send size={14} />}
              Send
            </button>
          </div>

          {/* Webhook HMAC Signature Config */}
          <div className="rounded-lg border border-[var(--border)] bg-[var(--background)]/50 p-3 space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <span className="flex items-center gap-1.5 text-xs font-medium text-[var(--foreground)]">
                <KeyRound size={13} className="text-amber-400" />
                Webhook HMAC Signature
              </span>
              <select
                value={signProvider}
                onChange={(e) => setSignProvider(e.target.value as WebhookSignConfig["provider"])}
                className="h-8 px-2 rounded-md bg-[var(--card)] border border-[var(--border)] text-xs text-[var(--foreground)]"
              >
                {SIGN_PROVIDERS.map((p) => (
                  <option key={p.value} value={p.value}>
                    {p.label}
                  </option>
                ))}
              </select>
              {signProvider === "custom" && (
                <input
                  type="text"
                  value={signHeader}
                  onChange={(e) => setSignHeader(e.target.value)}
                  placeholder="X-Webhook-Signature"
                  className="h-8 px-2.5 rounded-md bg-[var(--card)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)] w-48"
                />
              )}
              {signProvider && signProvider !== "none" && (
                <input
                  type="password"
                  value={signSecret}
                  onChange={(e) => setSignSecret(e.target.value)}
                  placeholder="Signing secret (whsec_..., sk_test_...)"
                  className="flex-1 min-w-[200px] h-8 px-2.5 rounded-md bg-[var(--card)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)]"
                />
              )}
            </div>
            {signProvider && signProvider !== "none" && (
              <p className="text-[11px] text-[var(--muted-foreground)]">
                {SIGN_PROVIDERS.find((p) => p.value === signProvider)?.hint} — computed server-side over the exact raw
                request body on send.
              </p>
            )}
          </div>

          {/* Headers & Body */}
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-[11px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                  Headers (Key: Value)
                </label>
                <select
                  value={contentType}
                  onChange={(e) => setContentType(e.target.value)}
                  className="h-6 px-2 rounded bg-[var(--background)] border border-[var(--border)] text-[11px] font-mono text-[var(--muted-foreground)]"
                >
                  <option value="application/json">application/json</option>
                  <option value="application/x-www-form-urlencoded">application/x-www-form-urlencoded</option>
                  <option value="text/plain">text/plain</option>
                  <option value="">No Content-Type</option>
                </select>
              </div>
              <textarea
                rows={6}
                value={headersText}
                onChange={(e) => setHeadersText(e.target.value)}
                placeholder={"Authorization: Bearer ...\nX-Custom: value"}
                className="w-full p-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)] focus:outline-none focus:border-[var(--primary)] resize-y"
              />
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-[11px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                  Request Body
                </label>
                <button
                  type="button"
                  onClick={formatJsonBody}
                  className="flex items-center gap-1 text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                >
                  <FileJson size={12} /> Format JSON
                </button>
              </div>
              <textarea
                rows={6}
                value={body}
                onChange={(e) => setBody(e.target.value)}
                disabled={method === "GET" || method === "HEAD"}
                placeholder='{"event": "order.paid"}'
                className="w-full p-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)] focus:outline-none focus:border-[var(--primary)] disabled:opacity-50 resize-y"
              />
            </div>
          </div>
        </div>

        {/* Response Viewer */}
        {sendError && (
          <div className="rounded-xl border border-red-500/30 bg-red-500/10 px-4 py-3 text-xs text-red-400">
            {sendError}
          </div>
        )}

        {response && (
          <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 border-b border-[var(--border)] bg-[var(--background)]/50">
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span
                  className={cn(
                    "px-2 py-0.5 rounded font-mono font-bold",
                    response.status < 300
                      ? "bg-emerald-500/15 text-emerald-400"
                      : response.status < 400
                        ? "bg-blue-500/15 text-blue-400"
                        : "bg-red-500/15 text-red-400",
                  )}
                >
                  {response.status}
                </span>
                <span className="font-mono text-[var(--muted-foreground)]">{response.duration_ms} ms</span>
                {response.content_type && (
                  <span className="font-mono text-[var(--muted-foreground)] truncate max-w-[240px]">
                    {response.content_type}
                  </span>
                )}
                {response.location && (
                  <span className="font-mono text-blue-400 truncate max-w-[240px]">→ {response.location}</span>
                )}
              </div>
              <button
                type="button"
                onClick={copyResponse}
                className="flex items-center gap-1 px-2 py-1 rounded-md text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--muted)]"
              >
                {copiedResp ? <Check size={12} className="text-emerald-400" /> : <Copy size={12} />}
                {copiedResp ? "Copied" : "Copy"}
              </button>
            </div>
            {response.signed_header && (
              <div className="px-4 py-1.5 border-b border-[var(--border)]/60 bg-amber-500/5 text-[11px] font-mono text-amber-300 truncate">
                Signed: {response.signed_header}: {response.signed_value}
              </div>
            )}
            <pre className="p-4 text-xs font-mono text-[var(--foreground)] overflow-x-auto max-h-80 whitespace-pre-wrap break-words">
              {prettyBody(response.body_preview, response.content_type) || "(empty response body)"}
            </pre>
            {response.truncated && (
              <div className="px-4 py-1.5 border-t border-[var(--border)] text-[11px] text-[var(--muted-foreground)]">
                Response preview truncated at 64 KB.
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

