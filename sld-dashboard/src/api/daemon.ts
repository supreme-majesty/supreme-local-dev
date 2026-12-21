/**
 * SLD Daemon API Client
 * Communicates with the Go daemon running on port 2025
 */

const API_BASE = "/api";

// Types matching Go daemon state
export interface SLDState {
  tld: string;
  paths: string[];
  links: Record<string, string>;
  services: Record<string, string>;
  certificates: string[];
  php_version: string;
  secure: boolean;
  port: string;
}

/** Database of a ghost clone: its own, seeded; a copy of the original's; or unchanged. */
export type GhostDatabase = "fresh" | "copy" | "none";

export interface ActionResponse {
  success: boolean;
  message?: string;
  error?: string;
  job_id?: string;
}

export interface ServiceStatus {
  name: string;
  running: boolean;
  version?: string;
}

export interface Project {
  name: string;
  path: string;
  domain: string;
  phpVersion?: string;
  secure: boolean;
  type: "parked" | "linked" | "docker";
  creating?: boolean; // true if project is still being created in background
  tags?: string[];
  category?: string;
  url?: string; // full URL including the router port
  id?: string; // V2 project id
  status?: string;
}

export interface DatabaseSource {
  id: string;
  name: string;
  container_name?: string;
  driver: "mysql" | "postgres";
  host: string;
  port: string;
  user?: string;
  password?: string;
  database?: string;
  status?: string;
  image?: string;
  is_active: boolean;
  type: "default" | "docker";
}

export interface HealthCheck {
  name: string;
  status: "pass" | "fail" | "warn";
  message: string;
  fixable?: boolean;
  fix_action?: string;
}

// Supreme Healer Types
export interface HealerIssue {
  id: string;
  title: string;
  description: string;
  severity: "info" | "warning" | "critical";
  source: string;
  detected_at: string;
  fix_action: string;
  can_auto_fix: boolean;
}

export interface Plugin {
  id: string;
  name: string;
  description: string;
  version: string;
  installed: boolean;
  removable?: boolean;
  status: "running" | "stopped" | "installing" | "not_installed";
  host?: string; // container name projects connect to (sld-plugin-<id>)
  ui_url?: string; // routed web UI, e.g. http://minio.sld.test
  ui_label?: string; // what the UI is ("Console", "Management UI", ...)
  env?: string; // ready-to-paste .env snippet
}

export interface DatabaseInfo {
  name: string;
  tables: number;
}

export interface CatalogDatabase {
  name: string;
  tables: number;
  source_id: string;
  source_name: string;
  source_type: "default" | "docker";
  container_name?: string;
  driver: "mysql" | "postgres";
  host: string;
  port: string;
  status: string;
  is_active: boolean;
}

export interface TableInfo {
  name: string;
  row_count: number;
  engine: string;
  collation: string;
  size: number;
  overhead: number;
}

export interface ColumnInfo {
  name: string;
  type: string;
  nullable: boolean;
  key: string;
  default: string;
  extra?: string;
  foreign_key?: {
    table: string;
    column: string;
  };
}

export interface TableData {
  columns: ColumnInfo[];
  rows: Record<string, unknown>[];
  total: number;
  page: number;
  per_page: number;
  total_pages: number;
  query_time?: number; // Query execution time in seconds (when profiling enabled)
}

export interface ImportAnalysis {
  columns: string[];
  preview: Record<string, unknown>[];
  format: string;
}

export interface ImportResponse {
  analysis: ImportAnalysis;
  temp_path: string;
}

export interface IndexInfo {
  name: string;
  columns: string[];
  unique: boolean;
  primary: boolean;
  type: string;
}

export interface Snapshot {
  id: string;
  database: string;
  table?: string;
  filename: string;
  size: number;
  created_at: string;
}

export interface StatementResult {
  statement_index?: number;
  statement?: string;
  columns: string[] | null;
  rows: Record<string, unknown>[] | null;
  row_count?: number;
  affected_rows?: number;
  execution_time_ms?: number;
}

export interface QueryResult {
  columns: string[] | null;
  rows: unknown[] | null;
  rowCount?: number;
  row_count?: number;
  affected_rows?: number;
  execution_time_ms?: number;
  total_statements?: number;
  results?: StatementResult[];
  message?: string;
  error?: string;
}

