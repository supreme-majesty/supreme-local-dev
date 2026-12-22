/**
 * Client for SLD's control-plane API (/api/v2): projects, jobs, logs, system.
 */

export type ProjectStatus = "running" | "partial" | "stopped" | "not-configured" | "undetected" | "invalid";
export type ProjectAction = "setup" | "start" | "stop" | "restart" | "destroy";
export type JobStatus = "running" | "succeeded" | "failed";

export interface AppView {
  name: string;
  runtime: string;
  version?: string;
  domain: string;
  path?: string;
  service?: string;
  url: string;
}

export interface ServiceRef {
  name: string;
  service: string;
  app?: string;
  state: string;
}

export interface ProjectView {
  id: string;
  name: string;
  folder: string;
  path?: string;
  status: ProjectStatus;
  configured: boolean;
  apps: AppView[] | null;
  containers: number;
  running: number;
  problems?: string[];
  job_id?: string;
  autostart?: boolean;
  services?: ServiceRef[];
  /** Has its own compose file or Dockerfile, or SLD already runs containers for it. */
  dockerized: boolean;
  /** The parked/linked folder that makes SLD detect it (relative to its workspace), if any. */
  parked_in?: string;
  /** Served over HTTPS (domain.tls in its config). */
  tls: boolean;
  tags?: string[];
  category?: string;
  /** Created by Ghost Mode and safe to discard. */
  ghost?: boolean;
  /** Auto-sleep never stops this project. */
  sleep_exempt?: boolean;
  /** Auto-sleep stopped it (no requests for a while) and it has not run since. */
  auto_slept?: boolean;
  /** Checked-out Git branch (or short commit SHA when git_detached). */
  git_branch?: string;
  git_detached?: boolean;
}

/** A workspace project SLD does not detect yet (no Docker files, not parked or linked). */
export interface Candidate {
  path: string;
  folder: string;
  name: string;
  apps: Omit<AppView, "url">[];
  /** SLD recognised the stack and can write the config itself. */
  detected: boolean;
  /** Already has a .sld/config.yaml. */
  configured: boolean;
  problems?: string[];
  /** Why it cannot be dockerized on its own (WordPress plugin, Apps Script add-on...). */
  reason?: string;
}

export interface AutomationSettings {
  auto_setup: boolean;
  restore_running: boolean;
  autostart_all: boolean;
  /** Stop projects after this many minutes without a request (0 = off). */
  auto_sleep_minutes?: number;
  /** Wake stopped or auto-slept projects automatically when visited in the browser. */
  auto_wake?: boolean;
  /** Read-only: SLD is following router traffic (auto-sleep needs it). */
  traffic_watch?: boolean;
  /** Preferred code editor ID (empty = ask every time). */
  default_editor?: string;
  /** Editors installed on this machine (empty = auto-detect / full catalog). */
  enabled_editors?: string[];
}

export interface DiskCategory {
  total_count: number;
  active_count: number;
  total_bytes: number;
  reclaimable_bytes: number;
}

export interface DiskUsageInfo {
  supported: boolean;
  images?: DiskCategory;
  containers?: DiskCategory;
  volumes?: DiskCategory;
  build_cache?: DiskCategory;
  total_bytes?: number;
  reclaimable_bytes?: number;
}

export interface DiskPruneOptions {
  dangling_images: boolean;
  build_cache: boolean;
  stopped_containers: boolean;
}

export interface DiskPruneResult {
  images_deleted: number;
  images_reclaimed_bytes: number;
  build_cache_deleted: number;
  build_cache_reclaimed_bytes: number;
  containers_deleted: number;
  containers_reclaimed_bytes: number;
  total_reclaimed_bytes: number;
}

export type BulkAction = "start" | "stop" | "restart";

/** One request captured on a Share tunnel (webhook body capture). */
export interface PublishedPort {
  host_ip: string;
  host_port: number;
  container_port: number;
  protocol: string;
  container: string;
  image: string;
  project_id?: string;
  project?: string;
  service?: string;
  sld_managed: boolean;
  conflict?: boolean;
}

export interface RedisInstance {
  id: string;
  label: string;
  project?: string;
  state: string;
  shared?: boolean;
}

export interface RedisKeySummary {
  key: string;
  type: string;
  ttl: number;
}

export interface RedisKeyDetail {
  key: string;
  type: string;
  ttl: number;
  value: unknown;
  length: number;
}

export interface ChaosRule {
  project_id: string;
  project_name?: string;
  enabled: boolean;
  delay_ms: number;
  jitter_ms: number;
  error_rate: number;
  error_status: number;
  expires_at?: string;
  hosts?: string[];
}

export interface MeiliOverview {
  available: boolean;
  error?: string;
  database_size?: number;
  indexes: { uid: string; documents: number; is_indexing: boolean }[];
  recent_tasks?: Record<string, unknown>[];
}

export interface RabbitOverview {
  available: boolean;
  error?: string;
  version?: string;
  queues: {
    name: string;
    vhost: string;
    state: string;
    messages: number;
    messages_ready: number;
    messages_unacknowledged: number;
    consumers: number;
  }[];
  exchanges: { name: string; vhost: string; type: string }[];
}

export interface BenchmarkResult {
  host: string;
  method: string;
  uri: string;
  total_requests: number;
  concurrency: number;
  succeeded: number;
  failed: number;
  transport_errors: number;
  duration_ms: number;
  rps: number;
  min_ms: number;
  avg_ms: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
  max_ms: number;
  bytes_total: number;
  status_codes: Record<string, number>;
  histogram: { label: string; count: number }[];
  sample_error?: string;
}

export interface AlertItem {
  id: string;
  time: string;
  severity: "info" | "warning" | "error";
  category: string;
  title: string;
  message?: string;
  link?: string;
  read: boolean;
}

export interface WorkspaceProfile {
  id: string;
  name: string;
  description?: string;
  projects: string[];
  plugins?: string[];
  stop_others: boolean;
  last_used_at?: string;
  updated_at: string;
}

export interface S3Instance {
  id: string;
  label: string;
  project?: string;
  state: string;
  shared?: boolean;
  endpoint: string;
  access_key: string;
  default_secret?: boolean;
}

export interface S3Bucket {
  name: string;
  creation_date?: string;
}

export interface S3Object {
  key: string;
  size: number;
  last_modified?: string;
  etag?: string;
}

export interface S3ObjectPreview {
  bucket: string;
  key: string;
  content_type: string;
  size: number;
  etag?: string;
  last_modified?: string;
  preview_kind: "text" | "image" | "binary";
  text?: string;
  truncated?: boolean;
}

export interface MetricsSample {
  time: string;
  cpu_percent: number;
  mem_bytes: number;
  running_containers: number;
  http_requests: number;
  http_errors: number;
  latency_p50_ms: number;
  latency_p95_ms: number;
}

export interface MetricsHistoryResponse {
  interval_seconds: number;
  samples: MetricsSample[];
  summary: {
    avg_cpu_percent: number;
    peak_cpu_percent: number;
    peak_mem_bytes: number;
    total_requests: number;
    total_errors: number;
    error_rate: number;
    p95_ms: number;
    latest_running: number;
  };
}

export interface ScheduleItem {
  id: string;
  name: string;
  enabled: boolean;
  cron: string;
  kind: "docker_prune" | "db_checkpoint" | "project_task";
  project_id?: string;
  app?: string;
  command?: string;
  label?: string;
  prune_options?: DiskPruneOptions;
  last_run_at?: string;
  last_status?: "running" | "succeeded" | "failed";
  last_error?: string;
  last_summary?: string;
  next_run_at?: string;
  updated_at: string;
}

export interface WebhookSignConfig {
  provider: "" | "none" | "paystack" | "stripe" | "github" | "shopify" | "custom";
  header?: string;
  secret?: string;
}

export interface SavedAPIRequest {
  id: string;
  name: string;
  project?: string;
  host: string;
  scheme?: string;
  method: string;
  uri: string;
  content_type?: string;
  headers?: Record<string, string>;
  body?: string;
  sign?: WebhookSignConfig;
  updated_at: string;
}

export interface RayLock {
  hash: string;
  label?: string;
  active: boolean;
  stop_execution: boolean;
  created_at: string;
}

export interface DumpEntry {
  id: string;
  uuid?: string;
  time: string;
  project?: string;
  label?: string;
  color?: string;
  payload_type?: string;
  lock_hash?: string;
  file?: string;
  line?: number;
  payload: unknown;
}

export interface DumpsListResponse {
  dumps: DumpEntry[];
  active_locks?: RayLock[];
  dump_key: string;
  ingest_url: string;
  ray_url?: string;
}

export interface ShareCapture {
  id: string;
  site: string;
  domain: string;
  time: string;
  method: string;
  uri: string;
  status: number;
  duration_ms: number;
  public_host: string;
  content_type?: string;
  user_agent?: string;
  body: string;
  body_bytes: number;
  /** Too large for the proxy to buffer, so the body was not captured. */
  body_truncated?: boolean;
  headers?: Record<string, string>;
}

export interface GitBranchesView {
  current: string;
  detached?: boolean;
  local: string[];
  remote: string[]; // on a remote only: switching creates a local branch
  changes: number; // files with uncommitted changes
}

export interface JobProgress {
  item: string;
  done: number;
  total?: number; // missing while not known yet
  bytes: number;
}

export interface JobView {
  id: string;
  kind: string;
  project_id?: string;
  status: JobStatus;
  error?: string;
  started_at: string;
  ended_at?: string;
  output: string;
  offset: number;
  progress?: JobProgress;
}

export interface DNSGuide {
  os: string;
  label: string;
  setup_cmd: string;
  remove_cmd: string;
  notes?: string;
}

export interface SystemInfo {
  version: string;
  in_container: boolean;
  data_dir: string;
  bind_host: string;
  http_port: number;
  https_port: number;
  tld: string;
  dns?: string; // running | unreachable | exited | missing | disabled | not-needed
  dns_error?: string; // why the UDP probe of sld-dns failed (dns === "unreachable")
  dns_port?: number;
  dns_guides?: DNSGuide[];
  workspaces: string[] | null;
  docker: boolean;
  router: string; // running | exited | missing | ...
  ca_available?: boolean;
  mounts?: { type: string; destination: string; source: string; volume: string }[] | null;
}

export interface FileEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mod_time: string;
}

export interface FileContent {
  path: string;
  content: string;
  size: number;
  mod_time: string;
}

export interface FileNameMatch {
  path: string;
  name: string;
  size: number;
}

export interface FileContentMatch {
  path: string;
  line: number;
  column: number;
  text: string;
}

