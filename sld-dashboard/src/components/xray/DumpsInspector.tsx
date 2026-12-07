import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Bug,
  Check,
  ChevronDown,
  ChevronRight,
  Code2,
  Copy,
  ExternalLink,
  GitCompare,
  OctagonX,
  Pause,
  Play,
  Send,
  Trash2,
} from "lucide-react";
import { v2, type DumpEntry, type RayLock } from "@/api/v2";
import { cn } from "@/lib/utils";
import { useToast } from "@/hooks/useToast";

const COLOR_FILTERS = ["blue", "emerald", "amber", "red", "purple", "gray"] as const;

const colorDot: Record<string, string> = {
  blue: "bg-blue-400",
  emerald: "bg-emerald-400",
  green: "bg-emerald-400",
  amber: "bg-amber-400",
  yellow: "bg-amber-400",
  orange: "bg-amber-400",
  red: "bg-red-400",
  purple: "bg-purple-400",
  gray: "bg-slate-400",
};

const colorBorder: Record<string, string> = {
  blue: "border-l-blue-400",
  emerald: "border-l-emerald-400",
  green: "border-l-emerald-400",
  amber: "border-l-amber-400",
  yellow: "border-l-amber-400",
  orange: "border-l-amber-400",
  red: "border-l-red-400",
  purple: "border-l-purple-400",
  gray: "border-l-slate-400",
};

function canonicalColor(c?: string): string {
  if (!c) return "blue";
  if (c === "green") return "emerald";
  if (c === "yellow" || c === "orange") return "amber";
  return c;
}

function formatPayload(raw: unknown): string {
  if (typeof raw === "string") return raw;
  try {
    return JSON.stringify(raw, null, 2);
  } catch {
    return String(raw);
  }
}

function buildSnippets(ingestUrl: string, rayUrl: string, dumpKey: string) {
  let host = "host.docker.internal";
  let port = "2025";
  try {
    const u = new URL(rayUrl);
    host = u.hostname;
    port = u.port || (u.protocol === "https:" ? "443" : "80");
  } catch {
    /* keep defaults */
  }
  return {
    ray: `// Drop-in Spatie Ray protocol (works with ray(), ray()->color('red'), ray()->pause()!)
// Option A: In Laravel config/ray.php or .env:
//   RAY_HOST=${host}
//   RAY_PORT=${port}
//   (or POST native Ray envelopes straight to ${rayUrl})
//
// Option B: Zero-dependency PHP helper speaking Ray JSON protocol:
function ray_sld(mixed ...$values): void {
    $bt = debug_backtrace(DEBUG_BACKTRACE_IGNORE_ARGS, 1)[0] ?? [];
    @file_get_contents('${rayUrl}', false, stream_context_create([
        'http' => [
            'method' => 'POST',
            'timeout' => 1,
            'header' => "Content-Type: application/json\\r\\nX-SLD-Dump-Key: ${dumpKey}\\r\\n",
            'content' => json_encode([
                'uuid' => uniqid('ray-', true),
                'meta' => ['project_name' => env('APP_NAME', 'app')],
                'payloads' => [[
                    'type' => 'log',
                    'content' => ['values' => $values],
                    'origin' => ['file' => $bt['file'] ?? '', 'line_number' => $bt['line'] ?? 0],
                ]],
            ]),
        ],
    ]));
}`,
    php: `// PHP / Laravel helper (put in app/helpers.php or call directly)
function sld_dump(mixed $value, string $label = '', string $color = 'blue'): void {
    $bt = debug_backtrace(DEBUG_BACKTRACE_IGNORE_ARGS, 1)[0] ?? [];
    @file_get_contents('${ingestUrl}', false, stream_context_create([
        'http' => [
            'method' => 'POST',
            'timeout' => 1,
            'header' => "Content-Type: application/json\\r\\nX-SLD-Dump-Key: ${dumpKey}\\r\\n",
            'content' => json_encode([
                'project' => env('APP_NAME', 'app'),
                'label' => $label,
                'color' => $color,
                'file' => $bt['file'] ?? '',
                'line' => $bt['line'] ?? 0,
                'value' => $value,
            ]),
        ],
    ]));
}`,
    js: `// Node / JS / TS helper
export function sldDump(value, { project = 'app', label = '', color = 'blue' } = {}) {
  fetch('${ingestUrl}', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-SLD-Dump-Key': '${dumpKey}' },
    body: JSON.stringify({ project, label, color, value }),
  }).catch(() => {});
}`,
    python: `# Python helper
import json, urllib.request
def sld_dump(value, project="app", label="", color="blue"):
    req = urllib.request.Request(
        "${ingestUrl}",
        data=json.dumps({"project": project, "label": label, "color": color, "value": value}).encode(),
        headers={"Content-Type": "application/json", "X-SLD-Dump-Key": "${dumpKey}"},
    )
    try: urllib.request.urlopen(req, timeout=1)
    except Exception: pass`,
    curl: `curl -X POST '${rayUrl}' \\
  -H 'Content-Type: application/json' \\
  -H 'X-SLD-Dump-Key: ${dumpKey}' \\
  -d '{"uuid":"demo-1","meta":{"project_name":"demo"},"payloads":[{"type":"log","content":{"values":[{"ok":true,"items":[1,2,3]}]},"origin":{"file":"app/Order.php","line_number":42}},{"type":"color","content":{"color":"emerald"}}]}'`,
  };
}