export interface Editor {
  id: string;
  name: string;
  bin?: string;
  icon?: string;
  enabled?: boolean;
  detected?: boolean;
}

export interface FileInfo {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mod_time: string;
}

export interface ProjectTemplate {
  id: string;
  name: string;
  description: string;
  icon: string;
}

export interface ProjectOptions {
  type: string;
  name: string;
  directory?: string;
  repository?: string;
  start_after?: boolean;
}

export interface Tunnel {
  site_name: string;
  public_url: string;
  started_at: string;
}

// Env Manager types
export interface EnvFile {
  path: string;
  name: string;
  variables: Record<string, string>;
  mod_time: string;
}

export interface EnvBackup {
  filename: string;
  path: string;
  created_at: string;
  size: number;
}

// API Client
class DaemonApi {
  private async request<T>(
    endpoint: string,
    options?: RequestInit,
  ): Promise<T> {
    const url = `${API_BASE}${endpoint}${
      endpoint.includes("?") ? "&" : "?"
    }t=${Date.now()}`;
    let response;
    try {
      response = await fetch(url, {
        headers: {
          "Content-Type": "application/json",
        },
        ...options,
      });
    } catch (error) {
      console.error("Daemon API Request Error:", error);
      throw new Error(
        "Unable to connect to SLD Daemon. Please ensure the service is running via 'sld service start' or './sld daemon'.",
      );
    }

    if (!response.ok) {
      let errorMessage: string;
      const contentType = response.headers.get("content-type");
      if (contentType && contentType.includes("application/json")) {
        const json = await response.json().catch(() => ({}));
        errorMessage = json.error || json.message || "Unknown error";
      } else {
        errorMessage = await response.text();
      }
      throw new Error(errorMessage || `Request failed: ${response.statusText}`);
    }

    return response.json();
  }

  // Database Management
  async getDatabaseStatus(): Promise<{
    connected: boolean;
    host: string;
    port: string;
    user: string;
    driver: "mysql" | "postgres";
    active_target?: string;
    error?: string;
  }> {
    return this.request("/db/status");
  }

  async setDatabaseDriver(driver: "mysql" | "postgres"): Promise<{
    driver: "mysql" | "postgres";
  }> {
    return this.request("/db/driver", {
      method: "POST",
      body: JSON.stringify({ driver }),
    });
  }

  async getDatabaseSources(): Promise<DatabaseSource[]> {
    const res = await this.request<DatabaseSource[]>("/db/sources");
    return res || [];
  }

