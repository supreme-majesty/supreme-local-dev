import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bug, Check, Code2, Copy, Pause, Play, Send, Trash2 } from "lucide-react";
import { v2, type DumpEntry } from "@/api/v2";
import { cn } from "@/lib/utils";
import { useToast } from "@/hooks/useToast";

const colorDot: Record<string, string> = {
  blue: "bg-blue-400",
  emerald: "bg-emerald-400",
  green: "bg-emerald-400",
  amber: "bg-amber-400",
  yellow: "bg-amber-400",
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
  red: "border-l-red-400",
  purple: "border-l-purple-400",
  gray: "border-l-slate-400",
};

function formatPayload(raw: unknown): string {
  if (typeof raw === "string") return raw;
  try {
    return JSON.stringify(raw, null, 2);
  } catch {
    return String(raw);
  }
}

function buildSnippets(ingestUrl: string, dumpKey: string) {
  return {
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
                'file' => basename($bt['file'] ?? ''),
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
    curl: `curl -X POST '${ingestUrl}' \\
  -H 'Content-Type: application/json' \\
  -H 'X-SLD-Dump-Key: ${dumpKey}' \\
  -d '{"project":"demo","label":"Debug","color":"emerald","value":{"ok":true}}'`,
  };
}

export function DumpsInspector({ search }: { search: string }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [paused, setPaused] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [projectFilter, setProjectFilter] = useState<string>("");
  const [showSetup, setShowSetup] = useState(false);
  const [lang, setLang] = useState<"php" | "js" | "python" | "curl">("php");
  const [copied, setCopied] = useState(false);

  const { data, isLoading, error } = useQuery({
    queryKey: ["v2", "dumps"],
    queryFn: () => v2.dumps(),
    refetchInterval: paused ? false : 2000,
  });

  const dumps = useMemo(() => data?.dumps ?? [], [data?.dumps]);
  const projects = useMemo(
    () => Array.from(new Set(dumps.map((d) => d.project).filter(Boolean) as string[])).sort(),
    [dumps],
  );

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return dumps.filter((d) => {
      if (projectFilter && d.project !== projectFilter) return false;
      if (!q) return true;
      return [d.project ?? "", d.label ?? "", d.file ?? "", formatPayload(d.payload)]
        .join(" ")
        .toLowerCase()
        .includes(q);
    });
  }, [dumps, projectFilter, search]);

  const selected: DumpEntry | null = filtered.find((d) => d.id === selectedId) ?? filtered[0] ?? null;
  const snippets = buildSnippets(
    data?.ingest_url || "http://host.docker.internal:2025/api/dumps",
    data?.dump_key || "<dump-key>",
  );

  const sendTest = async () => {
    try {
      const created = await v2.sendTestDump({
        project: "sld-test",
        label: "Sample Dump",
        color: "emerald",
        file: "XRay.tsx",
        line: 1,
        value: { message: "Live dumps are working!", timestamp: new Date().toISOString(), items: [1, 2, 3] },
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
    queryClient.invalidateQueries({ queryKey: ["v2", "dumps"] });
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

  return (
    <div className="flex-1 flex flex-col gap-3 min-h-0">
      <div className="flex flex-wrap items-center justify-between gap-2 px-1">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-[var(--muted-foreground)]">
            {filtered.length} dump{filtered.length === 1 ? "" : "s"} · memory only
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
        </div>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setShowSetup((v) => !v)}
            className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-[var(--border)] bg-[var(--card)] hover:bg-[var(--card-hover)]"
          >
            <Code2 size={13} /> {showSetup ? "Hide setup snippets" : "How to send dumps"}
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
              {(["php", "js", "python", "curl"] as const).map((l) => (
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
                  {l}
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
        <div className="w-1/2 flex flex-col bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-hidden">
          <div className="flex-1 overflow-y-auto">
            {isLoading && <p className="p-4 text-sm text-[var(--muted-foreground)]">Loading…</p>}
            {error && <p className="p-4 text-sm text-red-400">{(error as Error).message}</p>}
            {!isLoading && !error && filtered.length === 0 && (
              <div className="p-8 text-center text-sm text-[var(--muted-foreground)] space-y-2">
                <Bug size={28} className="mx-auto opacity-50" />
                <p>No dumps{search ? " match this search" : " yet"}.</p>
                <p className="text-xs">
                  Click <strong>How to send dumps</strong> for copy-paste PHP, Node, Python, and curl helpers, or hit{" "}
                  <strong>Test dump</strong> to try it right now.
                </p>
              </div>
            )}
            {filtered.map((d) => {
              const preview = formatPayload(d.payload).replace(/\s+/g, " ").slice(0, 120);
              return (
                <button
                  key={d.id}
                  onClick={() => setSelectedId(d.id)}
                  className={cn(
                    "w-full text-left px-4 py-2.5 border-b border-[var(--border)] border-l-2 hover:bg-[var(--card-hover)] transition-colors",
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
                      {d.project && d.label && (
                        <span className="px-1.5 py-0.5 rounded bg-[var(--muted)] text-[10px] font-mono text-[var(--muted-foreground)]">
                          {d.project}
                        </span>
                      )}
                    </span>
                    <span className="text-[11px] font-mono text-[var(--muted-foreground)] shrink-0">
                      {new Date(d.time).toLocaleTimeString()}
                    </span>
                  </div>
                  <p className="mt-1 font-mono text-[11px] text-[var(--muted-foreground)] truncate">{preview}</p>
                  {d.file && (
                    <p className="mt-0.5 text-[10px] font-mono text-[var(--muted-foreground)]/70">
                      {d.file}
                      {d.line ? `:${d.line}` : ""}
                    </p>
                  )}
                </button>
              );
            })}
          </div>
        </div>

        <div className="w-1/2 bg-[var(--card)] rounded-xl border border-[var(--border)] overflow-y-auto p-4">
          {selected ? (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border)] pb-2.5">
                <div>
                  <h3 className="text-sm font-semibold text-[var(--foreground)]">
                    {selected.label || `Dump #${selected.id}`}
                  </h3>
                  <p className="text-xs text-[var(--muted-foreground)]">
                    {new Date(selected.time).toLocaleString()}
                    {selected.project && ` · ${selected.project}`}
                    {selected.file && ` · ${selected.file}${selected.line ? `:${selected.line}` : ""}`}
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() => {
                    navigator.clipboard.writeText(formatPayload(selected.payload)).catch(() => undefined);
                    success("Payload copied");
                  }}
                  className="flex items-center gap-1 text-xs text-blue-400 hover:underline"
                >
                  <Copy size={12} /> Copy JSON
                </button>
              </div>
              <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono whitespace-pre-wrap break-words text-[var(--foreground)] overflow-auto">
                {formatPayload(selected.payload)}
              </pre>
            </div>
          ) : (
            <div className="h-full flex items-center justify-center text-sm text-[var(--muted-foreground)] text-center p-8">
              Select a dump to inspect its full payload.
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

