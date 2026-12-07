import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bookmark, Play, Sparkles, Terminal, Trash2 } from "lucide-react";
import { v2, type ProjectView, type ReplEvalResult, type ReplSnippet } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const MODES = [
  { id: "tinker", label: "Laravel Tinker", placeholder: "echo App\\Models\\User::count();" },
  { id: "php", label: "PHP", placeholder: "echo json_encode(['php' => PHP_VERSION, 'time' => date('c')]);" },
  { id: "node", label: "Node.js", placeholder: "console.log({ node: process.version, cwd: process.cwd() });" },
  { id: "python", label: "Python", placeholder: "import sys; print(sys.version)" },
] as const;

type ReplMode = (typeof MODES)[number]["id"];

export function ReplCard({ project }: { project: ProjectView }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [mode, setMode] = useState<ReplMode>("tinker");
  const [code, setCode] = useState("echo json_encode(['php' => PHP_VERSION, 'env' => getenv('APP_ENV')]);");
  const [snippetName, setSnippetName] = useState("");
  const [running, setRunning] = useState(false);
  const [saving, setSaving] = useState(false);
  const [result, setResult] = useState<ReplEvalResult | null>(null);

  const { data: snippetsData } = useQuery({
    queryKey: ["v2", "project", project.id, "repl-snippets"],
    queryFn: () => v2.replSnippets(project.id),
  });

  const isRunning = project.running > 0;
  const activeModeMeta = MODES.find((m) => m.id === mode) ?? MODES[0];

  const runCode = async () => {
    if (!code.trim()) return;
    setRunning(true);
    try {
      const res = await v2.replEval(project.id, { mode, code });
      setResult(res);
    } catch (e) {
      toastError("REPL execution failed", (e as Error).message);
    } finally {
      setRunning(false);
    }
  };

  const saveSnippet = async () => {
    if (!snippetName.trim() || !code.trim()) return;
    setSaving(true);
    try {
      await v2.saveReplSnippet(project.id, { name: snippetName.trim(), mode, code });
      setSnippetName("");
      success("Snippet saved");
      queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id, "repl-snippets"] });
    } catch (e) {
      toastError("Could not save snippet", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const deleteSnippet = async (sn: ReplSnippet) => {
    try {
      await v2.deleteReplSnippet(project.id, sn.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id, "repl-snippets"] });
    } catch (e) {
      toastError("Could not delete snippet", (e as Error).message);
    }
  };

  return (
    <div className="mt-5 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold text-[var(--foreground)] flex items-center gap-2">
            <Sparkles size={15} className="text-purple-400" />
            Interactive Tinker &amp; REPL Scratchpad
          </h3>
          <p className="text-xs text-[var(--muted-foreground)]">
            Run ad-hoc Laravel Tinker, PHP, Node.js, or Python expressions directly inside this project&apos;s running
            container. Press <kbd className="px-1 py-0.5 rounded bg-[var(--muted)] font-mono text-[10px]">Ctrl+Enter</kbd> to
            run.
          </p>
        </div>

        <div className="flex items-center gap-1 rounded-lg border border-[var(--border)] bg-[var(--background)] p-0.5">
          {MODES.map((m) => (
            <button
              key={m.id}
              type="button"
              onClick={() => {
                setMode(m.id);
                if (!code.trim()) setCode(m.placeholder);
              }}
              className={cn(
                "px-2.5 py-1 rounded-md text-xs font-medium transition-colors",
                mode === m.id
                  ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              {m.label}
            </button>
          ))}
        </div>
      </div>

      <textarea
        value={code}
        onChange={(e) => setCode(e.target.value)}
        onKeyDown={(e) => {
          if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
            e.preventDefault();
            if (isRunning && !running) runCode();
          }
        }}
        rows={5}
        placeholder={activeModeMeta.placeholder}
        className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
      />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Button size="sm" disabled={!isRunning || !code.trim() || running} loading={running} onClick={runCode}>
            <Play size={12} /> Run in Container
          </Button>
          {!isRunning && (
            <span className="text-xs text-amber-400">Start this project to execute code inside its container.</span>
          )}
        </div>

        <div className="flex items-center gap-1.5">
          <input
            value={snippetName}
            onChange={(e) => setSnippetName(e.target.value)}
            placeholder="Save snippet as…"
            className="h-8 w-44 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs"
          />
          <Button
            size="sm"
            variant="secondary"
            disabled={!snippetName.trim() || !code.trim() || saving}
            loading={saving}
            onClick={saveSnippet}
          >
            <Bookmark size={12} /> Save
          </Button>
        </div>
      </div>

      {result && (
        <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--muted-foreground)]">
            <span className="inline-flex items-center gap-1.5 font-mono">
              <Terminal size={12} /> {result.container} ({result.mode})
            </span>
            <span className="flex items-center gap-2 font-mono">
              <span className={result.exit_code === 0 ? "text-emerald-400" : "text-red-400"}>
                exit {result.exit_code}
              </span>
              <span>{result.duration_ms} ms</span>
            </span>
          </div>
          {result.stdout && (
            <pre className="text-xs font-mono whitespace-pre-wrap break-words text-emerald-300 max-h-64 overflow-y-auto">
              {result.stdout}
            </pre>
          )}
          {result.stderr && (
            <pre className="text-xs font-mono whitespace-pre-wrap break-words text-red-300 max-h-48 overflow-y-auto">
              {result.stderr}
            </pre>
          )}
          {!result.stdout && !result.stderr && (
            <p className="text-xs italic text-[var(--muted-foreground)]">(no output)</p>
          )}
        </div>
      )}

      {(snippetsData?.snippets ?? []).length > 0 && (
        <div className="pt-2 border-t border-[var(--border)] space-y-1.5">
          <p className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
            Saved Snippets
          </p>
          <div className="flex flex-wrap gap-1.5">
            {(snippetsData?.snippets ?? []).map((sn) => (
              <div
                key={sn.id}
                className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 py-1 text-xs"
              >
                <button
                  type="button"
                  onClick={() => {
                    setMode((sn.mode as ReplMode) || "tinker");
                    setCode(sn.code);
                  }}
                  className="hover:text-blue-400 font-medium"
                >
                  {sn.name}
                  <span className="ml-1.5 text-[10px] font-mono text-[var(--muted-foreground)]">{sn.mode}</span>
                </button>
                <button
                  type="button"
                  onClick={() => deleteSnippet(sn)}
                  className="text-[var(--muted-foreground)] hover:text-red-400"
                >
                  <Trash2 size={11} />
                </button>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