export interface FileGitStatusResponse {
  is_git: boolean;
  branch?: string;
  upstream?: string;
  ahead?: number;
  behind?: number;
  has_remote?: boolean;
  files: Record<string, string>;
  staged?: Record<string, string>;
  unstaged?: Record<string, string>;
}

export interface GitCommitSummary {
  hash: string;
  short_hash: string;
  subject: string;
  author: string;
  relative_date: string;
  date: string;
}

export interface GitCommitDetail extends GitCommitSummary {
  body?: string;
  files: { status: string; path: string }[];
  diff: string;
  truncated?: boolean;
}

export interface GitStashItem {
  ref: string;
  message: string;
  relative_date: string;
}

export interface FileReplaceResponse {
  dry_run: boolean;
  files_changed: number;
  total_replacements: number;
  results: { path: string; count: number }[];
}

export interface FileDiagnostic {
  line: number;
  column: number;
  end_line: number;
  end_column: number;
  severity: "error" | "warning";
  message: string;
  source: string;
}

export interface FileDiagnosticsResponse {
  diagnostics: FileDiagnostic[];
  checker: string;
}

export interface FileBlameLine {
  line: number;
  hash: string;
  short_hash: string;
  author: string;
  timestamp: number;
  relative_date: string;
  summary: string;
  uncommitted?: boolean;
}

export interface FileBlameResponse {
  supported: boolean;
  path?: string;
  lines: FileBlameLine[];
}

export interface FileFormatResponse {
  formatted: string;
  formatter: string;
  changed: boolean;
}

export interface FileAutocompleteResponse {
  files: string[];
  env_keys: string[];
  routes: string[];
}

export interface FileDiffResponse {
  path: string;
  original: string;
  is_new: boolean;
}

export interface FileWatchDelta {
  dirs?: string[];
  changed_files?: string[];
  deleted_files?: string[];
  file_mod_times?: Record<string, string>;
  git_changed?: boolean;
}

export interface EnvVar {
  key: string;
  value: string;
}

export interface EnvFileView {
  name: string;
  variables: EnvVar[];
  mod_time: string;
}

export interface EnvDiffInfo {
  has_env: boolean;
  has_example: boolean;
  missing_in_env: { key: string; example_value?: string }[];
  extra_in_env: string[];
}

export interface TaskView {
  name: string;
  command: string;
  app?: string;
  description?: string;
  /** "config": from the project's tasks: block; "suggested": found by SLD. */
  source: "config" | "suggested";
}

export type ContainerAction = "start" | "stop" | "restart";

export interface Usage {
  cpu_percent: number;
  mem_bytes: number;
  mem_limit: number;
  net_rx_bytes: number;
  net_tx_bytes: number;
}

export interface ContainerHealth {
  name: string;
  service: string;
  app?: string;
  state: string;
  health?: string;
  restart_count: number;
  exit_code: number;
  oom_killed?: boolean;
  started_at?: string;
  finished_at?: string;
  crash_loop?: boolean;
  /** What is wrong with the container, if anything. */
  problem?: string;
  usage?: Usage;
  last_error?: { time?: string; line: string };
}

export interface DBInfo {
  name: string;
  size: number;
  is_main?: boolean;
  /** Branch name when the database is <main>__<branch>. */
  branch?: string;
  /** The project's .env points at it. */
  in_use?: boolean;
}

export interface DBServer {
  container: string;
  engine: "mysql" | "mariadb" | "postgres";
  image: string;
  state: string;
  main?: string;
  databases: DBInfo[];
  error?: string;
}

export interface DBCheckpoint {
  id: string;
  container: string;
  engine: string;
  database: string;
  label?: string;
  /** Taken automatically before a restore. */
  auto?: boolean;
  created_at: string;
  size: number;
}

export interface ProjectUsage {
  cpu_percent: number;
  mem_bytes: number;
  running: number;
  problems: number;
}

export interface EnvBackup {
  id: string;
  name: string;
  created_at: string;
  size: number;
}

export interface MailAddress {
  Name: string;
  Address: string;
}

export interface MailMessageSummary {
  ID: string;
  MessageID?: string;
  Read: boolean;
  From?: MailAddress;
  To?: MailAddress[];
  Cc?: MailAddress[];
  Bcc?: MailAddress[];
  Subject: string;
  Snippet?: string;
  Created: string;
  Size: number;
  Attachments?: number;
}

export interface MailAttachment {
  PartID: string;
  FileName: string;
  ContentType: string;
  Size: number;
  ContentID?: string;
}

export interface MailMessageDetail {
  ID: string;
  MessageID?: string;
  From?: MailAddress;
  To?: MailAddress[];
  Cc?: MailAddress[];
  Bcc?: MailAddress[];
  ReplyTo?: MailAddress[];
  Subject: string;
  Date: string;
  Text?: string;
  HTML?: string;
  Size: number;
  Attachments?: MailAttachment[];
  Headers?: Record<string, string[]>;
}

export interface MailSummary {
  available: boolean;
  total: number;
  unread: number;
  web_url: string;
}

export interface MailListResponse {
  available: boolean;
  total: number;
  unread: number;
  messages: MailMessageSummary[];
  web_url: string;
}

export interface ProfileArtifactFile {
  name: string;
  size: number;
  updated_at: string;
}

export interface AppRuntimeView {
  name: string;
  runtime: string;
  version?: string;
  xdebug: boolean;
  debug_mode?: "off" | "debug" | "profile";
  debug_port?: number;
  memory?: string;
  cpus?: number;
  php_ini?: Record<string, string>;
  php_extensions?: string[];
  available_php_extensions?: string[];
  supports_version: boolean;
  supports_xdebug: boolean;
  supports_debug?: boolean;
  supports_profile?: boolean;
  supports_limits?: boolean;
  versions?: string[];
  host_path?: string;
}

export interface Blueprint {
  id: string;
  name: string;
  description?: string;
  source?: string;
  config_yaml: string;
  env_example?: string;
  plugins?: string[];
  created_at: string;
}

export interface ProjectChecklistItem {
  id: string;
  title: string;
  status: "pass" | "warn" | "info";
  detail: string;
}

export interface ProjectChecklist {
  project: string;
  ready_count: number;
  total_count: number;
  required_plugins: string[];
  items: ProjectChecklistItem[];
  markdown: string;
}

export interface ProjectRuntimeInfo {
  configured: boolean;
  apps: AppRuntimeView[];
  profile_files?: ProfileArtifactFile[];
}

export interface WorkerView {
  name: string;
  app: string;
  command: string;
  description?: string;
  autostart: boolean;
  container?: string;
  state: string;
}

export interface WorkerSuggestion {
  name: string;
  app: string;
  command: string;
  description: string;
}

export interface ProjectWorkersInfo {
  configured: boolean;
  apps: string[];
  workers: WorkerView[];
  suggested: WorkerSuggestion[];
  /** Set when the config is version 1, which cannot hold workers. */
  needs_upgrade?: string;
}

export interface BundleManifest {
  version: number;
  project_id: string;
  project_name: string;
  exported_at: string;
  has_config: boolean;
  has_env_example: boolean;
  saved_request_count: number;
  schedule_count: number;
  has_db_checkpoint: boolean;
  checkpoint?: DBCheckpoint;
  contents: string[];
}

export interface BundleImportResult {
  preview: boolean;
  manifest?: BundleManifest;
  config_present: boolean;
  env_example_present: boolean;
  saved_request_count: number;
  schedule_count: number;
  db_checkpoint?: DBCheckpoint;
  imported_checkpoint_id?: string;
  summary: string[];
}

export interface MockRoute {
  id: string;
  name: string;
  enabled: boolean;
  method: string;
  path: string;
  status: number;
  delay_ms: number;
  content_type: string;
  headers?: Record<string, string>;
  body: string;
  hits: number;
  updated_at: string;
}

export interface MockHit {
  id: string;
  time: string;
  method: string;
  path: string;
  query?: string;
  headers?: Record<string, string>;
  body?: string;
  matched_id?: string;
  matched_name?: string;
  status: number;
  duration_ms: number;
}

export interface MocksListResponse {
  mock_host: string;
  mock_url: string;
  routes: MockRoute[];
  hits: MockHit[];
}

export interface OpenAPIEndpoint {
  method: string;
  path: string;
  summary?: string;
  description?: string;
  tags?: string[];
  operation_id?: string;
  deprecated?: boolean;
  sample_body?: string;
}

export interface OpenAPIDiscovery {
  found: boolean;
  source?: string;
  spec_version?: string;
  title?: string;
  version?: string;
  description?: string;
  base_path?: string;
  host?: string;
  scheme?: string;
  endpoints: OpenAPIEndpoint[];
  error?: string;
}

export interface SoketiChannel {
  name: string;
  subscription_count: number;
  user_count: number;
}

export interface SoketiOverview {
  available: boolean;
  error?: string;
  app_id?: string;
  app_key?: string;
  channels: SoketiChannel[];
}

export interface EnvProfile {
  id: string;
  name: string;
  description?: string;
  var_count: number;
  updated_at: string;
  active?: boolean;
}

export interface EnvCompareRow {
  key: string;
  status: "same" | "changed" | "only_a" | "only_b";
  value_a?: string;
  value_b?: string;
  is_secret?: boolean;
}

export interface EnvCompareResponse {
  label_a: string;
  label_b: string;
  counts: { same: number; changed: number; only_a: number; only_b: number };
  rows: EnvCompareRow[];
}

export interface WorktreePreviewView {
  slug: string;
  branch: string;
  project_id: string;
  path: string;
  domain: string;
  url: string;
  status: string;
  created_at?: string;
}

export interface WorktreesListResponse {
  supported: boolean;
  is_worktree?: boolean;
  parent_id?: string;
  parent_name?: string;
  reason?: string;
  current_branch?: string;
  branches: string[];
  worktrees: WorktreePreviewView[];
}

export interface ContainerTopResponse {
  supported: boolean;
  container: string;
  titles: string[];
  processes: string[][];
  count?: number;
}

export class ApiError extends Error {
  status: number;
  jobId?: string;
  authRequired?: boolean;
  host?: string;
  protocol?: string;
  constructor(
    message: string,
    status: number,
    jobId?: string,
    extra?: { authRequired?: boolean; host?: string; protocol?: string },
  ) {
    super(message);
    this.status = status;
    this.jobId = jobId;
    this.authRequired = extra?.authRequired;
    this.host = extra?.host;
    this.protocol = extra?.protocol;
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`/api/v2${path}`, {
    ...init,
    headers: { "Content-Type": "application/json", ...(init?.headers || {}) },
  });
  if (!res.ok) {
    let message = res.statusText;
    let jobId: string | undefined;
    let authRequired: boolean | undefined;
    let host: string | undefined;
    let protocol: string | undefined;
    try {
      const body = await res.json();
      message = body.error || message;
      jobId = body.job_id;
      authRequired = Boolean(body.auth_required);
      host = typeof body.host === "string" ? body.host : undefined;
      protocol = typeof body.protocol === "string" ? body.protocol : undefined;
    } catch {
      /* not JSON */
    }
    throw new ApiError(message, res.status, jobId, { authRequired, host, protocol });
  }
  return res.json();
}