  async setDatabaseTarget(source: {
    id: string;
    driver: string;
    host: string;
    port: string;
    user?: string;
    password?: string;
  }): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/target", {
      method: "POST",
      body: JSON.stringify(source),
    });
  }

  async getDatabases(): Promise<DatabaseInfo[]> {
    const res = await this.request<DatabaseInfo[]>("/db/databases");
    return res || [];
  }

  async getDatabaseCatalog(): Promise<CatalogDatabase[]> {
    const res = await this.request<CatalogDatabase[]>("/db/catalog");
    return res || [];
  }

  async createDatabase(name: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/create", {
      method: "POST",
      body: JSON.stringify({ name }),
    });
  }

  async deleteDatabase(name: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/delete", {
      method: "DELETE",
      body: JSON.stringify({ name }),
    });
  }

  async renameDatabase(
    oldName: string,
    newName: string,
  ): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/rename", {
      method: "POST",
      body: JSON.stringify({ old_name: oldName, new_name: newName }),
    });
  }

  async getTables(database: string, sourceId?: string): Promise<TableInfo[]> {
    const params = new URLSearchParams({ db: database });
    if (sourceId) params.set("source", sourceId);
    const res = await this.request<TableInfo[]>(
      `/db/tables?${params.toString()}`,
    );
    return res || [];
  }

  async getTableData(
    database: string,
    table: string,
    page: number = 1,
    options: {
      perPage?: number;
      sortCol?: string;
      sortOrder?: "ASC" | "DESC";
      profile?: boolean;
    } = {},
  ): Promise<TableData> {
    const params = new URLSearchParams({
      db: database,
      table: table,
      limit: String(options.perPage || 50),
      offset: String((page - 1) * (options.perPage || 50)),
    });
    if (options.sortCol) params.set("sort", options.sortCol);
    if (options.sortOrder) params.set("order", options.sortOrder);
    if (options.profile) params.set("profile", "true");

    return this.request<TableData>(`/db/table?${params.toString()}`);
  }

  async getTableSchema(database: string, table: string): Promise<ColumnInfo[]> {
    const res = await this.request<ColumnInfo[]>(
      `/db/schema?db=${encodeURIComponent(database)}&table=${encodeURIComponent(table)}`,
    );
    return res || [];
  }

  async getTableIndexes(database: string, table: string): Promise<IndexInfo[]> {
    const res = await this.request<IndexInfo[]>(
      `/db/indexes?db=${encodeURIComponent(database)}&table=${encodeURIComponent(table)}`,
    );
    return res || [];
  }

  async getForeignValues(
    database: string,
    table: string,
    column: string,
  ): Promise<{ value: string; label: string }[]> {
    const params = new URLSearchParams({ database, table, column });
    return this.request<{ value: string; label: string }[]>(
      `/db/foreign-values?${params.toString()}`,
    );
  }
  // Actually, wait, let's optimize. The backend `ExecuteQuery` can run `DESCRIBE`.
  // But let's keep it simple. Using `getTableData` is fine for now.

  async getSnapshots(): Promise<Snapshot[]> {
    return this.request<Snapshot[]>("/db/snapshots");
  }

  async createSnapshot(database: string, table?: string): Promise<Snapshot> {
    return this.request<Snapshot>("/db/snapshots", {
      method: "POST",
      body: JSON.stringify({ database, table }),
    });
  }

  async restoreSnapshot(filename: string): Promise<void> {
    return this.request("/db/snapshots/restore", {
      method: "POST",
      body: JSON.stringify({ path: filename }),
    });
  }

  async deleteSnapshot(filename: string): Promise<void> {
    return this.request("/db/snapshots", {
      method: "DELETE",
      body: JSON.stringify({ id: filename }),
    });
  }

  // Time-Travel: Rewind database to a snapshot (creates auto-backup first)
  async rewindDatabase(
    filename: string,
  ): Promise<{ success: boolean; message: string; backup: Snapshot }> {
    return this.request("/db/rewind", {
      method: "POST",
      body: JSON.stringify({ filename }),
    });
  }

  async executeQuery(database: string, query: string): Promise<QueryResult> {
    return this.request<QueryResult>("/db/query", {
      method: "POST",
      body: JSON.stringify({ database, query }),
    });
  }

  async importDatabase(
    file: File,
    database: string,
    restore: boolean = true,
  ): Promise<ActionResponse> {
    const formData = new FormData();
    formData.append("file", file);
    formData.append("database", database);

    const res = await fetch(`${API_BASE}/db/import?restore=${restore}`, {
      method: "POST",
      body: formData,
    });

    if (!res.ok) {
      let message = `Import failed (${res.status})`;
      const contentType = res.headers.get("content-type") || "";
      if (contentType.includes("application/json")) {
        const err = await res.json().catch(() => ({}));
        message = err.error || err.message || message;
      } else {
        const text = await res.text().catch(() => "");
        if (text.trim()) message = text.trim();
      }
      throw new Error(message);
    }

    return res.json();
  }

  // State
  async getState(): Promise<SLDState> {
    return this.request<SLDState>("/state");
  }

  // Project Management
  async park(path: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/park", {
      method: "POST",
      body: JSON.stringify({ path }),
    });
  }

  async forget(path: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/forget", {
      method: "POST",
      body: JSON.stringify({ path }),
    });
  }

  async link(name: string, path: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/link", {
      method: "POST",
      body: JSON.stringify({ name, path }),
    });
  }

  async unlink(name: string): Promise<void> {
    return this.request("/unlink", {
      method: "POST",
      body: JSON.stringify({ name }),
    });
  }

  async ignore(path: string): Promise<boolean> {
    const res = await this.request<ActionResponse>("/ignore", {
      method: "POST",
      body: JSON.stringify({ path }),
    });
    return res.success;
  }

  async unignore(path: string): Promise<boolean> {
    const res = await this.request<ActionResponse>("/unignore", {
      method: "POST",
      body: JSON.stringify({ path }),
    });
    return res.success;
  }

  async getPlugins(): Promise<Plugin[]> {
    const res = await this.request<Plugin[]>("/plugins");
    return res || [];
  }

  async installPlugin(id: string): Promise<boolean> {
    const res = await this.request<ActionResponse>("/plugins/install", {
      method: "POST",
      body: JSON.stringify({ id }),
    });
    return res.success;
  }

  async uninstallPlugin(id: string): Promise<boolean> {
    const res = await this.request<ActionResponse>("/plugins/uninstall", {
      method: "POST",
      body: JSON.stringify({ id }),
    });
    return res.success;
  }

  async togglePlugin(id: string, enabled: boolean): Promise<boolean> {
    const res = await this.request<ActionResponse>("/plugins/toggle", {
      method: "POST",
      body: JSON.stringify({ id, enabled }),
    });
    return res.success;
  }

  // PHP Management
  async switchPHP(version: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/php", {
      method: "POST",
      body: JSON.stringify({ version }),
    });
  }

  async getPHPVersions(): Promise<string[]> {
    return this.request<string[]>("/php/versions");
  }

  // SSL/HTTPS
  async secure(): Promise<ActionResponse> {
    return this.request<ActionResponse>("/secure", {
      method: "POST",
    });
  }

  // Projects & System
  async createProject(options: ProjectOptions): Promise<ActionResponse> {
    return this.request<ActionResponse>("/projects/create", {
      method: "POST",
      body: JSON.stringify(options),
    });
  }

  async getTemplates(): Promise<ProjectTemplate[]> {
    return this.request<ProjectTemplate[]>("/projects/templates");
  }

  async getProjectFiles(path: string): Promise<FileInfo[]> {
    return this.request<FileInfo[]>(`/projects/files?path=${encodeURIComponent(path)}`);
  }

  async getProjectFileContent(path: string): Promise<{ content: string }> {
    return this.request<{ content: string }>(`/projects/file/content?path=${encodeURIComponent(path)}`);
  }

  async saveProjectFile(path: string, content: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/projects/file/save", {
      method: "POST",
      body: JSON.stringify({ path, content }),
    });
  }

  // Ghost Mode: Clone a project for experimentation
  async ghostProject(
    sourcePath: string,
    targetName?: string,
    database: GhostDatabase = "fresh",
  ): Promise<ActionResponse & { job_id?: string }> {
    return this.request<ActionResponse & { job_id?: string }>("/projects/ghost", {
      method: "POST",
      body: JSON.stringify({
        source_path: sourcePath,
        target_name: targetName,
        database,
      }),
    });
  }

  async discardGhostProject(path: string, dbName?: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/projects/ghost/discard", {
      method: "POST",
      body: JSON.stringify({ path, db_name: dbName }),
    });
  }

  async getEditors(all = false): Promise<Editor[]> {
    const res = await this.request<Editor[]>(all ? "/system/editors?all=1" : "/system/editors");
    return res || [];
  }

  /** Returns the editor link (vscode://file/..., phpstorm://open?file=...) for a project folder. */
  async openInEditor(path: string, editor: string): Promise<ActionResponse & { url?: string }> {
    return this.request<ActionResponse & { url?: string }>("/system/open-editor", {
      method: "POST",
      body: JSON.stringify({ path, editor }),
    });
  }

  async getDirectories(path?: string): Promise<string[]> {
    const params = new URLSearchParams();
    if (path) params.set("path", path);
    const res = await this.request<string[]>(`/system/directories?${params.toString()}`);
    return res || [];
  }

  // Service Management
  async getServiceStatus(): Promise<ServiceStatus[]> {
    const res = await this.request<ServiceStatus[]>("/services");
    return res || [];
  }

  async controlService(
    service: string,
    action: "start" | "stop" | "restart",
  ): Promise<ActionResponse> {
    return this.request<ActionResponse>("/services/control", {
      method: "POST",
      body: JSON.stringify({ service, action }),
    });
  }

  async restart(): Promise<ActionResponse> {
    return this.request<ActionResponse>("/restart", {
      method: "POST",
    });
  }

  // Doctor/Diagnostics (to be implemented in daemon)
  // Doctor/Diagnostics
  async runDoctor(): Promise<HealthCheck[]> {
    return this.request<HealthCheck[]>("/system/doctor");
  }

  // Helper to transform state into projects list
  async getProjects(): Promise<Project[]> {
    const projects = await this.request<Project[]>("/sites");
    return projects || [];
  }

  async updateSite(
    domain: string,
    tags: string[],
    category: string,
  ): Promise<ActionResponse> {
    return this.request<ActionResponse>("/sites/update", {
      method: "POST",
      body: JSON.stringify({ domain, tags, category }),
    });
  }

  // Sharing / Tunnels
  async shareStart(site: string): Promise<string> {
    const res = await this.request<ActionResponse>("/share/start", {
      method: "POST",
      body: JSON.stringify({ site }),
    });
    return res.message || "";
  }

  async shareStop(site: string): Promise<void> {
    return this.request("/share/stop", {
      method: "POST",
      body: JSON.stringify({ site }),
    });
  }

  async getShareStatus(): Promise<Tunnel[]> {
    return this.request<Tunnel[]>("/share/status");
  }

  // ============ Phase 2 Features ============

  // Env Manager
  async getEnvFiles(projectPath: string): Promise<EnvFile[]> {
    return this.request<EnvFile[]>(
      `/env/files?project=${encodeURIComponent(projectPath)}`,
    );
  }

  async readEnvFile(path: string): Promise<EnvFile> {
    return this.request<EnvFile>(`/env/read?path=${encodeURIComponent(path)}`);
  }

  async writeEnvFile(
    path: string,
    variables: Record<string, string>,
  ): Promise<ActionResponse> {
    return this.request<ActionResponse>("/env/write", {
      method: "PUT",
      body: JSON.stringify({ path, variables }),
    });
  }

  async getEnvBackups(path: string): Promise<EnvBackup[]> {
    return this.request<EnvBackup[]>(
      `/env/backups?path=${encodeURIComponent(path)}`,
    );
  }

  async restoreEnvBackup(
    backupPath: string,
    targetPath: string,
  ): Promise<ActionResponse> {
    return this.request<ActionResponse>("/env/restore", {
      method: "POST",
      body: JSON.stringify({
        backup_path: backupPath,
        target_path: targetPath,
      }),
    });
  }

  // Artisan Runner
  async runArtisanCommand(
    projectPath: string,
    command: string,
  ): Promise<ActionResponse> {
    return this.request<ActionResponse>("/artisan/run", {
      method: "POST",
      body: JSON.stringify({ project_path: projectPath, command }),
    });
  }

  async getArtisanCommands(): Promise<string[]> {
    return this.request<string[]>("/artisan/commands");
  }

  // Database Clone
  async cloneDatabase(source: string, target: string, options: {
    mode?: string;
    create_db?: boolean;
    add_drop?: boolean;
    add_auto_inc?: boolean;
    add_constraints?: boolean;
  } = {}): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/clone", {
      method: "POST",
      body: JSON.stringify({ source, target, ...options }),
    });
  }

  async maintenance(database: string, tables: string[], operation: string): Promise<ActionResponse> {
    return this.request("/db/maintenance", {
      method: "POST",
      body: JSON.stringify({ database, tables, operation }),
    });
  }

  async search(database: string, query: string): Promise<unknown> {
    return this.request(`/db/search?db=${database}&q=${query}`);
  }

  async getCollations(): Promise<{ name: string; charset: string }[]> {
    return this.request<{ name: string; charset: string }[]>("/db/collations");
  }

  async getDatabaseSettings(database: string): Promise<{ collation: string; charset: string }> {
    return this.request<{ collation: string; charset: string }>(`/db/settings?db=${encodeURIComponent(database)}`);
  }

  // Database Relationships
  async getDbRelationships(database: string): Promise<
    {
      from_table: string;
      from_column: string;
      to_table: string;
      to_column: string;
    }[]
  > {
    return this.request(`/db/relationships?db=${encodeURIComponent(database)}`);
  }

  // Plugin Health & Logs
  async getPluginLogs(
    id: string,
    lines: number = 100,
  ): Promise<{ logs: string[] }> {
    return this.request<{ logs: string[] }>(
      `/plugins/logs?id=${id}&lines=${lines}`,
    );
  }

  async getPluginHealth(
    id: string,
  ): Promise<{ healthy: boolean; message: string }> {
    return this.request<{ healthy: boolean; message: string }>(
      `/plugins/health?id=${id}`,
    );
  }

  // ============ Supreme Healer ============
  async getHealerIssues(): Promise<HealerIssue[]> {
    const res = await this.request<HealerIssue[]>("/healer/issues");
    return res || [];
  }

  async resolveHealerIssue(id: string): Promise<ActionResponse> {
    return this.request<ActionResponse>("/healer/resolve", {
      method: "POST",
      body: JSON.stringify({ id }),
    });
  }

  // ============ Database Import ============
  async analyzeImport(file: File, format?: string): Promise<ImportResponse> {
    const formData = new FormData();
    formData.append("file", file);
    if (format) formData.append("format", format);

    const res = await fetch(`${API_BASE}/db/import/analyze`, {
      method: "POST",
      body: formData,
    });
    if (!res.ok) throw new Error(await res.text());
    return res.json();
  }

  async executeImport(vars: {
    database: string;
    table: string;
    temp_path: string;
    format: string;
    mapping: Record<string, string>;
  }): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/import/execute", {
      method: "POST",
      body: JSON.stringify(vars),
    });
  }

  async seedTable(vars: {
    database: string;
    table: string;
    count: number;
    fakers: Record<string, string>;
  }): Promise<ActionResponse> {
    return this.request<ActionResponse>("/db/seed", {
      method: "POST",
      body: JSON.stringify(vars),
    });
  }

  async getStats(database: string): Promise<unknown> {
    return this.request<unknown>(`/db/stats?database=${database}`);
  }

  async getMigrations(database: string): Promise<{ applied: unknown[]; pending: unknown[] }> {
    return this.request<{ applied: unknown[]; pending: unknown[] }>(`/db/migrations?database=${database}`);
  }

  async initMigrations(database: string): Promise<ActionResponse> {
    return this.request<ActionResponse>(`/db/migrations/init`, {
      method: "POST",
      body: JSON.stringify({ database }),
    });
  }

  async createMigration(database: string, name: string): Promise<{ filename: string }> {
    return this.request<{ filename: string }>(`/db/migrations/create`, {
      method: "POST",
      body: JSON.stringify({ database, name }),
    });
  }

  async runMigration(database: string, filename: string): Promise<ActionResponse> {
    return this.request<ActionResponse>(`/db/migrations/run`, {
      method: "POST",
      body: JSON.stringify({ database, filename }),
    });
  }

  async compareSchemas(source: string, target: string): Promise<unknown> {
    return this.request<unknown>(`/db/compare?source=${source}&target=${target}`);
  }

  async getOptimizationSuggestions(database: string, table: string): Promise<unknown[]> {
    return this.request<unknown[]>(`/db/optimize?database=${database}&table=${table}`);
  }

  async scanPII(database: string, table: string): Promise<unknown[]> {
    return this.request<unknown[]>(`/db/pii/scan?database=${database}&table=${table}`);
  }

  async maskData(config: unknown): Promise<void> {
    await this.request<void>(`/db/pii/mask`, {
      method: 'POST',
      body: JSON.stringify(config),
    });
  }

  async analyzeQueryPlan(database: string, query: string): Promise<unknown> {
    return this.request<unknown>(`/db/query/analyze`, {
      method: 'POST',
      body: JSON.stringify({ database, query }),
    });
  }

  async generateDocs(database: string): Promise<unknown[]> {
    return this.request<unknown[]>(`/db/docs?database=${database}`);
  }

  async getSnippets(): Promise<unknown[]> {
    return this.request<unknown[]>(`/db/snippets`);
  }

  async saveSnippet(snippet: unknown): Promise<void> {
    await this.request<void>(`/db/snippets`, {
      method: 'POST',
      body: JSON.stringify(snippet),
    });
  }

  async getAuditLog(): Promise<unknown[]> {
    return this.request<unknown[]>(`/db/audit`);
  }

  async importData(config: unknown): Promise<void> {
    await this.request<void>(`/db/import/smart`, {
      method: 'POST',
      body: JSON.stringify(config),
    });
  }

  async getProfiles(): Promise<unknown[]> {
    return this.request<unknown[]>(`/db/profiles`);
  }

  async saveProfile(profile: unknown): Promise<void> {
    await this.request<void>(`/db/profiles`, {
      method: 'POST',
      body: JSON.stringify(profile),
    });
  }

  async switchEnvironment(id: string): Promise<void> {
    await this.request<void>(`/db/switch`, {
      method: 'POST',
      body: JSON.stringify({ id }),
    });
  }
}

export const api = new DaemonApi();