function JsonTreeNode({ name, value, depth = 0 }: { name?: string; value: unknown; depth?: number }) {
  const [open, setOpen] = useState(depth < 2);

  if (value === null || value === undefined || typeof value !== "object") {
    let cls = "text-sky-300";
    let rendered = String(value);
    if (typeof value === "string") {
      cls = "text-emerald-300";
      rendered = JSON.stringify(value);
    } else if (typeof value === "number") {
      cls = "text-amber-300";
    } else if (typeof value === "boolean") {
      cls = "text-purple-300";
    } else if (value === null) {
      cls = "text-slate-400 italic";
      rendered = "null";
    }
    return (
      <div className="leading-5" style={{ paddingLeft: depth * 14 }}>
        {name !== undefined && <span className="text-slate-300">{name}: </span>}
        <span className={cls}>{rendered}</span>
      </div>
    );
  }

  const isArr = Array.isArray(value);
  const entries = isArr
    ? (value as unknown[]).map((v, i) => [String(i), v] as const)
    : Object.entries(value as Record<string, unknown>);

  return (
    <div>
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        style={{ paddingLeft: depth * 14 }}
        className="flex items-center gap-1 text-left hover:text-white leading-5 w-full"
      >
        {open ? <ChevronDown size={12} className="shrink-0 opacity-70" /> : <ChevronRight size={12} className="shrink-0 opacity-70" />}
        {name !== undefined && <span className="text-slate-300">{name}: </span>}
        <span className="text-slate-400">
          {isArr ? `Array(${entries.length})` : `Object{${entries.length}}`}
        </span>
      </button>
      {open &&
        entries.map(([k, v]) => <JsonTreeNode key={k} name={k} value={v} depth={depth + 1} />)}
    </div>
  );
}

function computeLineDiff(leftText: string, rightText: string) {
  const a = leftText.split("\n");
  const b = rightText.split("\n");
  const max = Math.max(a.length, b.length);
  const rows: { line: number; left: string; right: string; changed: boolean }[] = [];
  for (let i = 0; i < max; i++) {
    const l = a[i] ?? "";
    const r = b[i] ?? "";
    rows.push({ line: i + 1, left: l, right: r, changed: l !== r });
  }
  return rows;
}