export const v2 = {
  authStatus: () => request<{ authenticated: boolean; token_command?: string }>("/auth/status"),
  login: (token: string) =>
    request<{ authenticated: boolean }>("/auth/login", { method: "POST", body: JSON.stringify({ token }) }),
  logout: () => request<{ authenticated: boolean }>("/auth/logout", { method: "POST" }),

  system: () => request<SystemInfo>("/system"),
  initRouter: () => request<JobView>("/system/init", { method: "POST" }),
  setRouterPorts: (http_port: number, https_port: number, restart_running = true) =>
    request<JobView>("/system/router/ports", {
      method: "POST",
      body: JSON.stringify({ http_port, https_port, restart_running }),
    }),
  setTLD: (tld: string, update_projects = true, restart_running = true) =>
    request<JobView>("/system/tld", {
      method: "POST",
      body: JSON.stringify({ tld, update_projects, restart_running }),
    }),
  diskUsage: () => request<DiskUsageInfo>("/system/disk"),
  pruneDisk: (opts: DiskPruneOptions) =>
    request<{ result: DiskPruneResult; disk?: DiskUsageInfo }>("/system/disk/prune", {
      method: "POST",
      body: JSON.stringify(opts),
    }),
  systemPorts: () => request<{ supported: boolean; ports: PublishedPort[] }>("/system/ports"),
  redisInstances: () => request<{ instances: RedisInstance[] }>("/redis/instances"),
  redisKeys: (opts: { instance?: string; db?: number; match?: string; cursor?: string; count?: number }) => {
    const params = new URLSearchParams();
    if (opts.instance) params.set("instance", opts.instance);
    if (opts.db !== undefined) params.set("db", String(opts.db));
    if (opts.match) params.set("match", opts.match);
    if (opts.cursor) params.set("cursor", opts.cursor);
    if (opts.count) params.set("count", String(opts.count));
    return request<{
      instance: RedisInstance;
      db: number;
      dbsize: number;
      used_memory: string;
      next_cursor: string;
      keys: RedisKeySummary[];
    }>(`/redis/keys?${params.toString()}`);
  },
  redisKey: (instance: string, db: number, key: string) =>
    request<RedisKeyDetail>(
      `/redis/key?instance=${encodeURIComponent(instance)}&db=${db}&key=${encodeURIComponent(key)}`,
    ),
  redisDeleteKey: (instance: string, db: number, key: string) =>
    request<{ deleted: number }>(
      `/redis/key?instance=${encodeURIComponent(instance)}&db=${db}&key=${encodeURIComponent(key)}`,
      { method: "DELETE" },
    ),
  redisFlushDB: (instance: string, db: number) =>
    request<{ flushed: boolean; db: number }>("/redis/flush", {
      method: "POST",
      body: JSON.stringify({ instance, db }),
    }),
  caCertUrl: "/api/v2/system/ca.crt",

  projects: (refresh = false) => request<ProjectView[]>(`/projects${refresh ? "?refresh=1" : ""}`),
  project: (id: string) => request<{ project: ProjectView; config?: string }>(`/projects/${encodeURIComponent(id)}`),
  action: (id: string, action: ProjectAction, body?: { remove_volumes?: boolean }) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/${action}`, {
      method: "POST",
      body: JSON.stringify(body || {}),
    }),
  job: (id: string) => request<JobView>(`/jobs/${encodeURIComponent(id)}`),

  /** Starts, stops or restarts several projects one after another (one job). */
  bulkAction: (ids: string[], action: BulkAction) =>
    request<JobView>("/projects/bulk", { method: "POST", body: JSON.stringify({ ids, action }) }),
  setSleepExempt: (id: string, exempt: boolean) =>
    request<{ id: string; sleep_exempt: boolean }>(`/projects/${encodeURIComponent(id)}/sleep-exempt`, {
      method: "POST",
      body: JSON.stringify({ exempt }),
    }),

  settings: () => request<AutomationSettings>("/settings"),
  updateSettings: (patch: Partial<AutomationSettings>) =>
    request<AutomationSettings>("/settings", { method: "PUT", body: JSON.stringify(patch) }),
  setAutostart: (id: string, enabled: boolean) =>
    request<{ id: string; autostart: boolean }>(`/projects/${encodeURIComponent(id)}/autostart`, {
      method: "POST",
      body: JSON.stringify({ enabled }),
    }),

  /** Turns HTTPS on or off; a running project gets a job that applies it. */
  setTLS: (id: string, enabled: boolean) =>
    request<{ tls: boolean; job?: JobView }>(`/projects/${encodeURIComponent(id)}/tls`, {
      method: "POST",
      body: JSON.stringify({ enabled }),
    }),

  /** Workspace projects that are not dockerized, parked or linked yet. */
  candidates: () => request<Candidate[]>("/candidates"),
  /**
   * Generates Docker files for the chosen projects (each with the sub-folder apps to include;
   * no apps = all) and optionally builds and starts them, in one job.
   */
  dockerize: (projects: { path: string; apps?: string[] }[], start: boolean) =>
    request<JobView>("/dockerize", { method: "POST", body: JSON.stringify({ projects, start }) }),

  // Parked and linked folders: projects in them are detected even without Docker files.
  parked: () => request<{ path: string; folder: string }[]>("/parked"),
  removeParked: (path: string) =>
    request<{ removed: string }>("/parked/remove", { method: "POST", body: JSON.stringify({ path }) }),
  setLinked: (id: string, linked: boolean) =>
    request<{ linked: boolean; removed?: string }>(`/projects/${encodeURIComponent(id)}/link`, {
      method: "POST",
      body: JSON.stringify({ linked }),
    }),
  /** Parks a folder (a project, or a folder of projects), given as a path inside the SLD container. */
  async park(path: string): Promise<string> {
    const res = await fetch("/api/park", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ path }),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new ApiError(body.error || res.statusText, res.status);
    return body.message || "";
  },
  async directories(path: string): Promise<string[]> {
    const res = await fetch(`/api/system/directories?path=${encodeURIComponent(path)}`);
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new ApiError(body.error || res.statusText, res.status);
    return body as string[];
  },

  // Project detail: config, files and env. Paths are relative to the project folder.
  saveConfig: (id: string, config: string) =>
    request<{ saved: boolean }>(`/projects/${encodeURIComponent(id)}/config`, {
      method: "PUT",
      body: JSON.stringify({ config }),
    }),
  files: (id: string, path = "") =>
    request<{ path: string; entries: FileEntry[] }>(
      `/projects/${encodeURIComponent(id)}/files?path=${encodeURIComponent(path)}`,
    ),
  readFile: (id: string, path: string) =>
    request<FileContent>(`/projects/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`),
  writeFile: (id: string, path: string, content: string, modTime?: string) =>
    request<{ path: string; mod_time?: string }>(`/projects/${encodeURIComponent(id)}/file`, {
      method: "PUT",
      body: JSON.stringify({ path, content, mod_time: modTime }),
    }),
  deleteFile: (id: string, path: string) =>
    request<{ deleted: string }>(
      `/projects/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`,
      { method: "DELETE" },
    ),
  mkdir: (id: string, path: string) =>
    request<{ path: string }>(`/projects/${encodeURIComponent(id)}/files/mkdir`, {
      method: "POST",
      body: JSON.stringify({ path }),
    }),
  renameFile: (id: string, from: string, to: string) =>
    request<{ from: string; to: string }>(`/projects/${encodeURIComponent(id)}/files/rename`, {
      method: "POST",
      body: JSON.stringify({ from, to }),
    }),
  duplicateFile: (id: string, path: string, to?: string) =>
    request<{ path: string }>(`/projects/${encodeURIComponent(id)}/files/duplicate`, {
      method: "POST",
      body: JSON.stringify(to ? { path, to } : { path }),
    }),
  async uploadFiles(id: string, dir: string, files: FileList | File[]): Promise<{ uploaded: string[] }> {
    const form = new FormData();
    form.set("dir", dir);
    for (const f of Array.from(files)) {
      form.append("file", f, f.name);
    }
    const res = await fetch(`/api/v2/projects/${encodeURIComponent(id)}/files/upload`, {
      method: "POST",
      body: form,
    });
    if (!res.ok) {
      let msg = res.statusText;
      try {
        const body = (await res.json()) as { error?: string };
        if (body.error) msg = body.error;
      } catch {
        // Ignore parse error
      }
      throw new ApiError(msg, res.status);
    }
    return (await res.json()) as { uploaded: string[] };
  },
  rawFileUrl: (id: string, path: string, download = false) =>
    `/api/v2/projects/${encodeURIComponent(id)}/file/raw?path=${encodeURIComponent(path)}${download ? "&download=1" : ""}`,
  searchFilesByName: (id: string, query: string) =>
    request<{ mode: "name"; query: string; files: FileNameMatch[]; truncated: boolean }>(
      `/projects/${encodeURIComponent(id)}/files/search?mode=name&q=${encodeURIComponent(query)}`,
    ),
  searchFilesByContent: (
    id: string,
    query: string,
    opts: boolean | { caseSensitive?: boolean; regex?: boolean; wholeWord?: boolean; include?: string; exclude?: string } = false,
  ) => {
    const o = typeof opts === "boolean" ? { caseSensitive: opts } : opts;
    const params = new URLSearchParams({ mode: "content", q: query });
    if (o.caseSensitive) params.set("case", "1");
    if (o.regex) params.set("regex", "1");
    if (o.wholeWord) params.set("whole_word", "1");
    if (o.include?.trim()) params.set("include", o.include.trim());
    if (o.exclude?.trim()) params.set("exclude", o.exclude.trim());
    return request<{ mode: "content"; query: string; matches: FileContentMatch[]; truncated: boolean }>(
      `/projects/${encodeURIComponent(id)}/files/search?${params.toString()}`,
    );
  },
  replaceInFiles: (
    id: string,
    body: {
      query: string;
      replacement: string;
      case_sensitive?: boolean;
      regex?: boolean;
      whole_word?: boolean;
      include?: string;
      exclude?: string;
      paths?: string[];
      dry_run?: boolean;
    },
  ) =>
    request<FileReplaceResponse>(`/projects/${encodeURIComponent(id)}/files/replace`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  formatFile: (id: string, path: string, content: string) =>
    request<FileFormatResponse>(`/projects/${encodeURIComponent(id)}/file/format`, {
      method: "POST",
      body: JSON.stringify({ path, content }),
    }),
  fileDiagnostics: (id: string, path: string, content: string) =>
    request<FileDiagnosticsResponse>(`/projects/${encodeURIComponent(id)}/file/diagnostics`, {
      method: "POST",
      body: JSON.stringify({ path, content }),
    }),
  filesAutocomplete: (id: string) =>
    request<FileAutocompleteResponse>(`/projects/${encodeURIComponent(id)}/files/autocomplete`),
  filesGitStatus: (id: string) =>
    request<FileGitStatusResponse>(`/projects/${encodeURIComponent(id)}/files/git-status`),
  gitStage: (id: string, body: { paths?: string[]; all?: boolean }) =>
    request<{ staged: boolean }>(`/projects/${encodeURIComponent(id)}/files/git/stage`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  gitUnstage: (id: string, body: { paths?: string[]; all?: boolean }) =>
    request<{ unstaged: boolean }>(`/projects/${encodeURIComponent(id)}/files/git/unstage`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  gitDiscard: (id: string, path: string) =>
    request<{ discarded: string }>(`/projects/${encodeURIComponent(id)}/files/git/discard`, {
      method: "POST",
      body: JSON.stringify({ path }),
    }),
  gitCommit: (id: string, message: string, stageAll = false) =>
    request<{ committed: boolean; hash?: string; summary?: string }>(
      `/projects/${encodeURIComponent(id)}/files/git/commit`,
      { method: "POST", body: JSON.stringify({ message, stage_all: stageAll }) },
    ),
  gitGenerateCommitMessage: (id: string) =>
    request<{
      message: string;
      subject: string;
      staged: boolean;
      files: number;
      type: string;
      scope: string;
    }>(`/projects/${encodeURIComponent(id)}/files/git/generate-commit-message`, {
      method: "POST",
      body: JSON.stringify({}),
    }),
  gitFetch: (id: string) =>
    request<{ fetched: boolean; output?: string }>(`/projects/${encodeURIComponent(id)}/files/git/fetch`, {
      method: "POST",
      body: JSON.stringify({}),
    }),
  gitPull: (id: string, rebase = false) =>
    request<{ pulled: boolean; output?: string }>(`/projects/${encodeURIComponent(id)}/files/git/pull`, {
      method: "POST",
      body: JSON.stringify({ rebase }),
    }),
  gitPush: (id: string) =>
    request<{ pushed: boolean; set_upstream?: boolean; output?: string }>(
      `/projects/${encodeURIComponent(id)}/files/git/push`,
      { method: "POST", body: JSON.stringify({}) },
    ),
  gitLog: (id: string, limit = 30) =>
    request<{ commits: GitCommitSummary[] }>(
      `/projects/${encodeURIComponent(id)}/files/git/log?limit=${limit}`,
    ),
  gitCommitDetail: (id: string, hash: string) =>
    request<GitCommitDetail>(
      `/projects/${encodeURIComponent(id)}/files/git/commit-detail?hash=${encodeURIComponent(hash)}`,
    ),
  gitStashes: (id: string) =>
    request<{ stashes: GitStashItem[] }>(`/projects/${encodeURIComponent(id)}/files/git/stashes`),
  gitStashAction: (
    id: string,
    body: { action: "push" | "pop" | "apply" | "drop"; ref?: string; message?: string; include_untracked?: boolean },
  ) =>
    request<{ ok: boolean; action: string; output?: string }>(
      `/projects/${encodeURIComponent(id)}/files/git/stash`,
      { method: "POST", body: JSON.stringify(body) },
    ),
  gitCredentials: () =>
    request<{ credentials: { host: string; username: string }[] }>("/git/credentials"),
  saveGitCredential: (body: { host: string; username?: string; token: string }) =>
    request<{ saved: boolean; host: string; username: string }>("/git/credentials", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  deleteGitCredential: (host: string) =>
    request<{ deleted: boolean; host: string }>(`/git/credentials?host=${encodeURIComponent(host)}`, {
      method: "DELETE",
    }),
  gitSSHKey: () =>
    request<{ exists: boolean; public_key?: string; fingerprint?: string; type?: string }>("/git/ssh-key"),
  saveGitSSHKey: (body: { action: "generate" | "import"; comment?: string; private_key?: string; public_key?: string }) =>
    request<{ exists: boolean; public_key?: string; fingerprint?: string; type?: string }>("/git/ssh-key", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  deleteGitSSHKey: () =>
    request<{ deleted: boolean }>("/git/ssh-key", { method: "DELETE" }),
  livePreviewUrl: (id: string, path = "/") =>
    `/__sld/preview/${encodeURIComponent(id)}${path.startsWith("/") ? path : `/${path}`}`,
  liveReloadScriptTag: (id: string) =>
    `<script src="${window.location.origin}/__sld/livereload/${encodeURIComponent(id)}/client.js"></script>`,
  fileDiff: (id: string, path: string) =>
    request<FileDiffResponse>(`/projects/${encodeURIComponent(id)}/file/diff?path=${encodeURIComponent(path)}`),
  fileBlame: (id: string, path: string) =>
    request<FileBlameResponse>(`/projects/${encodeURIComponent(id)}/file/blame?path=${encodeURIComponent(path)}`),
  watchFilesUrl: (id: string, dirs: string[], files: string[]) => {
    const params = new URLSearchParams();
    for (const d of dirs) params.append("dir", d);
    for (const f of files) params.append("file", f);
    return `/api/v2/projects/${encodeURIComponent(id)}/files/watch?${params.toString()}`;
  },
  env: (id: string) => request<{ files: EnvFileView[]; known: string[] }>(`/projects/${encodeURIComponent(id)}/env`),
  saveEnv: (id: string, name: string, variables: EnvVar[]) =>
    request<{ saved: boolean }>(`/projects/${encodeURIComponent(id)}/env`, {
      method: "PUT",
      body: JSON.stringify({ name, variables }),
    }),
  envDiff: (id: string) => request<EnvDiffInfo>(`/projects/${encodeURIComponent(id)}/env/diff`),
  envSync: (id: string, direction: "from_example" | "to_example") =>
    request<{ target: string; added: number }>(`/projects/${encodeURIComponent(id)}/env/sync`, {
      method: "POST",
      body: JSON.stringify({ direction }),
    }),
  envInjectPlugin: (id: string, plugin_id: string, name = ".env") =>
    request<{ target: string; plugin: string; keys: string[] }>(
      `/projects/${encodeURIComponent(id)}/env/inject-plugin`,
      { method: "POST", body: JSON.stringify({ plugin_id, name }) },
    ),
  envBackups: (id: string, name: string) =>
    request<EnvBackup[]>(`/projects/${encodeURIComponent(id)}/env/backups?name=${encodeURIComponent(name)}`),
  restoreEnv: (id: string, backupId: string) =>
    request<{ restored: string }>(`/projects/${encodeURIComponent(id)}/env/restore`, {
      method: "POST",
      body: JSON.stringify({ id: backupId }),
    }),

  // Tasks and commands run inside a project's app containers (as background jobs).
  tasks: (id: string) =>
    request<{ tasks: TaskView[]; apps: string[]; error?: string }>(`/projects/${encodeURIComponent(id)}/tasks`),
  runTask: (id: string, task: string, app?: string) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/exec`, {
      method: "POST",
      body: JSON.stringify({ task, app }),
    }),
  runCommand: (id: string, command: string, app?: string) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/exec`, {
      method: "POST",
      body: JSON.stringify({ command, app }),
    }),
  /** Each container's state, CPU/memory, restarts and last error line. */
  health: (id: string) =>
    request<{ containers: ContainerHealth[]; total: ProjectUsage }>(`/projects/${encodeURIComponent(id)}/health`),
  /** Resource use per project id ("sld" = SLD's own containers). */
  usage: () => request<{ projects: Record<string, ProjectUsage>; total: ProjectUsage; sampled_at: string }>("/usage"),
  // Database checkpoints and branches (run inside the project's database container).
  db: (id: string) =>
    request<{ servers: DBServer[]; checkpoints: DBCheckpoint[]; env_file?: string; env_database?: string }>(
      `/projects/${encodeURIComponent(id)}/db`,
    ),
  dbCheckpoint: (id: string, body: { container?: string; database?: string; label?: string }) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/db/checkpoint`, { method: "POST", body: JSON.stringify(body) }),
  dbRestore: (id: string, checkpoint: string) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/db/restore`, {
      method: "POST",
      body: JSON.stringify({ checkpoint }),
    }),
  dbBranch: (id: string, body: { container?: string; database?: string; name: string; checkpoint?: string }) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/db/branch`, { method: "POST", body: JSON.stringify(body) }),
  dbDrop: (id: string, container: string, database: string) =>
    request<{ dropped: string }>(`/projects/${encodeURIComponent(id)}/db/drop`, {
      method: "POST",
      body: JSON.stringify({ container, database }),
    }),
  dbUse: (id: string, container: string, database: string) =>
    request<{ env_file: string; database: string }>(`/projects/${encodeURIComponent(id)}/db/use`, {
      method: "POST",
      body: JSON.stringify({ container, database }),
    }),
  dbCheckpointDownloadUrl: (id: string, checkpoint: string) =>
    `/api/v2/projects/${encodeURIComponent(id)}/db/checkpoints/${encodeURIComponent(checkpoint)}/download`,
  dbDeleteCheckpoint: (id: string, checkpoint: string) =>
    request<{ deleted: string }>(
      `/projects/${encodeURIComponent(id)}/db/checkpoints/${encodeURIComponent(checkpoint)}`,
      { method: "DELETE" },
    ),

  /** Starts, stops or restarts one container of a project. */
  containerAction: (id: string, container: string, action: ContainerAction) =>
    request<{ ok: boolean }>(
      `/projects/${encodeURIComponent(id)}/containers/${encodeURIComponent(container)}/${action}`,
      { method: "POST" },
    ),

  /** Replays an HTTP request directly to SLD's router (restricted to known SLD project domains). */
  xrayReplay: (req: {
    host: string;
    method: string;
    uri: string;
    scheme?: string;
    public_host?: string;
    content_type?: string;
    body?: string;
    headers?: Record<string, string>;
    sign?: WebhookSignConfig;
  }) =>
    request<{
      status: number;
      duration_ms: number;
      content_type: string;
      location?: string;
      body_preview: string;
      truncated?: boolean;
      signed_header?: string;
      signed_value?: string;
    }>("/xray/replay", { method: "POST", body: JSON.stringify(req) }),

  xrayRequests: (project?: string) =>
    request<SavedAPIRequest[]>(`/xray/requests${project ? `?project=${encodeURIComponent(project)}` : ""}`),
  saveXRayRequest: (body: Omit<SavedAPIRequest, "id" | "updated_at"> & { id?: string }) =>
    request<SavedAPIRequest>("/xray/requests", { method: "POST", body: JSON.stringify(body) }),
  deleteXRayRequest: (id: string) =>
    request<{ deleted: boolean; id: string }>(`/xray/requests/${encodeURIComponent(id)}`, { method: "DELETE" }),
  xraySign: (body: { provider: string; header?: string; secret: string; body: string }) =>
    request<{ header: string; value: string }>("/xray/sign", { method: "POST", body: JSON.stringify(body) }),
  xrayBenchmark: (body: {
    host: string;
    scheme?: string;
    method: string;
    uri: string;
    content_type?: string;
    body?: string;
    headers?: Record<string, string>;
    requests: number;
    concurrency: number;
  }) => request<BenchmarkResult>("/xray/benchmark", { method: "POST", body: JSON.stringify(body) }),

  schedules: () => request<ScheduleItem[]>("/schedules"),
  createSchedule: (body: {
    name: string;
    enabled: boolean;
    cron: string;
    kind: ScheduleItem["kind"];
    project_id?: string;
    app?: string;
    command?: string;
    label?: string;
    prune_options?: DiskPruneOptions;
  }) => request<ScheduleItem>("/schedules", { method: "POST", body: JSON.stringify(body) }),
  updateSchedule: (id: string, patch: Partial<ScheduleItem>) =>
    request<ScheduleItem>(`/schedules/${encodeURIComponent(id)}`, { method: "PUT", body: JSON.stringify(patch) }),
  deleteSchedule: (id: string) =>
    request<{ deleted: boolean; id: string }>(`/schedules/${encodeURIComponent(id)}`, { method: "DELETE" }),
  runScheduleNow: (id: string) =>
    request<ScheduleItem>(`/schedules/${encodeURIComponent(id)}/run`, { method: "POST" }),

  metricsHistory: () => request<MetricsHistoryResponse>("/metrics/history"),

  storageInstances: () => request<{ instances: S3Instance[] }>("/storage/instances"),
  storageBuckets: (instance?: string) =>
    request<{ instance: string; endpoint: string; buckets: S3Bucket[] }>(
      `/storage/buckets${instance ? `?instance=${encodeURIComponent(instance)}` : ""}`,
    ),
  storageCreateBucket: (body: { instance?: string; name: string }) =>
    request<{ created: boolean; name: string }>("/storage/buckets", { method: "POST", body: JSON.stringify(body) }),
  storageDeleteBucket: (bucket: string, instance?: string) =>
    request<{ deleted: boolean; name: string }>(
      `/storage/buckets/${encodeURIComponent(bucket)}${instance ? `?instance=${encodeURIComponent(instance)}` : ""}`,
      { method: "DELETE" },
    ),
  storageObjects: (bucket: string, prefix = "", instance?: string) => {
    const p = new URLSearchParams({ bucket });
    if (prefix) p.set("prefix", prefix);
    if (instance) p.set("instance", instance);
    return request<{
      instance: string;
      bucket: string;
      prefix: string;
      folders: string[];
      objects: S3Object[];
      truncated: boolean;
    }>(`/storage/objects?${p}`);
  },
  storageObjectPreview: (bucket: string, key: string, instance?: string) => {
    const p = new URLSearchParams({ bucket, key });
    if (instance) p.set("instance", instance);
    return request<S3ObjectPreview>(`/storage/object?${p}`);
  },
  storageObjectUrl: (bucket: string, key: string, opts?: { instance?: string; download?: boolean; raw?: boolean }) => {
    const p = new URLSearchParams({ bucket, key });
    if (opts?.instance) p.set("instance", opts.instance);
    if (opts?.download) p.set("download", "1");
    if (opts?.raw) p.set("raw", "1");
    return `/api/v2/storage/object?${p}`;
  },
  storageUploadObject: async (bucket: string, file: File, opts?: { instance?: string; prefix?: string }) => {
    const p = new URLSearchParams({ bucket });
    if (opts?.instance) p.set("instance", opts.instance);
    const fd = new FormData();
    fd.append("file", file);
    if (opts?.prefix) fd.append("prefix", opts.prefix);
    const res = await fetch(`/api/v2/storage/objects?${p}`, {
      method: "POST",
      headers: { "X-SLD-Request": "1" },
      body: fd,
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new ApiError(body.error || res.statusText, res.status);
    return body as { uploaded: boolean; bucket: string; key: string; size: number; content_type: string };
  },
  storageDeleteObject: (bucket: string, key: string, instance?: string) => {
    const p = new URLSearchParams({ bucket, key });
    if (instance) p.set("instance", instance);
    return request<{ deleted: boolean; bucket: string; key: string }>(`/storage/object?${p}`, { method: "DELETE" });
  },

  meiliOverview: () => request<MeiliOverview>("/meili/overview"),
  meiliSearch: (body: { index: string; q: string; limit?: number }) =>
    request<{ hits: Record<string, unknown>[]; estimatedTotalHits?: number; processingTimeMs?: number }>(
      "/meili/search",
      { method: "POST", body: JSON.stringify(body) },
    ),
  meiliDeleteIndex: (uid: string, documentsOnly = false) =>
    request<{ ok: boolean; uid: string }>(
      `/meili/indexes/${encodeURIComponent(uid)}${documentsOnly ? "?documents_only=1" : ""}`,
      { method: "DELETE" },
    ),

  rabbitOverview: () => request<RabbitOverview>("/rabbit/overview"),
  rabbitPublish: (body: { vhost?: string; exchange?: string; routing_key: string; payload: string }) =>
    request<{ routed: boolean }>("/rabbit/publish", { method: "POST", body: JSON.stringify(body) }),
  rabbitPurgeQueue: (body: { vhost?: string; name: string }) =>
    request<{ purged: boolean; name: string }>("/rabbit/queues/purge", { method: "POST", body: JSON.stringify(body) }),

  soketiOverview: () => request<SoketiOverview>("/soketi/overview"),
  soketiTrigger: (body: { channel: string; event: string; data: string }) =>
    request<{ triggered: boolean; channel: string; event: string }>("/soketi/trigger", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  soketiStreamUrl: (channel: string) => `/api/v2/soketi/stream?channel=${encodeURIComponent(channel)}`,

  mocks: () => request<MocksListResponse>("/mocks"),
  saveMock: (body: {
    id?: string;
    name: string;
    enabled?: boolean;
    method: string;
    path: string;
    status: number;
    delay_ms?: number;
    content_type?: string;
    headers?: Record<string, string>;
    body: string;
  }) => request<MockRoute>("/mocks", { method: "POST", body: JSON.stringify(body) }),
  deleteMock: (id: string) =>
    request<{ deleted: boolean; id: string }>(`/mocks/${encodeURIComponent(id)}`, { method: "DELETE" }),
  clearMockHits: () => request<{ cleared: boolean }>("/mocks/hits", { method: "DELETE" }),

  chaosList: () => request<{ rules: ChaosRule[] }>("/chaos"),
  projectChaos: (id: string) => request<ChaosRule>(`/projects/${encodeURIComponent(id)}/chaos`),
  setProjectChaos: (
    id: string,
    body: {
      enabled: boolean;
      delay_ms?: number;
      jitter_ms?: number;
      error_rate?: number;
      error_status?: number;
      duration_minutes?: number;
    },
  ) => request<ChaosRule>(`/projects/${encodeURIComponent(id)}/chaos`, { method: "PUT", body: JSON.stringify(body) }),

  envProfiles: (id: string) =>
    request<{ profiles: EnvProfile[] }>(`/projects/${encodeURIComponent(id)}/env/profiles`),
  saveEnvProfile: (id: string, body: { name: string; description?: string; source_file?: string; content?: string }) =>
    request<EnvProfile>(`/projects/${encodeURIComponent(id)}/env/profiles`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  applyEnvProfile: (id: string, profile: string) =>
    request<{ applied: string; name: string; var_count: number }>(
      `/projects/${encodeURIComponent(id)}/env/profiles/${encodeURIComponent(profile)}/apply`,
      { method: "POST", body: JSON.stringify({}) },
    ),
  deleteEnvProfile: (id: string, profile: string) =>
    request<{ deleted: string }>(
      `/projects/${encodeURIComponent(id)}/env/profiles/${encodeURIComponent(profile)}`,
      { method: "DELETE" },
    ),
  compareEnv: (id: string, a: string, b: string) =>
    request<EnvCompareResponse>(
      `/projects/${encodeURIComponent(id)}/env/compare?a=${encodeURIComponent(a)}&b=${encodeURIComponent(b)}`,
    ),

  containerTop: (id: string, container: string) =>
    request<ContainerTopResponse>(
      `/projects/${encodeURIComponent(id)}/containers/${encodeURIComponent(container)}/top`,
    ),

  /** The branches a project can switch to (local, and on a remote only). */
  gitBranches: (id: string) => request<GitBranchesView>(`/projects/${encodeURIComponent(id)}/git/branches`),
  /** Switches the project to branch, or with create makes it from the current commit first. */
  gitCheckout: (id: string, branch: string, create = false) =>
    request<GitBranchesView>(`/projects/${encodeURIComponent(id)}/git/checkout`, {
      method: "POST",
      body: JSON.stringify({ branch, create }),
    }),

  projectWorktrees: (id: string) =>
    request<WorktreesListResponse>(`/projects/${encodeURIComponent(id)}/worktrees`),
  createWorktree: (id: string, body: { branch: string; create_branch?: boolean; start?: boolean }) =>
    request<{ worktree: WorktreePreviewView; job?: JobView }>(`/projects/${encodeURIComponent(id)}/worktrees`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  deleteWorktree: (id: string, slug: string) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/worktrees/${encodeURIComponent(slug)}`, {
      method: "DELETE",
    }),

  projectOpenAPI: (id: string, probeLive = false) =>
    request<OpenAPIDiscovery>(`/projects/${encodeURIComponent(id)}/openapi${probeLive ? "?probe_live=1" : ""}`),

  projectBundleExportUrl: (id: string, includeDb = true) =>
    `/api/v2/projects/${encodeURIComponent(id)}/bundle?include_db=${includeDb ? "1" : "0"}`,
  importProjectBundle: async (
    id: string,
    file: File,
    opts?: {
      dry_run?: boolean;
      restore_config?: boolean;
      restore_env_example?: boolean;
      restore_requests?: boolean;
      restore_schedules?: boolean;
      restore_db?: boolean;
    },
  ) => {
    const p = new URLSearchParams();
    if (opts?.dry_run) p.set("dry_run", "1");
    if (opts?.restore_config !== undefined) p.set("restore_config", opts.restore_config ? "1" : "0");
    if (opts?.restore_env_example !== undefined) p.set("restore_env_example", opts.restore_env_example ? "1" : "0");
    if (opts?.restore_requests !== undefined) p.set("restore_requests", opts.restore_requests ? "1" : "0");
    if (opts?.restore_schedules !== undefined) p.set("restore_schedules", opts.restore_schedules ? "1" : "0");
    if (opts?.restore_db !== undefined) p.set("restore_db", opts.restore_db ? "1" : "0");
    const fd = new FormData();
    fd.append("file", file);
    const res = await fetch(`/api/v2/projects/${encodeURIComponent(id)}/bundle/import?${p}`, {
      method: "POST",
      headers: { "X-SLD-Request": "1" },
      body: fd,
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new ApiError(body.error || res.statusText, res.status);
    return body as BundleImportResult;
  },

  profiles: () => request<{ profiles: WorkspaceProfile[]; active_id?: string }>("/profiles"),
  saveProfile: (body: {
    id?: string;
    name: string;
    description?: string;
    projects?: string[];
    plugins?: string[];
    stop_others?: boolean;
    capture_running?: boolean;
  }) => request<WorkspaceProfile>("/profiles", { method: "POST", body: JSON.stringify(body) }),
  deleteProfile: (id: string) =>
    request<{ deleted: boolean; id: string }>(`/profiles/${encodeURIComponent(id)}`, { method: "DELETE" }),
  activateProfile: (id: string, stopOthers?: boolean) =>
    request<JobView>(`/profiles/${encodeURIComponent(id)}/activate`, {
      method: "POST",
      body: JSON.stringify(stopOthers === undefined ? {} : { stop_others: stopOthers }),
    }),

  alerts: () => request<{ alerts: AlertItem[]; unread: number }>("/alerts"),
  markAlertsRead: (id?: string) =>
    request<{ alerts: AlertItem[]; unread: number }>("/alerts/read", {
      method: "POST",
      body: JSON.stringify(id ? { id } : {}),
    }),
  clearAlerts: () => request<{ alerts: AlertItem[]; unread: number }>("/alerts", { method: "DELETE" }),

  doctorFix: (action: string) =>
    request<{
      ok: boolean;
      error?: string;
      steps: string[];
      checks: { name: string; status: "pass" | "fail" | "warn"; message: string; fixable?: boolean; fix_action?: string }[];
    }>("/doctor/fix", { method: "POST", body: JSON.stringify({ action }) }),
  doctorDiagnosticsUrl: () => "/api/v2/doctor/diagnostics?download=1",

  /** Requests captured on Share tunnels with capture on (newest first, memory only). */
  xrayCaptures: (site?: string) =>
    request<ShareCapture[]>(`/xray/captures${site ? `?site=${encodeURIComponent(site)}` : ""}`),
  clearXrayCaptures: (site?: string) =>
    request<{ success: boolean }>(`/xray/captures${site ? `?site=${encodeURIComponent(site)}` : ""}`, {
      method: "DELETE",
    }),
  dumps: (project?: string) =>
    request<DumpsListResponse>(`/dumps${project ? `?project=${encodeURIComponent(project)}` : ""}`),
  sendTestDump: (body: { project?: string; label?: string; color?: string; file?: string; line?: number; value: unknown }) =>
    request<DumpEntry>("/dumps", { method: "POST", body: JSON.stringify(body) }),
  clearDumps: (project?: string) =>
    request<{ success: boolean }>(`/dumps${project ? `?project=${encodeURIComponent(project)}` : ""}`, {
      method: "DELETE",
    }),
  releaseRayLock: (hash: string, stop_execution = false) =>
    request<{ ok: boolean; released: boolean; hash: string; stop_execution: boolean }>(
      `/dumps/locks/${encodeURIComponent(hash)}/release`,
      { method: "POST", body: JSON.stringify({ stop_execution }) },
    ),

  mailSummary: () => request<MailSummary>("/mail/summary"),
  mailMessages: (opts?: { limit?: number; start?: number; query?: string }) => {
    const params = new URLSearchParams();
    if (opts?.limit) params.set("limit", String(opts.limit));
    if (opts?.start) params.set("start", String(opts.start));
    if (opts?.query) params.set("query", opts.query);
    const qs = params.toString();
    return request<MailListResponse>(`/mail/messages${qs ? `?${qs}` : ""}`);
  },
  mailMessage: (id: string) => request<MailMessageDetail>(`/mail/messages/${encodeURIComponent(id)}`),
  mailRaw: async (id: string) => {
    const res = await fetch(`/api/v2/mail/messages/${encodeURIComponent(id)}/raw`);
    if (!res.ok) throw new ApiError(res.statusText, res.status);
    return res.text();
  },
  mailAttachmentUrl: (id: string, partId: string) =>
    `/api/v2/mail/messages/${encodeURIComponent(id)}/attachment/${encodeURIComponent(partId)}`,
  /** Without ids, marks every message (the server needs an explicit "all"). */
  mailSetRead: (read: boolean, ids?: string[]) =>
    request<{ success: boolean }>("/mail/read", {
      method: "PUT",
      body: JSON.stringify(ids ? { ids, read } : { all: true, read }),
    }),
  /** Without ids, clears the whole inbox (the server needs an explicit "all"). */
  mailDelete: (ids?: string[]) =>
    request<{ success: boolean }>("/mail/messages", {
      method: "DELETE",
      body: JSON.stringify(ids ? { ids } : { all: true }),
    }),

  projectRuntime: (id: string) =>
    request<ProjectRuntimeInfo>(`/projects/${encodeURIComponent(id)}/runtime`),
  setProjectRuntime: (
    id: string,
    body: {
      app: string;
      version?: string;
      xdebug?: boolean;
      debug_mode?: "off" | "debug" | "profile";
      debug_port?: number;
      memory?: string;
      cpus?: number;
      php_ini?: Record<string, string>;
      php_extensions?: string[];
    },
  ) =>
    request<{ apps: AppRuntimeView[]; job?: JobView }>(`/projects/${encodeURIComponent(id)}/runtime`, {
      method: "PUT",
      body: JSON.stringify(body),
    }),
  profileArtifactDownloadUrl: (id: string, name: string) =>
    `/api/v2/projects/${encodeURIComponent(id)}/profile-files/${encodeURIComponent(name)}`,
  deleteProfileArtifact: (id: string, name: string) =>
    request<{ deleted: string }>(`/projects/${encodeURIComponent(id)}/profile-files/${encodeURIComponent(name)}`, {
      method: "DELETE",
    }),

  blueprints: () => request<Blueprint[]>("/blueprints"),
  createBlueprint: (body: { project_id: string; name?: string; description?: string }) =>
    request<Blueprint>("/blueprints", { method: "POST", body: JSON.stringify(body) }),
  deleteBlueprint: (id: string) =>
    request<{ deleted: string }>(`/blueprints/${encodeURIComponent(id)}`, { method: "DELETE" }),
  checklist: (id: string) =>
    request<ProjectChecklist>(`/projects/${encodeURIComponent(id)}/checklist`),

  projectWorkers: (id: string) =>
    request<ProjectWorkersInfo>(`/projects/${encodeURIComponent(id)}/workers`),
  saveWorker: (
    id: string,
    body: { name: string; app?: string; command: string; description?: string; autostart?: boolean },
  ) =>
    request<{ success: boolean; worker?: string; job?: JobView }>(
      `/projects/${encodeURIComponent(id)}/workers`,
      { method: "PUT", body: JSON.stringify(body) },
    ),
  deleteWorker: (id: string, name: string) =>
    request<{ success: boolean; deleted?: string; job?: JobView }>(
      `/projects/${encodeURIComponent(id)}/workers/${encodeURIComponent(name)}`,
      { method: "DELETE" },
    ),

  // Tier 10: Team Onboarding Manifest (sld.team.yaml)
  teamManifest: () =>
    request<{ filename: string; yaml: string; manifest: TeamManifest }>("/team/manifest"),
  teamManifestDownloadUrl: () => "/api/v2/team/manifest?format=yaml",
  validateTeamManifest: (yaml: string) =>
    request<TeamValidateResponse>("/team/validate", {
      method: "POST",
      body: JSON.stringify({ yaml }),
    }),
  applyTeamManifest: (body: {
    yaml: string;
    dry_run?: boolean;
    install_plugins?: boolean;
    clone_missing?: boolean;
    apply_env_defaults?: boolean;
    apply_autostart?: boolean;
    vault_passphrase?: string;
    unseal_vaults?: boolean;
  }) =>
    request<TeamApplyResponse>("/team/apply", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  // Tier 10: Failed Jobs & Dead-Letter Queue (DLQ) Viewer
  projectFailedJobs: (id: string, opts?: { source?: string; q?: string; limit?: number }) => {
    const p = new URLSearchParams();
    if (opts?.source && opts.source !== "all") p.set("source", opts.source);
    if (opts?.q) p.set("q", opts.q);
    if (opts?.limit) p.set("limit", String(opts.limit));
    const qs = p.toString();
    return request<FailedJobsResponse>(`/projects/${encodeURIComponent(id)}/failed-jobs${qs ? `?${qs}` : ""}`);
  },
  retryFailedJob: (
    id: string,
    body: { source: string; source_ref?: string; id?: string; uuid?: string; all?: boolean },
  ) =>
    request<{ ok: boolean; output?: string; requeued?: string }>(
      `/projects/${encodeURIComponent(id)}/failed-jobs/retry`,
      { method: "POST", body: JSON.stringify(body) },
    ),
  forgetFailedJob: (
    id: string,
    body: { source: string; source_ref?: string; id?: string; uuid?: string },
  ) =>
    request<{ ok: boolean }>(`/projects/${encodeURIComponent(id)}/failed-jobs/forget`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  flushFailedJobs: (id: string, body: { source: string; source_ref?: string }) =>
    request<{ ok: boolean }>(`/projects/${encodeURIComponent(id)}/failed-jobs/flush`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  // Phase P1: Local MCP Server config
  mcpConfig: () => request<MCPConfigResponse>("/mcp/config"),

  // Phase P1: OpenTelemetry Local Trace Collector
  otelTraces: (opts?: { service?: string; limit?: number }) => {
    const p = new URLSearchParams();
    if (opts?.service) p.set("service", opts.service);
    if (opts?.limit) p.set("limit", String(opts.limit));
    const qs = p.toString();
    return request<OtelTracesResponse>(`/otel/traces${qs ? `?${qs}` : ""}`);
  },
  clearOtelTraces: () => request<{ ok: boolean }>("/otel/traces", { method: "DELETE" }),
  sampleOtelTrace: () => request<{ ok: boolean; trace_id: string }>("/otel/sample", { method: "POST" }),

  // Phase P1: SQL Query & N+1 Profiler
  projectSQLProfile: (id: string) =>
    request<SQLProfileResponse>(`/projects/${encodeURIComponent(id)}/sql-profiler`),
  toggleProjectSQLCapture: (id: string, enabled: boolean) =>
    request<{ ok: boolean; general_log_on?: boolean; message?: string }>(
      `/projects/${encodeURIComponent(id)}/sql-profiler/toggle`,
      { method: "POST", body: JSON.stringify({ enabled }) },
    ),
  resetProjectSQLProfile: (id: string) =>
    request<{ ok: boolean }>(`/projects/${encodeURIComponent(id)}/sql-profiler/reset`, { method: "POST" }),
  explainProjectSQL: (id: string, sql: string) =>
    request<{ engine: string; database: string; plan: string }>(
      `/projects/${encodeURIComponent(id)}/sql-profiler/explain`,
      { method: "POST", body: JSON.stringify({ sql }) },
    ),

  // Phase P2: Full-Stack Time-Travel Snapshots
  projectSnapshots: (id: string) =>
    request<{ project_id: string; snapshots: TimeTravelSnapshot[] }>(
      `/projects/${encodeURIComponent(id)}/snapshots`,
    ),
  createProjectSnapshot: (
    id: string,
    body?: {
      label?: string;
      include_db?: boolean;
      include_redis?: boolean;
      include_storage?: boolean;
      include_env?: boolean;
    },
  ) =>
    request<TimeTravelSnapshot>(`/projects/${encodeURIComponent(id)}/snapshots`, {
      method: "POST",
      body: JSON.stringify(body || {}),
    }),
  restoreProjectSnapshot: (
    id: string,
    snapId: string,
    body?: {
      restore_db?: boolean;
      restore_redis?: boolean;
      restore_storage?: boolean;
      restore_env?: boolean;
    },
  ) =>
    request<{ ok: boolean; snapshot: string; restored: string[]; warnings?: string[] }>(
      `/projects/${encodeURIComponent(id)}/snapshots/${encodeURIComponent(snapId)}/restore`,
      { method: "POST", body: JSON.stringify(body || {}) },
    ),
  deleteProjectSnapshot: (id: string, snapId: string) =>
    request<{ deleted: string }>(
      `/projects/${encodeURIComponent(id)}/snapshots/${encodeURIComponent(snapId)}`,
      { method: "DELETE" },
    ),

  // Phase P2: Shareable Bug-Report Bundles
  projectBugReportUrl: (id: string, format: "html" | "json" = "html", download = true) =>
    `/api/v2/projects/${encodeURIComponent(id)}/bug-report?format=${format}${download ? "&download=1" : ""}`,

  // Phase P3: Encrypted Team Env Vault (.sld/vault.enc)
  vaultKeygen: () => request<{ key: string }>("/vault/keygen", { method: "POST" }),
  projectVault: (id: string) => request<EnvVaultStatus>(`/projects/${encodeURIComponent(id)}/vault`),
  sealProjectVault: (
    id: string,
    body: { passphrase: string; keys?: string[]; secrets?: Record<string, string>; include_all?: boolean },
  ) =>
    request<EnvVaultStatus>(`/projects/${encodeURIComponent(id)}/vault/seal`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  unsealProjectVault: (
    id: string,
    body: { passphrase: string; apply?: boolean; overwrite?: boolean; reveal?: boolean },
  ) =>
    request<EnvVaultUnsealResponse>(`/projects/${encodeURIComponent(id)}/vault/unseal`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  deleteProjectVault: (id: string) =>
    request<{ deleted: boolean }>(`/projects/${encodeURIComponent(id)}/vault`, { method: "DELETE" }),

  // Phase P3: Staging-to-Local Anonymized DB Pull
  previewStagingDBPull: (id: string, dsn: string) =>
    request<DBPullPreviewResponse>(`/projects/${encodeURIComponent(id)}/db/pull/preview`, {
      method: "POST",
      body: JSON.stringify({ dsn }),
    }),
  executeStagingDBPull: (
    id: string,
    body: {
      dsn: string;
      container?: string;
      database?: string;
      max_rows_per_table?: number;
      truncate_first?: boolean;
      take_checkpoint?: boolean;
      create_schema?: boolean;
      exclude_tables?: string[];
      rules?: Record<string, Record<string, string>>;
    },
  ) =>
    request<JobView>(`/projects/${encodeURIComponent(id)}/db/pull`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  // Phase P4: Live Service Dependency Topology, Security Radar, and Desktop Launcher
  topology: () => request<TopologyResponse>("/topology"),
  securityRadar: (opts?: { project?: string; online?: boolean }) => {
    const p = new URLSearchParams();
    if (opts?.project) p.set("project", opts.project);
    if (opts?.online) p.set("online", "1");
    const qs = p.toString();
    return request<SecurityRadarResponse>(`/security/radar${qs ? `?${qs}` : ""}`);
  },
  launcher: () => request<LauncherResponse>("/launcher"),

  // Phase P5: DB Studio Pro (Staged Diff Commit, Schema Diff, SQLite, Saved Queries), Structured App Logs, REPL
  savedSQLQueries: (project?: string) =>
    request<{ queries: SavedSQLQuery[] }>(`/db/saved-queries${project ? `?project=${encodeURIComponent(project)}` : ""}`),
  saveSQLQuery: (body: Omit<SavedSQLQuery, "id" | "updated_at"> & { id?: string }) =>
    request<SavedSQLQuery>("/db/saved-queries", { method: "POST", body: JSON.stringify(body) }),
  deleteSavedSQLQuery: (id: string) =>
    request<{ deleted: boolean; id: string }>(`/db/saved-queries/${encodeURIComponent(id)}`, { method: "DELETE" }),
  dbCommitEdits: (
    id: string,
    body: {
      container?: string;
      database?: string;
      engine?: string;
      preview?: boolean;
      read_only?: boolean;
      operations: StagedEditOp[];
    },
  ) =>
    request<{
      preview?: boolean;
      committed?: boolean;
      engine: string;
      database?: string;
      statements: string[];
      transaction_sql: string;
      operation_count: number;
    }>(`/projects/${encodeURIComponent(id)}/db/commit-edits`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  dbSchemaDiff: (id: string, body: { container?: string; source_db: string; target_db: string }) =>
    request<SchemaDiffResult>(`/projects/${encodeURIComponent(id)}/db/schema-diff`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  dbSqliteFiles: (id: string) =>
    request<{ sqlite_available: boolean; files: SQLiteFileInfo[] }>(`/projects/${encodeURIComponent(id)}/db/sqlite`),
  dbSqliteQuery: (id: string, body: { path: string; sql: string; read_only?: boolean }) =>
    request<{ columns: string[]; rows: Record<string, unknown>[]; row_count: number; duration_ms: number }>(
      `/projects/${encodeURIComponent(id)}/db/sqlite/query`,
      { method: "POST", body: JSON.stringify(body) },
    ),

  projectAppLogs: (id: string, opts?: { file?: string; level?: string; limit?: number }) => {
    const p = new URLSearchParams();
    if (opts?.file) p.set("file", opts.file);
    if (opts?.level) p.set("level", opts.level);
    if (opts?.limit) p.set("limit", String(opts.limit));
    const qs = p.toString();
    return request<StructuredAppLogsResponse>(`/projects/${encodeURIComponent(id)}/app-logs${qs ? `?${qs}` : ""}`);
  },
  truncateProjectAppLog: (id: string, file: string) =>
    request<{ truncated: boolean; file: string }>(
      `/projects/${encodeURIComponent(id)}/app-logs?file=${encodeURIComponent(file)}`,
      { method: "DELETE" },
    ),

  replEval: (id: string, body: { app?: string; mode: string; code: string }) =>
    request<ReplEvalResult>(`/projects/${encodeURIComponent(id)}/repl/eval`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  replSnippets: (id: string) =>
    request<{ snippets: ReplSnippet[] }>(`/projects/${encodeURIComponent(id)}/repl/snippets`),
  saveReplSnippet: (id: string, body: { id?: string; name: string; mode: string; code: string }) =>
    request<ReplSnippet>(`/projects/${encodeURIComponent(id)}/repl/snippets`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  deleteReplSnippet: (id: string, sid: string) =>
    request<{ deleted: boolean; id: string }>(
      `/projects/${encodeURIComponent(id)}/repl/snippets/${encodeURIComponent(sid)}`,
      { method: "DELETE" },
    ),

  shellSuggestions: (id: string, container?: string) => {
    const q = container ? `?container=${encodeURIComponent(container)}` : "";
    return request<ShellSuggestionsResponse>(
      `/projects/${encodeURIComponent(id)}/shell/suggestions${q}`,
    );
  },

  /** Streams a job's output; returns a function that stops listening. */
  followJob(
    id: string,
    onOutput: (text: string) => void,
    onDone: (job: JobView) => void,
    onProgress?: (progress: JobProgress | null) => void,
  ): () => void {
    const source = new EventSource(`/api/v2/jobs/${encodeURIComponent(id)}/events`);
    source.addEventListener("output", (e) => onOutput(JSON.parse((e as MessageEvent).data)));
    source.addEventListener("progress", (e) => onProgress?.(JSON.parse((e as MessageEvent).data)));
    source.addEventListener("done", (e) => {
      onDone(JSON.parse((e as MessageEvent).data));
      source.close();
    });
    source.onerror = () => {
      // The stream ends after "done"; on other errors fall back to one fetch.
      if (source.readyState === EventSource.CLOSED) return;
      source.close();
      v2.job(id).then((job) => {
        if (job.output) onOutput(job.output);
        if (job.status !== "running") onDone(job);
      }).catch(() => undefined);
    };
    return () => source.close();
  },

  /** Fetches (and with follow, streams) logs of a project container. */
  async logs(
    id: string,
    opts: { target?: string; tail?: number; follow?: boolean; signal?: AbortSignal },
    onChunk: (text: string) => void,
  ): Promise<string | null> {
    const params = new URLSearchParams();
    if (opts.target) params.set("target", opts.target);
    params.set("tail", String(opts.tail ?? 300));
    if (opts.follow) params.set("follow", "1");
    const res = await fetch(`/api/v2/projects/${encodeURIComponent(id)}/logs?${params}`, { signal: opts.signal });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(body.error || res.statusText, res.status);
    }
    const container = res.headers.get("X-SLD-Container");
    const reader = res.body?.getReader();
    if (!reader) return container;
    const decoder = new TextDecoder();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      onChunk(decoder.decode(value, { stream: true }));
    }
    return container;
  },
};

export interface TeamManifestProject {
  name: string;
  folder: string;
  repo?: string;
  branch?: string;
  autostart?: boolean;
  env_profile?: string;
  env_defaults?: Record<string, string>;
}

export interface TeamManifest {
  version: number;
  name?: string;
  description?: string;
  tld?: string;
  plugins?: string[];
  projects?: TeamManifestProject[];
}

export interface TeamPluginPlan {
  id: string;
  status: "running" | "stopped" | "missing" | "unknown";
  action: "none" | "start" | "install" | "warn";
  detail: string;
}

export interface TeamProjectPlan {
  name: string;
  folder: string;
  project_id?: string;
  repo?: string;
  branch?: string;
  status: "ready" | "needs_setup" | "missing_clone" | "missing_no_repo";
  action: "none" | "setup" | "clone" | "manual";
  missing_env_keys?: string[];
  detail: string;
}

export interface TeamValidateResponse {
  valid: boolean;
  errors?: string[];
  warnings?: string[];
  manifest?: TeamManifest;
  tld?: { desired: string; current: string; match: boolean };
  plugins: TeamPluginPlan[];
  projects: TeamProjectPlan[];
  summary: { ready: number; actions_needed: number; warnings: number };
}

export interface TeamApplyStep {
  kind: string;
  target: string;
  status: "applied" | "skipped" | "failed" | "dry_run";
  detail: string;
}

export interface TeamApplyResponse {
  dry_run: boolean;
  applied: number;
  skipped: number;
  failed: number;
  steps: TeamApplyStep[];
}

export interface FailedJobSource {
  kind: "sql" | "redis" | "rabbitmq";
  ref: string;
  label: string;
  count: number;
  can_retry: boolean;
  can_forget: boolean;
  can_flush: boolean;
  error?: string;
}

export interface FailedJobItem {
  id: string;
  uuid?: string;
  source: "sql" | "redis" | "rabbitmq";
  source_ref: string;
  connection?: string;
  queue: string;
  job_name: string;
  payload: string;
  exception?: string;
  failed_at?: string;
  can_retry: boolean;
  can_forget: boolean;
}

export interface FailedJobsResponse {
  project_id: string;
  has_artisan: boolean;
  sources: FailedJobSource[];
  jobs: FailedJobItem[];
  total: number;
}

export interface MCPToolDef {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
}

export interface MCPConfigResponse {
  protocol_version: string;
  http_url: string;
  container_name: string;
  tools: MCPToolDef[];
  resources: { uri: string; name: string; description: string; mimeType: string }[];
  configs: {
    http: string;
    stdio_docker: string;
    stdio_host: string;
  };
}

export interface OtelSpanEvent {
  name: string;
  time_ms: number;
  attributes?: Record<string, string>;
}

export interface OtelSpan {
  trace_id: string;
  span_id: string;
  parent_span_id?: string;
  service: string;
  name: string;
  kind?: string;
  start_nano: number;
  end_nano: number;
  duration_ms: number;
  status: "ok" | "error" | "unset";
  status_message?: string;
  db_system?: string;
  db_statement?: string;
  attributes?: Record<string, string>;
  events?: OtelSpanEvent[];
}

export interface OtelTrace {
  trace_id: string;
  root_name: string;
  root_service: string;
  services: string[];
  started_at: string;
  start_nano: number;
  duration_ms: number;
  span_count: number;
  error_count: number;
  sql_count: number;
  spans: OtelSpan[];
}

export interface OtelTracesResponse {
  traces: OtelTrace[];
  services: string[];
  total_traces: number;
  total_spans: number;
  otel_key: string;
  ingest_url: string;
}

export interface SQLDigestEntry {
  fingerprint: string;
  example_query?: string;
  count: number;
  total_ms: number;
  avg_ms: number;
  max_ms: number;
  rows_examined: number;
  no_index_used: number;
  source: string;
  is_slow?: boolean;
}

export interface SQLNPlusOneAlert {
  fingerprint: string;
  sample_query: string;
  count: number;
  total_ms: number;
  severity: "high" | "medium";
  window_label: string;
  suggestion: string;
}

export interface SQLIndexHint {
  target: string;
  detail: string;
  source: string;
  suggestion: string;
}

export interface SQLProfileResponse {
  project_id: string;
  container?: string;
  engine?: string;
  database?: string;
  available: boolean;
  general_log_on: boolean;
  summary: {
    unique_fingerprints: number;
    total_executions: number;
    slow_queries: number;
    n_plus_one_count: number;
    no_index_queries: number;
    slowest_avg_ms: number;
  };
  digests: SQLDigestEntry[];
  n_plus_one: SQLNPlusOneAlert[];
  index_hints: SQLIndexHint[];
  note?: string;
}

export interface TimeTravelSnapshot {
  id: string;
  project_id: string;
  label: string;
  created_at: string;
  size_bytes: number;
  has_env: boolean;
  has_config: boolean;
  has_db: boolean;
  db_container?: string;
  db_engine?: string;
  db_name?: string;
  has_redis: boolean;
  redis_container?: string;
  redis_shared?: boolean;
  redis_keys?: number;
  has_storage: boolean;
  storage_instance?: string;
  storage_bucket?: string;
  storage_objects?: number;
}

export interface EnvVaultStatus {
  exists: boolean;
  path: string;
  cipher?: string;
  kdf?: string;
  iterations?: number;
  key_count: number;
  key_names: string[];
  updated_at?: string;
}

export interface EnvVaultPreviewEntry {
  key: string;
  present_in_env: boolean;
  differs: boolean;
  masked_value: string;
  value?: string;
}

export interface EnvVaultUnsealResponse {
  ok: boolean;
  applied: boolean;
  key_count: number;
  added?: number;
  updated?: number;
  skipped?: number;
  entries?: EnvVaultPreviewEntry[];
}

export interface DBPullColumnRule {
  name: string;
  data_type: string;
  nullable: boolean;
  strategy: string;
  auto_reason?: string;
}

export interface DBPullTablePreview {
  name: string;
  approx_rows: number;
  columns: DBPullColumnRule[];
  pii_count: number;
}

export interface DBPullPreviewResponse {
  engine: string;
  source_host: string;
  source_db: string;
  tables: DBPullTablePreview[];
  total_tables: number;
  total_pii_columns: number;
  local_target?: {
    container: string;
    engine: string;
    database: string;
    state: string;
  };
  strategies: string[];
}

export interface TopologyNode {
  id: string;
  kind: "edge" | "app" | "worker" | "database" | "cache" | "mail" | "storage" | "plugin";
  layer: number;
  label: string;
  subtitle?: string;
  project_id?: string;
  project_name?: string;
  status: string;
  runtime?: string;
  domain?: string;
  url?: string;
  tls?: boolean;
  debug_mode?: string;
  chaos?: boolean;
  container?: string;
  cpu_percent?: number;
  mem_mb?: number;
}

export interface TopologyEdge {
  id: string;
  source: string;
  target: string;
  label?: string;
  kind: "http" | "db" | "cache" | "mail" | "storage" | "service" | "otel";
  animated?: boolean;
}

export interface TopologyResponse {
  nodes: TopologyNode[];
  edges: TopologyEdge[];
  summary: {
    total_nodes: number;
    running_nodes: number;
    total_edges: number;
    projects: number;
    shared_services: number;
    otel_edges: number;
  };
}

export interface SecurityFinding {
  id: string;
  severity: "critical" | "high" | "medium" | "low" | "info";
  category: "secrets" | "container" | "dependencies" | "runtime" | "git";
  project_id?: string;
  project_name?: string;
  target: string;
  title: string;
  detail: string;
  remediation: string;
  cve?: string;
}

export interface SecurityRadarResponse {
  scanned_at: string;
  online_cve: boolean;
  osv_warning?: string;
  summary: {
    score: number;
    critical: number;
    high: number;
    medium: number;
    low: number;
    info: number;
    projects_scanned: number;
    packages_scanned: number;
    containers_scanned: number;
  };
  findings: SecurityFinding[];
}

export interface LauncherResponse {
  version: string;
  tld: string;
  running_count: number;
  total_projects: number;
  projects: {
    id: string;
    name: string;
    status: string;
    domain?: string;
    primary_url?: string;
    tls?: boolean;
    git_branch?: string;
    configured: boolean;
  }[];
  quick_links: { label: string; path: string }[];
}

export interface SavedSQLQuery {
  id: string;
  name: string;
  project?: string;
  database?: string;
  engine?: string;
  sql: string;
  description?: string;
  updated_at: string;
}

export interface StagedEditOp {
  op: "update" | "insert" | "delete";
  table: string;
  set?: Record<string, unknown>;
  where?: Record<string, unknown>;
  values?: Record<string, unknown>;
}

export interface SchemaDiffResult {
  engine: string;
  source_db: string;
  target_db: string;
  added_tables: string[];
  removed_tables: string[];
  column_diffs: {
    table: string;
    column: string;
    kind: "added" | "removed" | "modified";
    sql: string;
  }[];
  migration_sql: string;
  in_sync: boolean;
}

export interface SQLiteFileInfo {
  path: string;
  size: number;
  mod_time: string;
  tables: string[];
}

export interface StructuredLogEntry {
  id: string;
  timestamp?: string;
  channel?: string;
  level: "error" | "warning" | "info" | "debug";
  message: string;
  exception?: string;
  file?: string;
  line?: number;
  workspace_file?: string;
  host_file?: string;
  stack_frames?: {
    index: number;
    file: string;
    line?: number;
    call?: string;
    workspace_file?: string;
    host_file?: string;
  }[];
  raw?: string;
}

export interface StructuredAppLogsResponse {
  files: { path: string; size: number; updated_at: string }[];
  selected_file: string;
  truncated?: boolean;
  counts: { error: number; warning: number; info: number; debug: number };
  entries: StructuredLogEntry[];
}

export interface ReplEvalResult {
  container: string;
  mode: string;
  exit_code: number;
  stdout: string;
  stderr: string;
  duration_ms: number;
}

export interface ReplSnippet {
  id: string;
  project: string;
  name: string;
  mode: string;
  code: string;
  updated_at: string;
}

export interface ShellSuggestion {
  command: string;
  label: string;
  description: string;
  category: string;
  insert_only?: boolean;
}

export interface ShellSuggestionsResponse {
  project: string;
  container: string;
  service: string;
  suggestions: ShellSuggestion[];
}
