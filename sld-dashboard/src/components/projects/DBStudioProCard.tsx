import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Bookmark,
  CheckCircle2,
  Database,
  Download,
  FileCode2,
  GitCompare,
  Lock,
  Play,
  Plus,
  ShieldAlert,
  Trash2,
  Unlock,
} from "lucide-react";
import {
  v2,
  type ProjectView,
  type SavedSQLQuery,
  type SchemaDiffResult,
  type StagedEditOp,
} from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

type SubTab = "edits" | "diff" | "sqlite" | "queries";

function exportRows(
  rows: Record<string, unknown>[],
  columns: string[],
  table: string,
  format: "csv" | "json" | "sql" | "seeder",
): string {
  if (format === "json") {
    return JSON.stringify(rows, null, 2);
  }
  if (format === "csv") {
    const esc = (v: unknown) => {
      const s = v === null || v === undefined ? "" : String(v);
      return /[",\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
    };
    return [columns.map(esc).join(","), ...rows.map((r) => columns.map((c) => esc(r[c])).join(","))].join("\n");
  }
  if (format === "sql") {
    const t = table || "table_name";
    const cols = columns.map((c) => `\`${c}\``).join(", ");
    const lit = (v: unknown) => {
      if (v === null || v === undefined) return "NULL";
      if (typeof v === "number" || typeof v === "boolean") return String(v);
      return `'${String(v).replace(/'/g, "''")}'`;
    };
    return rows
      .map((r) => `INSERT INTO \`${t}\` (${cols}) VALUES (${columns.map((c) => lit(r[c])).join(", ")});`)
      .join("\n");
  }
  // Laravel Seeder format
  const t = table || "table_name";
  const phpVal = (v: unknown) => {
    if (v === null || v === undefined) return "null";
    if (typeof v === "number" || typeof v === "boolean") return String(v);
    return `'${String(v).replace(/\\/g, "\\\\").replace(/'/g, "\\'")}'`;
  };
  const body = rows
    .map(
      (r) =>
        `    [\n${columns.map((c) => `        '${c}' => ${phpVal(r[c])},`).join("\n")}\n    ],`,
    )
    .join("\n");
  return `<?php\n\nuse Illuminate\\Support\\Facades\\DB;\n\nDB::table('${t}')->insert([\n${body}\n]);\n`;
}

function downloadText(filename: string, content: string, mime = "text/plain") {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function DBStudioProCard({ project }: { project: ProjectView }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [subTab, setSubTab] = useState<SubTab>("edits");
  const [readOnly, setReadOnly] = useState(false);

  const { data: dbOverview } = useQuery({
    queryKey: ["v2", "project", project.id, "db"],
    queryFn: () => v2.db(project.id),
  });

  const servers = dbOverview?.servers ?? [];
  const defaultServer = servers[0];
  const [selectedContainer, setSelectedContainer] = useState("");
  const activeServer =
    servers.find((s) => s.container === selectedContainer) ?? defaultServer;
  const databases = useMemo(() => activeServer?.databases ?? [], [activeServer]);

  // --- Staged Inline Edit Diff & Commit ---
  const [editDB, setEditDB] = useState("");
  const [stagedOps, setStagedOps] = useState<StagedEditOp[]>([]);
  const [opKind, setOpKind] = useState<"update" | "insert" | "delete">("update");
  const [opTable, setOpTable] = useState("users");
  const [opPkCol, setOpPkCol] = useState("id");
  const [opPkVal, setOpPkVal] = useState("1");
  const [opCol, setOpCol] = useState("name");
  const [opVal, setOpVal] = useState("");
  const [txPreview, setTxPreview] = useState<string>("");
  const [committing, setCommitting] = useState(false);

  const parseScalar = (s: string): unknown => {
    const t = s.trim();
    if (t.toLowerCase() === "null") return null;
    if (t === "true") return true;
    if (t === "false") return false;
    if (/^-?\d+(\.\d+)?$/.test(t)) return Number(t);
    return s;
  };

  const stageOp = () => {
    if (!opTable.trim()) return;
    if (opKind === "update") {
      if (!opPkCol.trim() || !opCol.trim()) return;
      setStagedOps((prev) => [
        ...prev,
        {
          op: "update",
          table: opTable.trim(),
          set: { [opCol.trim()]: parseScalar(opVal) },
          where: { [opPkCol.trim()]: parseScalar(opPkVal) },
        },
      ]);
    } else if (opKind === "insert") {
      if (!opCol.trim()) return;
      setStagedOps((prev) => [
        ...prev,
        {
          op: "insert",
          table: opTable.trim(),
          values: { [opCol.trim()]: parseScalar(opVal) },
        },
      ]);
    } else {
      if (!opPkCol.trim()) return;
      setStagedOps((prev) => [
        ...prev,
        {
          op: "delete",
          table: opTable.trim(),
          where: { [opPkCol.trim()]: parseScalar(opPkVal) },
        },
      ]);
    }
    setTxPreview("");
  };

  const runCommit = async (preview: boolean) => {
    if (stagedOps.length === 0) return;
    setCommitting(true);
    try {
      const res = await v2.dbCommitEdits(project.id, {
        container: activeServer?.container,
        database: editDB || activeServer?.main || databases[0]?.name,
        engine: activeServer?.engine || "mysql",
        preview,
        read_only: readOnly,
        operations: stagedOps,
      });
      setTxPreview(res.transaction_sql);
      if (!preview) {
        success("Transaction committed", `${res.operation_count} statement(s) applied atomically.`);
        setStagedOps([]);
      }
    } catch (e) {
      toastError(preview ? "Preview failed" : "Commit rolled back", (e as Error).message);
    } finally {
      setCommitting(false);
    }
  };

  // --- Schema Diff ---
  const [sourceDB, setSourceDB] = useState("");
  const [targetDB, setTargetDB] = useState("");
  const [diffResult, setDiffResult] = useState<SchemaDiffResult | null>(null);
  const [diffing, setDiffing] = useState(false);

  const runSchemaDiff = async () => {
    const src = sourceDB || databases[0]?.name || "";
    const dst = targetDB || databases[1]?.name || databases[0]?.name || "";
    if (!src || !dst) return;
    setDiffing(true);
    try {
      const res = await v2.dbSchemaDiff(project.id, {
        container: activeServer?.container,
        source_db: src,
        target_db: dst,
      });
      setDiffResult(res);
    } catch (e) {
      toastError("Schema diff failed", (e as Error).message);
    } finally {
      setDiffing(false);
    }
  };

  // --- SQLite File Browser ---
  const { data: sqliteData, refetch: refetchSqlite } = useQuery({
    queryKey: ["v2", "project", project.id, "sqlite"],
    queryFn: () => v2.dbSqliteFiles(project.id),
    enabled: subTab === "sqlite",
  });
  const [selectedSqlite, setSelectedSqlite] = useState("");
  const [activeSqliteTable, setActiveSqliteTable] = useState("table_name");
  const [sqliteSQL, setSqliteSQL] = useState("SELECT name, type FROM sqlite_master WHERE type='table' ORDER BY name;");
  const [sqliteResult, setSqliteResult] = useState<{
    columns: string[];
    rows: Record<string, unknown>[];
    row_count: number;
    duration_ms: number;
  } | null>(null);
  const [runningSqlite, setRunningSqlite] = useState(false);

  const activeSqlitePath = selectedSqlite || sqliteData?.files?.[0]?.path || "";

  const runSqlite = async () => {
    if (!activeSqlitePath || !sqliteSQL.trim()) return;
    setRunningSqlite(true);
    try {
      const res = await v2.dbSqliteQuery(project.id, {
        path: activeSqlitePath,
        sql: sqliteSQL,
        read_only: readOnly,
      });
      setSqliteResult(res);
    } catch (e) {
      toastError("SQLite query failed", (e as Error).message);
    } finally {
      setRunningSqlite(false);
    }
  };

  // --- Saved Query Library ---
  const { data: savedData } = useQuery({
    queryKey: ["v2", "db", "saved-queries", project.id],
    queryFn: () => v2.savedSQLQueries(project.id),
    enabled: subTab === "queries",
  });
  const [qName, setQName] = useState("");
  const [qSQL, setQSQL] = useState("");
  const [qDesc, setQDesc] = useState("");
  const [savingQ, setSavingQ] = useState(false);

  const saveQuery = async () => {
    if (!qName.trim() || !qSQL.trim()) return;
    setSavingQ(true);
    try {
      await v2.saveSQLQuery({
        name: qName.trim(),
        project: project.id,
        database: editDB || activeServer?.main || "",
        engine: activeServer?.engine || "sqlite",
        sql: qSQL.trim(),
        description: qDesc.trim() || undefined,
      });
      setQName("");
      setQSQL("");
      setQDesc("");
      success("Query saved to library");
      queryClient.invalidateQueries({ queryKey: ["v2", "db", "saved-queries", project.id] });
    } catch (e) {
      toastError("Could not save query", (e as Error).message);
    } finally {
      setSavingQ(false);
    }
  };

  const deleteSavedQuery = async (q: SavedSQLQuery) => {
    try {
      await v2.deleteSavedSQLQuery(q.id);
      success("Query removed");
      queryClient.invalidateQueries({ queryKey: ["v2", "db", "saved-queries", project.id] });
    } catch (e) {
      toastError("Could not delete query", (e as Error).message);
    }
  };

  return (
    <div className="mt-5 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold text-[var(--foreground)] flex items-center gap-2">
            <Database size={15} className="text-blue-400" />
            Database Studio Pro
            <span className="text-[10px] font-medium px-1.5 py-0.5 rounded bg-blue-500/15 text-blue-300">
              TablePlus-Style
            </span>
          </h3>
          <p className="text-xs text-[var(--muted-foreground)]">
            Staged transactional inline edits, two-DB schema diff, native SQLite browser, and saved query library.
          </p>
        </div>

        <div className="flex items-center gap-2">
          {servers.length > 1 && (
            <select
              value={activeServer?.container || ""}
              onChange={(e) => setSelectedContainer(e.target.value)}
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs"
            >
              {servers.map((s) => (
                <option key={s.container} value={s.container}>
                  {s.container} ({s.engine})
                </option>
              ))}
            </select>
          )}
          <button
            type="button"
            onClick={() => setReadOnly((v) => !v)}
            className={cn(
              "flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border transition-colors",
              readOnly
                ? "bg-amber-500/15 text-amber-300 border-amber-500/40"
                : "bg-[var(--background)] text-[var(--muted-foreground)] border-[var(--border)] hover:text-[var(--foreground)]",
            )}
            title="Block mutating SQL commits and SQLite write queries"
          >
            {readOnly ? <Lock size={12} /> : <Unlock size={12} />}
            {readOnly ? "Read-Only Safe Mode" : "Read/Write"}
          </button>
        </div>
      </div>

      <div className="flex flex-wrap gap-1 border-b border-[var(--border)] pb-2">
        {(
          [
            ["edits", "Staged Diff & Commit", FileCode2],
            ["diff", "Schema Diff", GitCompare],
            ["sqlite", "SQLite Browser", Database],
            ["queries", "Saved Queries", Bookmark],
          ] as const
        ).map(([key, label, Icon]) => (
          <button
            key={key}
            type="button"
            onClick={() => setSubTab(key)}
            className={cn(
              "flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium transition-colors",
              subTab === key
                ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                : "text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
            )}
          >
            <Icon size={13} /> {label}
          </button>
        ))}
      </div>

      {subTab === "edits" && (
        <div className="space-y-3">
          <div className="grid grid-cols-1 md:grid-cols-6 gap-2">
            <select
              value={editDB || activeServer?.main || databases[0]?.name || ""}
              onChange={(e) => setEditDB(e.target.value)}
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs"
            >
              {databases.length === 0 ? (
                <option value="">(Preview only — no live DB)</option>
              ) : (
                databases.map((d) => (
                  <option key={d.name} value={d.name}>
                    {d.name}
                  </option>
                ))
              )}
            </select>
            <select
              value={opKind}
              onChange={(e) => setOpKind(e.target.value as "update" | "insert" | "delete")}
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs"
            >
              <option value="update">UPDATE row</option>
              <option value="insert">INSERT row</option>
              <option value="delete">DELETE row</option>
            </select>
            <input
              value={opTable}
              onChange={(e) => setOpTable(e.target.value)}
              placeholder="table (e.g. users)"
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
            />
            {opKind !== "insert" && (
              <div className="flex gap-1">
                <input
                  value={opPkCol}
                  onChange={(e) => setOpPkCol(e.target.value)}
                  placeholder="PK col"
                  className="w-1/2 h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
                />
                <input
                  value={opPkVal}
                  onChange={(e) => setOpPkVal(e.target.value)}
                  placeholder="PK val"
                  className="w-1/2 h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
                />
              </div>
            )}
            {opKind !== "delete" && (
              <div className="flex gap-1">
                <input
                  value={opCol}
                  onChange={(e) => setOpCol(e.target.value)}
                  placeholder="Column"
                  className="w-1/2 h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
                />
                <input
                  value={opVal}
                  onChange={(e) => setOpVal(e.target.value)}
                  placeholder="Value"
                  className="w-1/2 h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
                />
              </div>
            )}
            <Button size="sm" variant="secondary" onClick={stageOp}>
              <Plus size={13} /> Stage edit
            </Button>
          </div>

          {stagedOps.length > 0 && (
            <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] divide-y divide-[var(--border)]">
              {stagedOps.map((op, idx) => (
                <div key={idx} className="px-3 py-2 flex items-center justify-between gap-2 text-xs font-mono">
                  <span className="truncate">
                    <span
                      className={cn(
                        "uppercase font-semibold mr-2",
                        op.op === "delete" ? "text-red-400" : op.op === "insert" ? "text-emerald-400" : "text-amber-300",
                      )}
                    >
                      {op.op}
                    </span>
                    {op.table}{" "}
                    {op.set && `SET ${JSON.stringify(op.set)} `}
                    {op.values && `VALUES ${JSON.stringify(op.values)} `}
                    {op.where && `WHERE ${JSON.stringify(op.where)}`}
                  </span>
                  <button
                    type="button"
                    onClick={() => setStagedOps((prev) => prev.filter((_, i) => i !== idx))}
                    className="text-[var(--muted-foreground)] hover:text-red-400"
                  >
                    <Trash2 size={12} />
                  </button>
                </div>
              ))}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="secondary" disabled={stagedOps.length === 0 || committing} onClick={() => runCommit(true)}>
              Preview SQL Diff
            </Button>
            <Button
              size="sm"
              disabled={stagedOps.length === 0 || committing || readOnly || !activeServer}
              loading={committing}
              onClick={() => runCommit(false)}
            >
              <Play size={12} /> Commit Transaction ({stagedOps.length})
            </Button>
            {readOnly && (
              <span className="text-xs text-amber-300 flex items-center gap-1">
                <ShieldAlert size={13} /> Safe Mode prevents committing writes
              </span>
            )}
          </div>

          {txPreview && (
            <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono overflow-x-auto text-emerald-300">
              {txPreview}
            </pre>
          )}
        </div>
      )}

      {subTab === "diff" && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <select
              value={sourceDB || databases[0]?.name || ""}
              onChange={(e) => setSourceDB(e.target.value)}
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs"
            >
              {databases.map((d) => (
                <option key={d.name} value={d.name}>
                  Source: {d.name}
                </option>
              ))}
            </select>
            <span className="text-xs text-[var(--muted-foreground)]">→</span>
            <select
              value={targetDB || databases[1]?.name || databases[0]?.name || ""}
              onChange={(e) => setTargetDB(e.target.value)}
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs"
            >
              {databases.map((d) => (
                <option key={d.name} value={d.name}>
                  Target: {d.name}
                </option>
              ))}
            </select>
            <Button size="sm" disabled={databases.length < 1 || diffing} loading={diffing} onClick={runSchemaDiff}>
              <GitCompare size={13} /> Compare Schemas
            </Button>
          </div>
          {databases.length < 2 && (
            <p className="text-xs text-[var(--muted-foreground)]">
              Create a database branch above to compare schema changes between your branch and main database.
            </p>
          )}
          {diffResult && (
            <div className="space-y-2">
              {diffResult.in_sync ? (
                <div className="flex items-center gap-2 text-xs text-emerald-400 bg-emerald-500/10 border border-emerald-500/30 rounded-lg p-3">
                  <CheckCircle2 size={14} /> Schemas are completely in sync!
                </div>
              ) : (
                <>
                  <div className="flex flex-wrap gap-2 text-xs">
                    <span className="px-2 py-0.5 rounded bg-emerald-500/15 text-emerald-300">
                      +{diffResult.added_tables.length} tables
                    </span>
                    <span className="px-2 py-0.5 rounded bg-red-500/15 text-red-300">
                      -{diffResult.removed_tables.length} tables
                    </span>
                    <span className="px-2 py-0.5 rounded bg-amber-500/15 text-amber-300">
                      {diffResult.column_diffs.length} column diffs
                    </span>
                  </div>
                  <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs font-mono overflow-x-auto max-h-72 text-[var(--foreground)]">
                    {diffResult.migration_sql}
                  </pre>
                </>
              )}
            </div>
          )}
        </div>
      )}

      {subTab === "sqlite" && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <select
                value={activeSqlitePath}
                onChange={(e) => setSelectedSqlite(e.target.value)}
                className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
              >
                {(sqliteData?.files ?? []).length === 0 ? (
                  <option value="">No .sqlite / .db files detected</option>
                ) : (
                  (sqliteData?.files ?? []).map((f) => (
                    <option key={f.path} value={f.path}>
                      {f.path} ({f.tables.length} tables)
                    </option>
                  ))
                )}
              </select>
              <Button size="sm" variant="ghost" onClick={() => refetchSqlite()}>
                Refresh
              </Button>
            </div>
            {sqliteResult && sqliteResult.rows.length > 0 && (
              <div className="flex items-center gap-1">
                {(["csv", "json", "sql", "seeder"] as const).map((fmt) => (
                  <button
                    key={fmt}
                    type="button"
                    onClick={() =>
                      downloadText(
                        `${activeSqliteTable || "sqlite-export"}.${fmt === "seeder" ? "php" : fmt}`,
                        exportRows(sqliteResult.rows, sqliteResult.columns, activeSqliteTable || "table_name", fmt),
                      )
                    }
                    className="flex items-center gap-1 px-2 py-1 rounded border border-[var(--border)] text-[11px] hover:bg-[var(--card-hover)]"
                  >
                    <Download size={10} /> {fmt.toUpperCase()}
                  </button>
                ))}
              </div>
            )}
          </div>

          {sqliteData?.files?.find((f) => f.path === activeSqlitePath)?.tables?.length ? (
            <div className="flex flex-wrap gap-1">
              {sqliteData.files
                .find((f) => f.path === activeSqlitePath)!
                .tables.map((t) => (
                  <button
                    key={t}
                    type="button"
                    onClick={() => {
                      setActiveSqliteTable(t);
                      setSqliteSQL(`SELECT * FROM "${t}" LIMIT 50;`);
                    }}
                    className="px-2 py-0.5 rounded bg-[var(--muted)] text-[11px] font-mono hover:text-blue-400"
                  >
                    {t}
                  </button>
                ))}
            </div>
          ) : null}

          <textarea
            value={sqliteSQL}
            onChange={(e) => setSqliteSQL(e.target.value)}
            rows={3}
            className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 text-xs font-mono"
          />
          <Button size="sm" disabled={!activeSqlitePath || runningSqlite} loading={runningSqlite} onClick={runSqlite}>
            <Play size={12} /> Run SQLite Query
          </Button>

          {sqliteResult && (
            <div className="space-y-1.5">
              <p className="text-[11px] text-[var(--muted-foreground)]">
                {sqliteResult.row_count} row(s) in {sqliteResult.duration_ms} ms
              </p>
              {sqliteResult.rows.length > 0 && (
                <div className="overflow-auto max-h-64 rounded-lg border border-[var(--border)]">
                  <table className="w-full text-xs font-mono">
                    <thead className="bg-[var(--muted)]/50 text-left">
                      <tr>
                        {sqliteResult.columns.map((c) => (
                          <th key={c} className="px-2.5 py-1.5 border-b border-[var(--border)]">
                            {c}
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {sqliteResult.rows.map((r, i) => (
                        <tr key={i} className="border-b border-[var(--border)]/50">
                          {sqliteResult.columns.map((c) => (
                            <td key={c} className="px-2.5 py-1 whitespace-nowrap max-w-xs truncate">
                              {r[c] === null || r[c] === undefined ? (
                                <span className="italic text-[var(--muted-foreground)]">NULL</span>
                              ) : (
                                String(r[c])
                              )}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {subTab === "queries" && (
        <div className="space-y-3">
          <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
            <input
              value={qName}
              onChange={(e) => setQName(e.target.value)}
              placeholder="Query name (e.g. Top 20 Active Users)"
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs"
            />
            <input
              value={qDesc}
              onChange={(e) => setQDesc(e.target.value)}
              placeholder="Optional description"
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs"
            />
          </div>
          <textarea
            value={qSQL}
            onChange={(e) => setQSQL(e.target.value)}
            rows={3}
            placeholder="SELECT * FROM users ORDER BY created_at DESC LIMIT 20;"
            className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 text-xs font-mono"
          />
          <Button size="sm" disabled={!qName.trim() || !qSQL.trim() || savingQ} loading={savingQ} onClick={saveQuery}>
            <Bookmark size={12} /> Save Query
          </Button>

          <div className="space-y-2">
            {(savedData?.queries ?? []).length === 0 ? (
              <p className="text-xs text-[var(--muted-foreground)]">No saved queries yet.</p>
            ) : (
              (savedData?.queries ?? []).map((q) => (
                <div
                  key={q.id}
                  className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 flex items-start justify-between gap-2"
                >
                  <div className="min-w-0 space-y-1">
                    <p className="text-xs font-semibold text-[var(--foreground)]">{q.name}</p>
                    {q.description && <p className="text-[11px] text-[var(--muted-foreground)]">{q.description}</p>}
                    <pre className="text-[11px] font-mono text-sky-300 whitespace-pre-wrap">{q.sql}</pre>
                  </div>
                  <div className="flex items-center gap-1 shrink-0">
                    <button
                      type="button"
                      onClick={() => {
                        navigator.clipboard.writeText(q.sql).catch(() => undefined);
                        success("SQL copied");
                      }}
                      className="text-xs text-blue-400 hover:underline px-1.5"
                    >
                      Copy
                    </button>
                    <button
                      type="button"
                      onClick={() => deleteSavedQuery(q)}
                      className="text-[var(--muted-foreground)] hover:text-red-400 p-1"
                    >
                      <Trash2 size={12} />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
}

