import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeftRight, BookmarkPlus, Check, Layers, Loader2, Lock, Trash2 } from "lucide-react";
import { v2 } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const STANDARD_SOURCES = [".env", ".env.example", ".env.local", ".env.testing", ".env.development"];

export function EnvProfilesBar({
  projectId,
  onRestart,
}: {
  projectId: string;
  onRestart?: () => void;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const profilesQuery = useQuery({
    queryKey: ["v2", "env-profiles", projectId],
    queryFn: () => v2.envProfiles(projectId),
  });
  const profiles = profilesQuery.data?.profiles ?? [];

  const [newName, setNewName] = useState("");
  const [saving, setSaving] = useState(false);
  const [applyingId, setApplyingId] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const deleteTimerRef = useRef<number | null>(null);

  // Side-by-side masked diff viewer state
  const [showCompare, setShowCompare] = useState(false);
  const [sourceA, setSourceA] = useState(".env");
  const [sourceB, setSourceB] = useState(".env.example");
  const [onlyDiffs, setOnlyDiffs] = useState(true);

  useEffect(
    () => () => {
      if (deleteTimerRef.current !== null) window.clearTimeout(deleteTimerRef.current);
    },
    [],
  );

  const compareQuery = useQuery({
    queryKey: ["v2", "env-compare", projectId, sourceA, sourceB],
    queryFn: () => v2.compareEnv(projectId, sourceA, sourceB),
    enabled: showCompare,
  });

  const handleSaveProfile = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newName.trim()) return;
    setSaving(true);
    try {
      const saved = await v2.saveEnvProfile(projectId, { name: newName.trim() });
      setNewName("");
      queryClient.invalidateQueries({ queryKey: ["v2", "env-profiles", projectId] });
      success("Env profile saved", `Snapshot "${saved.name}" (${saved.var_count} vars) saved in SLD.`);
    } catch (err) {
      toastError("Could not save profile", (err as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleApply = async (id: string) => {
    setApplyingId(id);
    try {
      const res = await v2.applyEnvProfile(projectId, id);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-diff", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-backups", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-profiles", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-compare", projectId] }),
      ]);
      success(
        `Switched .env to "${res.name}"`,
        onRestart
          ? "Previous .env backed up. Restart the project so containers pick up the new values."
          : "Previous .env was automatically backed up.",
      );
    } catch (err) {
      toastError("Could not apply profile", (err as Error).message);
    } finally {
      setApplyingId(null);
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
      await v2.deleteEnvProfile(projectId, id);
      if (sourceA === `profile:${id}`) setSourceA(".env");
      if (sourceB === `profile:${id}`) setSourceB(".env.example");
      queryClient.invalidateQueries({ queryKey: ["v2", "env-profiles", projectId] });
      queryClient.invalidateQueries({ queryKey: ["v2", "env-compare", projectId] });
      success("Profile deleted");
    } catch (err) {
      toastError("Could not delete profile", (err as Error).message);
    }
  };

  const compareOptions = [
    ...STANDARD_SOURCES.map((s) => ({ value: s, label: s })),
    ...profiles.map((p) => ({ value: `profile:${p.id}`, label: `Profile: ${p.name}` })),
  ];

  const rows = (compareQuery.data?.rows ?? []).filter((r) => !onlyDiffs || r.status !== "same");

  return (
    <div className="mb-4 rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Layers size={15} className="text-blue-400" />
          <h3 className="text-sm font-semibold text-[var(--foreground)]">.env Profiles &amp; Masked Diff</h3>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <form onSubmit={handleSaveProfile} className="flex items-center gap-1.5">
            <input
              type="text"
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="Save .env as (e.g. local, staging)…"
              className="h-8 w-52 rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs"
            />
            <button
              type="submit"
              disabled={saving || !newName.trim()}
              className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-md bg-[var(--primary)] text-primary-foreground text-xs font-medium disabled:opacity-50"
            >
              {saving ? <Loader2 size={12} className="animate-spin" /> : <BookmarkPlus size={12} />}
              Save Profile
            </button>
          </form>
          <button
            type="button"
            onClick={() => setShowCompare((v) => !v)}
            className={cn(
              "inline-flex items-center gap-1.5 h-8 px-2.5 rounded-md border text-xs font-medium transition-colors",
              showCompare
                ? "border-blue-500/40 bg-blue-500/15 text-blue-300"
                : "border-[var(--border)] bg-[var(--background)] text-[var(--foreground)] hover:bg-[var(--card-hover)]",
            )}
          >
            <ArrowLeftRight size={13} />
            {showCompare ? "Hide Diff" : "Compare Files"}
          </button>
        </div>
      </div>

      {profiles.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {profiles.map((p) => (
            <div
              key={p.id}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs",
                p.active
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                  : "border-[var(--border)] bg-[var(--background)] text-[var(--foreground)]",
              )}
            >
              {p.active && <Check size={12} className="text-emerald-400" />}
              <span className="font-medium">{p.name}</span>
              <span className="text-[10px] font-mono opacity-70">({p.var_count})</span>
              {!p.active && (
                <button
                  type="button"
                  disabled={applyingId !== null}
                  onClick={() => handleApply(p.id)}
                  className="ml-1 rounded px-1.5 py-0.5 text-[10px] font-semibold bg-blue-500/15 text-blue-300 hover:bg-blue-500/25 disabled:opacity-50"
                >
                  {applyingId === p.id ? "Applying…" : "Switch"}
                </button>
              )}
              <button
                type="button"
                onClick={() => handleDelete(p.id)}
                title="Delete saved profile"
                className={cn(
                  "ml-0.5 rounded px-1 py-0.5 text-[10px] inline-flex items-center gap-0.5",
                  confirmDeleteId === p.id
                    ? "bg-red-600 text-white font-semibold"
                    : "text-[var(--muted-foreground)] hover:text-red-400",
                )}
              >
                <Trash2 size={11} />
                {confirmDeleteId === p.id && <span>Confirm?</span>}
              </button>
            </div>
          ))}
        </div>
      )}

      {showCompare && (
        <div className="rounded-lg border border-[var(--border)] bg-[var(--background)]/50 p-3 space-y-2.5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <select
                value={sourceA}
                onChange={(e) => setSourceA(e.target.value)}
                className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 font-mono text-xs"
              >
                {compareOptions.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              <span className="text-[var(--muted-foreground)]">vs</span>
              <select
                value={sourceB}
                onChange={(e) => setSourceB(e.target.value)}
                className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 font-mono text-xs"
              >
                {compareOptions.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
            </div>
            <div className="flex items-center gap-3">
              {compareQuery.data && (
                <span className="font-mono text-[11px] text-[var(--muted-foreground)]">
                  {compareQuery.data.counts.changed} changed · {compareQuery.data.counts.only_a} only left ·{" "}
                  {compareQuery.data.counts.only_b} only right
                </span>
              )}
              <label className="inline-flex items-center gap-1.5 cursor-pointer select-none text-[var(--muted-foreground)]">
                <input type="checkbox" checked={onlyDiffs} onChange={(e) => setOnlyDiffs(e.target.checked)} />
                Differences only
              </label>
            </div>
          </div>

          <div className="rounded-md border border-[var(--border)] overflow-x-auto max-h-64 overflow-y-auto">
            {compareQuery.isLoading ? (
              <div className="p-4 text-[var(--muted-foreground)]">Comparing…</div>
            ) : rows.length === 0 ? (
              <div className="p-4 text-center text-[var(--muted-foreground)]">
                {onlyDiffs ? "No differences between these two env sources." : "Both sources are empty."}
              </div>
            ) : (
              <table className="w-full text-xs font-mono">
                <thead className="bg-[var(--card)] text-[10px] uppercase text-[var(--muted-foreground)] sticky top-0">
                  <tr>
                    <th className="text-left px-2.5 py-1.5">Key</th>
                    <th className="text-left px-2.5 py-1.5">Status</th>
                    <th className="text-left px-2.5 py-1.5">{compareQuery.data?.label_a || sourceA}</th>
                    <th className="text-left px-2.5 py-1.5">{compareQuery.data?.label_b || sourceB}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border)]/50">
                  {rows.map((r) => (
                    <tr key={r.key}>
                      <td className="px-2.5 py-1.5 font-semibold text-[var(--foreground)] whitespace-nowrap">
                        <span className="inline-flex items-center gap-1">
                          {r.is_secret && <Lock size={10} className="text-amber-400" />}
                          {r.key}
                        </span>
                      </td>
                      <td className="px-2.5 py-1.5 whitespace-nowrap">
                        <span
                          className={cn(
                            "px-1.5 py-0.5 rounded text-[10px] font-sans font-semibold",
                            r.status === "changed"
                              ? "bg-amber-500/15 text-amber-300"
                              : r.status === "only_a"
                                ? "bg-emerald-500/15 text-emerald-300"
                                : r.status === "only_b"
                                  ? "bg-red-500/15 text-red-300"
                                  : "bg-slate-500/15 text-slate-400",
                          )}
                        >
                          {r.status === "only_a" ? "only left" : r.status === "only_b" ? "only right" : r.status}
                        </span>
                      </td>
                      <td className="px-2.5 py-1.5 text-[var(--muted-foreground)] break-all">{r.value_a || "—"}</td>
                      <td className="px-2.5 py-1.5 text-[var(--muted-foreground)] break-all">{r.value_b || "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

