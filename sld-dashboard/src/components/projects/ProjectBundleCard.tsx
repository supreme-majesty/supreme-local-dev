import { useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Archive, CheckCircle2, Download, FileUp, Loader2, ShieldCheck } from "lucide-react";
import { v2, type BundleImportResult, type ProjectView } from "@/api/v2";
import { useToast } from "@/hooks/useToast";

function formatBytes(n: number) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

export function ProjectBundleCard({
  project,
  onImported,
}: {
  project: ProjectView;
  onImported: () => void;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const fileRef = useRef<HTMLInputElement | null>(null);

  const [includeDb, setIncludeDb] = useState(true);
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [preview, setPreview] = useState<BundleImportResult | null>(null);
  const [inspecting, setInspecting] = useState(false);
  const [importing, setImporting] = useState(false);

  const [restoreConfig, setRestoreConfig] = useState(false);
  const [restoreEnvExample, setRestoreEnvExample] = useState(true);
  const [restoreRequests, setRestoreRequests] = useState(true);
  const [restoreSchedules, setRestoreSchedules] = useState(true);
  const [restoreDb, setRestoreDb] = useState(true);
  const [lastSummary, setLastSummary] = useState<string[] | null>(null);

  const onFileChosen = async (file: File | null) => {
    setSelectedFile(file);
    setPreview(null);
    setLastSummary(null);
    if (!file) return;
    setInspecting(true);
    try {
      const res = await v2.importProjectBundle(project.id, file, { dry_run: true });
      setPreview(res);
      setRestoreConfig(false); // opt-in for safety
      setRestoreEnvExample(res.env_example_present);
      setRestoreRequests(res.saved_request_count > 0);
      setRestoreSchedules(res.schedule_count > 0);
      setRestoreDb(Boolean(res.db_checkpoint));
    } catch (e) {
      toastError("Invalid project bundle", (e as Error).message);
      setSelectedFile(null);
    } finally {
      setInspecting(false);
    }
  };

  const applyImport = async () => {
    if (!selectedFile) return;
    setImporting(true);
    try {
      const res = await v2.importProjectBundle(project.id, selectedFile, {
        restore_config: restoreConfig,
        restore_env_example: restoreEnvExample,
        restore_requests: restoreRequests,
        restore_schedules: restoreSchedules,
        restore_db: restoreDb,
      });
      setLastSummary(res.summary);
      setPreview(null);
      setSelectedFile(null);
      if (fileRef.current) fileRef.current.value = "";
      queryClient.invalidateQueries({ queryKey: ["v2", "db", project.id] });
      queryClient.invalidateQueries({ queryKey: ["v2", "xray", "requests"] });
      queryClient.invalidateQueries({ queryKey: ["v2", "schedules"] });
      onImported();
      success("Bundle imported", res.summary[0] || "Selected items restored.");
    } catch (e) {
      toastError("Bundle import failed", (e as Error).message);
    } finally {
      setImporting(false);
    }
  };

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Archive size={16} className="text-cyan-400" />
          <h2 className="text-sm font-semibold text-[var(--foreground)]">Portable Backup &amp; Restore Bundle</h2>
          <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-300">
            <ShieldCheck size={11} /> Secrets Redacted
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <label className="inline-flex items-center gap-1.5 text-xs text-[var(--muted-foreground)] cursor-pointer select-none">
            <input
              type="checkbox"
              checked={includeDb}
              onChange={(e) => setIncludeDb(e.target.checked)}
              className="rounded border-[var(--border)]"
            />
            Include latest DB checkpoint
          </label>
          <a
            href={v2.projectBundleExportUrl(project.id, includeDb)}
            download
            className="inline-flex items-center gap-1.5 rounded-lg border border-cyan-500/40 bg-cyan-500/15 px-3 py-1.5 text-xs font-medium text-cyan-200 hover:bg-cyan-500/25 transition-colors"
          >
            <Download size={13} /> Export .tar.gz
          </a>
          <input
            ref={fileRef}
            type="file"
            accept=".tar.gz,.tgz,application/gzip"
            className="hidden"
            onChange={(e) => onFileChosen(e.target.files?.[0] ?? null)}
          />
          <button
            type="button"
            disabled={inspecting || importing}
            onClick={() => fileRef.current?.click()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-1.5 text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors disabled:opacity-50"
          >
            {inspecting ? <Loader2 size={13} className="animate-spin" /> : <FileUp size={13} />}
            Import .tar.gz
          </button>
        </div>
      </div>

      <p className="text-xs text-[var(--muted-foreground)]">
        Packages <code className="font-mono">.sld/config.yaml</code>, a sanitized <code className="font-mono">.env.example</code>{" "}
        (never live secrets), project API Lab requests (signing secrets stripped), schedules, and the latest DB checkpoint into a
        single portable <code className="font-mono">.tar.gz</code> archive.
      </p>

      {preview && selectedFile && (
        <div className="rounded-lg border border-cyan-500/30 bg-cyan-500/5 p-3 space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <span className="font-semibold text-[var(--foreground)]">{selectedFile.name}</span>{" "}
              <span className="text-[var(--muted-foreground)]">({formatBytes(selectedFile.size)})</span>
              {preview.manifest?.project_name && (
                <span className="ml-2 text-[var(--muted-foreground)]">
                  from <strong className="text-[var(--foreground)]">{preview.manifest.project_name}</strong>
                </span>
              )}
            </div>
            <button
              type="button"
              onClick={() => {
                setPreview(null);
                setSelectedFile(null);
                if (fileRef.current) fileRef.current.value = "";
              }}
              className="text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            >
              Cancel
            </button>
          </div>

          <div className="grid gap-1.5 sm:grid-cols-2">
            {preview.config_present && (
              <label className="flex items-center gap-2 text-[var(--foreground)] cursor-pointer">
                <input type="checkbox" checked={restoreConfig} onChange={(e) => setRestoreConfig(e.target.checked)} />
                <span>
                  Overwrite <code className="font-mono">.sld/config.yaml</code> (opt-in)
                </span>
              </label>
            )}
            {preview.env_example_present && (
              <label className="flex items-center gap-2 text-[var(--foreground)] cursor-pointer">
                <input type="checkbox" checked={restoreEnvExample} onChange={(e) => setRestoreEnvExample(e.target.checked)} />
                <span>
                  Write <code className="font-mono">.env.example</code> (live .env untouched)
                </span>
              </label>
            )}
            {preview.saved_request_count > 0 && (
              <label className="flex items-center gap-2 text-[var(--foreground)] cursor-pointer">
                <input type="checkbox" checked={restoreRequests} onChange={(e) => setRestoreRequests(e.target.checked)} />
                <span>Import {preview.saved_request_count} API Lab request(s)</span>
              </label>
            )}
            {preview.schedule_count > 0 && (
              <label className="flex items-center gap-2 text-[var(--foreground)] cursor-pointer">
                <input type="checkbox" checked={restoreSchedules} onChange={(e) => setRestoreSchedules(e.target.checked)} />
                <span>Import {preview.schedule_count} schedule(s) (paused)</span>
              </label>
            )}
            {preview.db_checkpoint && (
              <label className="flex items-center gap-2 text-[var(--foreground)] cursor-pointer sm:col-span-2">
                <input type="checkbox" checked={restoreDb} onChange={(e) => setRestoreDb(e.target.checked)} />
                <span>
                  Save DB checkpoint ({preview.db_checkpoint.database} · {preview.db_checkpoint.engine}) to Database tab
                </span>
              </label>
            )}
          </div>

          <div className="flex justify-end">
            <button
              type="button"
              disabled={importing}
              onClick={applyImport}
              className="inline-flex items-center gap-1.5 rounded-lg bg-cyan-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-cyan-500 disabled:opacity-50"
            >
              {importing ? <Loader2 size={13} className="animate-spin" /> : <FileUp size={13} />}
              Apply Selected Items
            </button>
          </div>
        </div>
      )}

      {lastSummary && lastSummary.length > 0 && (
        <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-2.5 text-xs text-emerald-200 space-y-1">
          {lastSummary.map((line, i) => (
            <div key={i} className="flex items-center gap-1.5">
              <CheckCircle2 size={13} className="flex-shrink-0 text-emerald-400" />
              <span>{line}</span>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