export function DumpsInspector({ search }: { search: string }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [paused, setPaused] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [compareId, setCompareId] = useState<string | null>(null);
  const [projectFilter, setProjectFilter] = useState<string>("");
  const [colorFilter, setColorFilter] = useState<string>("");
  const [viewMode, setViewMode] = useState<"tree" | "raw">("tree");
  const [showSetup, setShowSetup] = useState(false);
  const [lang, setLang] = useState<"ray" | "php" | "js" | "python" | "curl">("ray");
  const [copied, setCopied] = useState(false);
  const [releasingHash, setReleasingHash] = useState<string | null>(null);

  const { data, isLoading, error } = useQuery({
    queryKey: ["v2", "dumps"],
    queryFn: () => v2.dumps(),
    refetchInterval: paused ? false : 1500,
  });

  const dumps = useMemo(() => data?.dumps ?? [], [data?.dumps]);
  const activeLocks = useMemo<RayLock[]>(() => data?.active_locks ?? [], [data?.active_locks]);
  const projects = useMemo(
    () => Array.from(new Set(dumps.map((d) => d.project).filter(Boolean) as string[])).sort(),
    [dumps],
  );

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return dumps.filter((d) => {
      if (projectFilter && d.project !== projectFilter) return false;
      if (colorFilter && canonicalColor(d.color) !== colorFilter) return false;
      if (!q) return true;
      return [d.project ?? "", d.label ?? "", d.file ?? "", d.payload_type ?? "", formatPayload(d.payload)]
        .join(" ")
        .toLowerCase()
        .includes(q);
    });
  }, [dumps, projectFilter, colorFilter, search]);

  const selected: DumpEntry | null = filtered.find((d) => d.id === selectedId) ?? filtered[0] ?? null;
  const compareTarget: DumpEntry | null = compareId ? dumps.find((d) => d.id === compareId) ?? null : null;

  const snippets = buildSnippets(
    data?.ingest_url || "http://host.docker.internal:2025/api/dumps",
    data?.ray_url || "http://host.docker.internal:2025/api/ray",
    data?.dump_key || "<dump-key>",
  );

  const sendTest = async () => {
    try {
      const created = await v2.sendTestDump({
        project: "sld-test",
        label: "Sample Ray Dump",
        color: "emerald",
        file: "XRay.tsx",
        line: 1,
        value: {
          message: "Live Ray & Dump Inspector is working!",
          timestamp: new Date().toISOString(),
          user: { id: 42, role: "admin" },
          items: [1, 2, 3],
        },
      });
      setSelectedId(created.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "dumps"] });
    } catch (e) {
      toastError("Could not send test dump", (e as Error).message);
    }
  };

  const clear = async () => {
    await v2.clearDumps(projectFilter || undefined);
    setSelectedId(null);
    setCompareId(null);
    queryClient.invalidateQueries({ queryKey: ["v2", "dumps"] });
  };

  const releaseLock = async (hash: string, stopExecution: boolean) => {
    setReleasingHash(hash);
    try {
      await v2.releaseRayLock(hash, stopExecution);
      success(stopExecution ? "Execution stopped" : "Execution resumed");
      queryClient.invalidateQueries({ queryKey: ["v2", "dumps"] });
    } catch (e) {
      toastError("Could not release lock", (e as Error).message);
    } finally {
      setReleasingHash(null);
    }
  };

  const openInEditor = async (file: string, line?: number, project?: string) => {
    try {
      const res = await fetch("/api/system/open-editor", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-SLD-Request": "1" },
        body: JSON.stringify({ path: file, line: line || 0, project: project || "" }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(body.error || res.statusText);
      }
      if (body.url) {
        window.location.href = body.url;
      }
      success("Opened in editor", line ? `${file}:${line}` : file);
    } catch (e) {
      toastError("Could not open in IDE", (e as Error).message);
    }
  };

  const copySnippet = async () => {
    try {
      await navigator.clipboard.writeText(snippets[lang]);
      setCopied(true);
      success("Snippet copied");
      setTimeout(() => setCopied(false), 2000);
    } catch {
      /* ignore */
    }
  };

  const diffRows = useMemo(() => {
    if (!selected || !compareTarget) return null;
    return computeLineDiff(formatPayload(compareTarget.payload), formatPayload(selected.payload));
  }, [selected, compareTarget]);

  return (
    <div className="flex-1 flex flex-col gap-3 min-h-0">
      {activeLocks.length > 0 && (
        <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-3 flex flex-wrap items-center justify-between gap-2">
          <div className="space-y-0.5">
            <p className="text-xs font-semibold text-amber-300">
              {activeLocks.length} Paused Execution Lock{activeLocks.length === 1 ? "" : "s"} (ray()-&gt;pause)
            </p>
            <p className="text-[11px] text-amber-200/80">
              {activeLocks[0].label || activeLocks[0].hash}
            </p>
          </div>
          <div className="flex items-center gap-2">
            {activeLocks.map((lk) => (
              <div key={lk.hash} className="flex items-center gap-1.5">
                <button
                  type="button"
                  disabled={releasingHash === lk.hash}
                  onClick={() => releaseLock(lk.hash, false)}
                  className="flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-medium bg-emerald-500/20 text-emerald-300 border border-emerald-500/40 hover:bg-emerald-500/30 disabled:opacity-50"
                >
                  <Play size={12} /> Continue
                </button>
                <button
                  type="button"
                  disabled={releasingHash === lk.hash}
                  onClick={() => releaseLock(lk.hash, true)}
                  className="flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-medium bg-red-500/20 text-red-300 border border-red-500/40 hover:bg-red-500/30 disabled:opacity-50"
                >
                  <OctagonX size={12} /> Stop Execution
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 px-1">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-[var(--muted-foreground)]">
            {filtered.length} dump{filtered.length === 1 ? "" : "s"} · Ray-compatible
          </span>
          {projects.length > 0 && (
            <select
              value={projectFilter}
              onChange={(e) => setProjectFilter(e.target.value)}
              className="h-7 rounded-md border border-[var(--border)] bg-[var(--card)] px-2 text-xs text-[var(--foreground)]"
            >
              <option value="">All projects</option>
              {projects.map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
            </select>
          )}
          <div className="flex items-center gap-1 pl-1">
            <button
              type="button"
              onClick={() => setColorFilter("")}
              className={cn(
                "px-2 py-0.5 rounded-full text-[11px] border transition-colors",
                colorFilter === ""
                  ? "border-[var(--primary)] bg-[var(--primary)]/15 text-[var(--foreground)]"
                  : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              All
            </button>
            {COLOR_FILTERS.map((c) => (
              <button
                key={c}
                type="button"
                title={`Filter ${c}`}
                onClick={() => setColorFilter((cur) => (cur === c ? "" : c))}
                className={cn(
                  "w-5 h-5 rounded-full flex items-center justify-center border transition-transform",
                  colorFilter === c ? "border-white scale-110" : "border-transparent opacity-70 hover:opacity-100",
                )}
              >
                <span className={cn("w-3 h-3 rounded-full", colorDot[c])} />
              </button>
            ))}
          </div>
        </div>

        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setShowSetup((v) => !v)}
            className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-[var(--border)] bg-[var(--card)] hover:bg-[var(--card-hover)]"
          >
            <Code2 size={13} /> {showSetup ? "Hide Ray / Dump setup" : "Ray & Dump setup"}
          </button>
          <button
            type="button"
            onClick={sendTest}
            className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-blue-500/15 text-blue-400 border border-blue-500/30 hover:bg-blue-500/25"
          >
            <Send size={13} /> Test dump
          </button>
          <button
            type="button"
            onClick={() => setPaused((p) => !p)}
            className={cn(
              "flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium",
              paused ? "bg-amber-500/10 text-amber-400" : "bg-emerald-500/10 text-emerald-400",
            )}
          >
            {paused ? <Play size={13} /> : <Pause size={13} />}
            {paused ? "Paused" : "Live"}
          </button>
          <button
            type="button"
            onClick={clear}
            disabled={dumps.length === 0}
            className="flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs text-[var(--muted-foreground)] hover:text-red-400 disabled:opacity-40"
          >
            <Trash2 size={13} /> Clear
          </button>
        </div>
      </div>

      {showSetup && (
        <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-3 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1">
              {(["ray", "php", "js", "python", "curl"] as const).map((l) => (
                <button
                  key={l}
                  type="button"
                  onClick={() => setLang(l)}
                  className={cn(
                    "px-2.5 py-1 rounded-md text-xs font-medium uppercase",
                    lang === l
                      ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                      : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                  )}
                >
                  {l === "ray" ? "Spatie Ray" : l}
                </button>
              ))}
            </div>
            <button
              type="button"
              onClick={copySnippet}
              className="flex items-center gap-1 text-xs text-blue-400 hover:underline"
            >
              {copied ? <Check size={12} /> : <Copy size={12} />}
              {copied ? "Copied" : "Copy snippet"}
            </button>
          </div>
          <pre className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-3 text-[11px] font-mono overflow-x-auto text-[var(--foreground)]">
            {snippets[lang]}
          </pre>
        </div>
      )}

      <div className="flex-1 flex gap-4 min-h-0">
        <div className="w-5/12 flex flex-col bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-hidden">
          <div className="flex-1 overflow-y-auto">
            {isLoading && <p className="p-4 text-sm text-[var(--muted-foreground)]">Loading…</p>}
            {error && <p className="p-4 text-sm text-red-400">{(error as Error).message}</p>}
            {!isLoading && !error && filtered.length === 0 && (
              <div className="p-8 text-center text-sm text-[var(--muted-foreground)] space-y-2">
                <Bug size={28} className="mx-auto opacity-50" />
                <p>No dumps{search || colorFilter ? " match this filter" : " yet"}.</p>
                <p className="text-xs">
                  Point Spatie Ray at <code className="font-mono">/api/ray</code> or click{" "}
                  <strong>Ray &amp; Dump setup</strong> for snippets.
                </p>
              </div>
            )}
            {filtered.map((d) => {
              const preview = formatPayload(d.payload).replace(/\s+/g, " ").slice(0, 120);
              const isCompare = compareId === d.id;
              return (
                <div
                  key={d.id}
                  onClick={() => setSelectedId(d.id)}
                  role="button"
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") setSelectedId(d.id);
                  }}
                  className={cn(
                    "w-full text-left px-4 py-2.5 border-b border-[var(--border)] border-l-2 hover:bg-[var(--card-hover)] transition-colors cursor-pointer",
                    d.color ? colorBorder[d.color] || "border-l-transparent" : "border-l-transparent",
                    selected?.id === d.id && "bg-blue-500/10",
                  )}
                >
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span className="flex items-center gap-1.5 min-w-0">
                      <span className={cn("w-2 h-2 rounded-full shrink-0", colorDot[d.color || "blue"] || "bg-blue-400")} />
                      <span className="font-semibold text-[var(--foreground)] truncate">
                        {d.label || d.project || `Dump #${d.id}`}
                      </span>
                      {d.payload_type && (
                        <span className="px-1.5 py-0.5 rounded bg-purple-500/15 text-[10px] font-mono text-purple-300">
                          {d.payload_type}
                        </span>
                      )}
                      {d.project && d.label && (
                        <span className="px-1.5 py-0.5 rounded bg-[var(--muted)] text-[10px] font-mono text-[var(--muted-foreground)]">
                          {d.project}
                        </span>
                      )}
                    </span>
                    <div className="flex items-center gap-2 shrink-0">
                      <button
                        type="button"
                        title="Pin as diff baseline"
                        onClick={(e) => {
                          e.stopPropagation();
                          setCompareId((cur) => (cur === d.id ? null : d.id));
                        }}
                        className={cn(
                          "px-1.5 py-0.5 rounded text-[10px] border transition-colors",
                          isCompare
                            ? "border-blue-400 bg-blue-500/20 text-blue-300"
                            : "border-transparent text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                        )}
                      >
                        <GitCompare size={11} />
                      </button>
                      <span className="text-[11px] font-mono text-[var(--muted-foreground)]">
                        {new Date(d.time).toLocaleTimeString()}
                      </span>
                    </div>
                  </div>
                  <p className="mt-1 font-mono text-[11px] text-[var(--muted-foreground)] truncate">{preview}</p>
                  {d.file && (
                    <p className="mt-0.5 text-[10px] font-mono text-[var(--muted-foreground)]/70 truncate">
                      {d.file}
                      {d.line ? `:${d.line}` : ""}
                    </p>
                  )}
                </div>
              );
            })}
          </div>
        </div>

        <div className="w-7/12 bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-y-auto p-4">
          {selected ? (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border)] pb-2.5">
                <div className="min-w-0">
                  <h3 className="text-sm font-semibold text-[var(--foreground)] flex items-center gap-2">
                    <span>{selected.label || `Dump #${selected.id}`}</span>
                    {compareTarget && compareTarget.id !== selected.id && (
                      <span className="text-[11px] font-normal px-2 py-0.5 rounded bg-blue-500/15 text-blue-300">
                        Diff vs #{compareTarget.id}
                      </span>
                    )}
                  </h3>
                  <div className="flex flex-wrap items-center gap-1.5 text-xs text-[var(--muted-foreground)] mt-0.5">
                    <span>{new Date(selected.time).toLocaleString()}</span>
                    {selected.project && <span>· {selected.project}</span>}
                    {selected.file && (
                      <button
                        type="button"
                        onClick={() => openInEditor(selected.file!, selected.line, selected.project)}
                        className="inline-flex items-center gap-1 text-blue-400 hover:underline font-mono text-[11px]"
                        title="Open file in IDE"
                      >
                        · {selected.file}
                        {selected.line ? `:${selected.line}` : ""}
                        <ExternalLink size={10} />
                      </button>
                    )}
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  {compareTarget && (
                    <button
                      type="button"
                      onClick={() => setCompareId(null)}
                      className="text-xs px-2 py-1 rounded border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                    >
                      Clear diff
                    </button>
                  )}
                  <div className="flex rounded-md border border-[var(--border)] overflow-hidden text-[11px]">
                    <button
                      type="button"
                      onClick={() => setViewMode("tree")}
                      className={cn(
                        "px-2 py-1",
                        viewMode === "tree" ? "bg-[var(--primary)] text-[var(--primary-foreground)]" : "text-[var(--muted-foreground)]",
                      )}
                    >
                      Tree
                    </button>
                    <button
                      type="button"
                      onClick={() => setViewMode("raw")}
                      className={cn(
                        "px-2 py-1",
                        viewMode === "raw" ? "bg-[var(--primary)] text-[var(--primary-foreground)]" : "text-[var(--muted-foreground)]",
                      )}
                    >
                      Raw
                    </button>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      navigator.clipboard.writeText(formatPayload(selected.payload)).catch(() => undefined);
                      success("Payload copied");
                    }}
                    className="flex items-center gap-1 text-xs text-blue-400 hover:underline"
                  >
                    <Copy size={12} /> Copy
                  </button>
                </div>
              </div>

              {diffRows && compareTarget && compareTarget.id !== selected.id ? (
                <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] overflow-auto text-[11px] font-mono">
                  <div className="grid grid-cols-2 border-b border-[var(--border)] bg-[var(--muted)]/40 text-[var(--muted-foreground)]">
                    <div className="px-2.5 py-1.5 border-r border-[var(--border)]">
                      Baseline: {compareTarget.label || `#${compareTarget.id}`}
                    </div>
                    <div className="px-2.5 py-1.5">
                      Selected: {selected.label || `#${selected.id}`}
                    </div>
                  </div>
                  {diffRows.map((r) => (
                    <div
                      key={r.line}
                      className={cn("grid grid-cols-2 border-b border-[var(--border)]/40", r.changed && "bg-amber-500/5")}
                    >
                      <pre
                        className={cn(
                          "px-2.5 py-0.5 border-r border-[var(--border)] whitespace-pre-wrap break-all",
                          r.changed && r.left ? "bg-red-500/10 text-red-300" : "text-[var(--muted-foreground)]",
                        )}
                      >
                        {r.left}
                      </pre>
                      <pre
                        className={cn(
                          "px-2.5 py-0.5 whitespace-pre-wrap break-all",
                          r.changed && r.right ? "bg-emerald-500/10 text-emerald-300" : "text-[var(--muted-foreground)]",
                        )}
                      >
                        {r.right}
                      </pre>
                    </div>
                  ))}
                </div>
              ) : viewMode === "tree" && typeof selected.payload === "object" && selected.payload !== null ? (
                <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono overflow-auto">
                  <JsonTreeNode value={selected.payload} />
                </div>
              ) : (
                <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono whitespace-pre-wrap break-words text-[var(--foreground)] overflow-auto">
                  {formatPayload(selected.payload)}
                </pre>
              )}
            </div>
          ) : (
            <div className="h-full flex items-center justify-center text-sm text-[var(--muted-foreground)] text-center p-8">
              Select a dump to inspect its interactive tree, diff against another dump, or jump to source.
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
