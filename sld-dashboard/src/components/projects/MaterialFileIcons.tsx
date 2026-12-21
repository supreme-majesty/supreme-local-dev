import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * VS Code Material Icon Theme-inspired crisp 16x16 SVG icons for files and folders.
 * Zero external network calls — renders instantaneously for all project trees, tabs, and search results.
 */

interface FolderPalette {
  body: string;
  tab: string;
  badge?: string;
  accent?: string;
}

const FOLDER_PALETTES: Record<string, FolderPalette> = {
  src: { body: "#4CAF50", tab: "#388E3C", accent: "#E8F5E9" },
  app: { body: "#EF5350", tab: "#C62828", accent: "#FFEBEE" },
  components: { body: "#26C6DA", tab: "#0097A7", accent: "#E0F7FA" },
  views: { body: "#FF7043", tab: "#D84315", accent: "#FBE9E7" },
  pages: { body: "#42A5F5", tab: "#1976D2", accent: "#E3F2FD" },
  resources: { body: "#EC407A", tab: "#C2185B", accent: "#FCE4EC" },
  templates: { body: "#FF7043", tab: "#D84315", accent: "#FBE9E7" },
  layouts: { body: "#26C6DA", tab: "#0097A7", accent: "#E0F7FA" },
  public: { body: "#29B6F6", tab: "#0288D1", accent: "#E1F5FE" },
  static: { body: "#29B6F6", tab: "#0288D1", accent: "#E1F5FE" },
  assets: { body: "#AB47BC", tab: "#7B1FA2", accent: "#F3E5F5" },
  images: { body: "#26A69A", tab: "#00796B", accent: "#E0F2F1" },
  img: { body: "#26A69A", tab: "#00796B", accent: "#E0F2F1" },
  media: { body: "#AB47BC", tab: "#7B1FA2", accent: "#F3E5F5" },
  icons: { body: "#26A69A", tab: "#00796B", accent: "#E0F2F1" },
  config: { body: "#26A69A", tab: "#00796B", accent: "#E0F2F1" },
  ".sld": { body: "#3B82F6", tab: "#1D4ED8", accent: "#DBEAFE" },
  ".vscode": { body: "#29B6F6", tab: "#0277BD", accent: "#E1F5FE" },
  ".github": { body: "#78909C", tab: "#455A64", accent: "#ECEFF1" },
  ".git": { body: "#F14E32", tab: "#BF360C", accent: "#FBE9E7" },
  docker: { body: "#2496ED", tab: "#1565C0", accent: "#E3F2FD" },
  ".docker": { body: "#2496ED", tab: "#1565C0", accent: "#E3F2FD" },
  database: { body: "#FFCA28", tab: "#F57F17", accent: "#FFF8E1" },
  db: { body: "#FFCA28", tab: "#F57F17", accent: "#FFF8E1" },
  migrations: { body: "#FFA726", tab: "#E65100", accent: "#FFF3E0" },
  seeders: { body: "#66BB6A", tab: "#2E7D32", accent: "#E8F5E9" },
  seeds: { body: "#66BB6A", tab: "#2E7D32", accent: "#E8F5E9" },
  factories: { body: "#FFA726", tab: "#E65100", accent: "#FFF3E0" },
  routes: { body: "#66BB6A", tab: "#2E7D32", accent: "#E8F5E9" },
  api: { body: "#42A5F5", tab: "#1565C0", accent: "#E3F2FD" },
  controllers: { body: "#FFCA28", tab: "#F57F17", accent: "#FFF8E1" },
  http: { body: "#42A5F5", tab: "#1565C0", accent: "#E3F2FD" },
  models: { body: "#EF5350", tab: "#C62828", accent: "#FFEBEE" },
  entities: { body: "#EF5350", tab: "#C62828", accent: "#FFEBEE" },
  services: { body: "#7E57C2", tab: "#512DA8", accent: "#EDE7F6" },
  hooks: { body: "#7E57C2", tab: "#512DA8", accent: "#EDE7F6" },
  stores: { body: "#EC407A", tab: "#AD1457", accent: "#FCE4EC" },
  lib: { body: "#8BC34A", tab: "#558B2F", accent: "#F1F8E9" },
  pkg: { body: "#00ACC1", tab: "#006064", accent: "#E0F7FA" },
  internal: { body: "#5C6BC0", tab: "#303F9F", accent: "#E8EAF6" },
  cmd: { body: "#5C6BC0", tab: "#303F9F", accent: "#E8EAF6" },
  utils: { body: "#8BC34A", tab: "#558B2F", accent: "#F1F8E9" },
  helpers: { body: "#8BC34A", tab: "#558B2F", accent: "#F1F8E9" },
  tests: { body: "#26A69A", tab: "#00695C", accent: "#E0F2F1" },
  test: { body: "#26A69A", tab: "#00695C", accent: "#E0F2F1" },
  spec: { body: "#26A69A", tab: "#00695C", accent: "#E0F2F1" },
  __tests__: { body: "#26A69A", tab: "#00695C", accent: "#E0F2F1" },
  styles: { body: "#42A5F5", tab: "#1565C0", accent: "#E3F2FD" },
  css: { body: "#42A5F5", tab: "#1565C0", accent: "#E3F2FD" },
  scss: { body: "#EC407A", tab: "#AD1457", accent: "#FCE4EC" },
  scripts: { body: "#78909C", tab: "#455A64", accent: "#ECEFF1" },
  script: { body: "#78909C", tab: "#455A64", accent: "#ECEFF1" },
  bin: { body: "#78909C", tab: "#455A64", accent: "#ECEFF1" },
  node_modules: { body: "#8D6E63", tab: "#5D4037", accent: "#EFEBE9" },
  vendor: { body: "#8D6E63", tab: "#5D4037", accent: "#EFEBE9" },
  dist: { body: "#FF8A65", tab: "#D84315", accent: "#FBE9E7" },
  build: { body: "#FF8A65", tab: "#D84315", accent: "#FBE9E7" },
  storage: { body: "#78909C", tab: "#455A64", accent: "#ECEFF1" },
  logs: { body: "#90A4AE", tab: "#546E7A", accent: "#ECEFF1" },
  log: { body: "#90A4AE", tab: "#546E7A", accent: "#ECEFF1" },
  tmp: { body: "#90A4AE", tab: "#546E7A", accent: "#ECEFF1" },
  docs: { body: "#42A5F5", tab: "#1976D2", accent: "#E3F2FD" },
};

const DEFAULT_FOLDER: FolderPalette = {
  body: "#90A4AE",
  tab: "#607D8B",
};

export function MaterialFolderIcon({
  name,
  open = false,
  size = 15,
  className,
}: {
  name: string;
  open?: boolean;
  size?: number;
  className?: string;
}) {
  const pal = FOLDER_PALETTES[name.toLowerCase()] ?? DEFAULT_FOLDER;
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      className={cn("shrink-0", className)}
      aria-hidden="true"
    >
      {open ? (
        <>
          <path
            d="M3 6a2 2 0 0 1 2-2h4.6a2 2 0 0 1 1.4.58L12.4 6H19a2 2 0 0 1 2 2v1H3V6Z"
            fill={pal.tab}
          />
          <path
            d="M2.2 10.2A1.5 1.5 0 0 1 3.68 8.5h16.64a1.5 1.5 0 0 1 1.48 1.75l-1.35 8A2 2 0 0 1 18.48 20H5.52a2 2 0 0 1-1.97-1.75l-1.35-8Z"
            fill={pal.body}
          />
        </>
      ) : (
        <>
          <path
            d="M3 6a2 2 0 0 1 2-2h4.6a2 2 0 0 1 1.4.58L12.4 6H19a2 2 0 0 1 2 2v1H3V6Z"
            fill={pal.tab}
          />
          <rect x="2.5" y="7.5" width="19" height="12.5" rx="2" fill={pal.body} />
        </>
      )}
      {pal.accent && (
        <circle cx="17.5" cy="15.5" r="2.2" fill={pal.accent} fillOpacity="0.92" />
      )}
    </svg>
  );
}

function BadgeGlyph({
  bg,
  fg = "#ffffff",
  label,
  size,
  className,
  fontSize = 7.5,
}: {
  bg: string;
  fg?: string;
  label: string;
  size: number;
  className?: string;
  fontSize?: number;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      className={cn("shrink-0", className)}
      aria-hidden="true"
    >
      <rect x="1" y="1.5" width="14" height="13" rx="2.5" fill={bg} />
      <text
        x="8"
        y="10.8"
        textAnchor="middle"
        fill={fg}
        fontSize={fontSize}
        fontWeight="800"
        fontFamily="ui-sans-serif, system-ui, -apple-system, sans-serif"
        letterSpacing="-0.3"
      >
        {label}
      </text>
    </svg>
  );
}

export function MaterialFileIcon({
  name,
  size = 15,
  className,
}: {
  name: string;
  size?: number;
  className?: string;
}): ReactNode {
  const lower = name.toLowerCase();
  const dot = lower.lastIndexOf(".");
  const ext = dot > 0 ? lower.slice(dot + 1) : "";

  // Special exact / pattern filenames first (Material Icon Theme priority)
  if (lower === "artisan" || lower.endsWith(".blade.php")) {
    return <BadgeGlyph bg="#FF2D20" label={lower === "artisan" ? "L" : "BL"} size={size} className={className} fontSize={lower === "artisan" ? 8.5 : 6.8} />;
  }
  if (lower === "composer.json" || lower === "composer.lock") {
    return <BadgeGlyph bg="#885630" label="C" size={size} className={className} fontSize={8.5} />;
  }
  if (lower === "package.json" || lower === "package-lock.json") {
    return <BadgeGlyph bg="#68A063" label="npm" size={size} className={className} fontSize={5.4} />;
  }
  if (lower === "pnpm-lock.yaml" || lower === "pnpm-workspace.yaml") {
    return <BadgeGlyph bg="#F9AD00" fg="#111827" label="pn" size={size} className={className} fontSize={6.8} />;
  }
  if (lower === "yarn.lock") {
    return <BadgeGlyph bg="#2C8EBB" label="Y" size={size} className={className} fontSize={8.5} />;
  }
  if (lower.startsWith("vite.config")) {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <path d="M13 2L4 14h7l-1 8 9-12h-7l1-8Z" fill="#FFCA28" stroke="#A855F7" strokeWidth="1.5" strokeLinejoin="round" />
      </svg>
    );
  }
  if (lower.startsWith("tailwind.config")) {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <path d="M12 6c-2.67 0-4.33 1.33-5 4 1-1.33 2.17-1.83 3.5-1.5.76.19 1.31.74 1.91 1.35.98 1 2.09 2.15 4.59 2.15 2.67 0 4.33-1.33 5-4-1 1.33-2.17 1.83-3.5 1.5-.76-.19-1.31-.74-1.91-1.35C15.61 7.15 14.5 6 12 6Zm-5 6c-2.67 0-4.33 1.33-5 4 1-1.33 2.17-1.83 3.5-1.5.76.19 1.31.74 1.91 1.35.98 1 2.09 2.15 4.59 2.15 2.67 0 4.33-1.33 5-4-1 1.33-2.17 1.83-3.5 1.5-.76-.19-1.31-.74-1.91-1.35C10.61 13.15 9.5 12 7 12Z" fill="#38BDF8" />
      </svg>
    );
  }
  if (
    lower === "dockerfile" ||
    lower.endsWith(".dockerfile") ||
    lower === ".dockerignore" ||
    lower === "compose.yaml" ||
    lower === "compose.yml" ||
    lower.startsWith("docker-compose")
  ) {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <rect x="4" y="9" width="3" height="3" rx="0.5" fill="#2496ED" />
        <rect x="8" y="9" width="3" height="3" rx="0.5" fill="#2496ED" />
        <rect x="12" y="9" width="3" height="3" rx="0.5" fill="#2496ED" />
        <rect x="8" y="5" width="3" height="3" rx="0.5" fill="#38BDF8" />
        <rect x="12" y="5" width="3" height="3" rx="0.5" fill="#38BDF8" />
        <path d="M2 13.5h15.5c1.5 0 2.7-.8 3.5-2 .6 1.5.3 3.4-.8 4.8-1.4 1.8-4.2 3.2-8.2 3.2C6.2 19.5 2.4 17 2 13.5Z" fill="#2496ED" />
      </svg>
    );
  }
  if (lower.startsWith(".env")) {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <rect x="3" y="4" width="18" height="16" rx="2.5" fill="#1E293B" stroke="#FACC15" strokeWidth="1.6" />
        <path d="M7 9h3m-3 3h6m-6 3h4" stroke="#FACC15" strokeWidth="1.8" strokeLinecap="round" />
        <circle cx="16.5" cy="14" r="2" fill="#FACC15" />
      </svg>
    );
  }
  if (lower === ".gitignore" || lower === ".gitattributes" || lower === ".gitmodules" || lower === "head") {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <path d="M21.6 10.9L13.1 2.4a1.5 1.5 0 0 0-2.1 0L9.1 4.3l2.2 2.2a1.8 1.8 0 0 1 2.3 2.3l2.1 2.1a1.8 1.8 0 1 1-1.1 1.1l-2-2v5.3a1.8 1.8 0 1 1-1.5-.1V9.8a1.8 1.8 0 0 1-1-2.4L8 5.3 2.4 10.9a1.5 1.5 0 0 0 0 2.1l8.5 8.5a1.5 1.5 0 0 0 2.1 0l8.6-8.5a1.5 1.5 0 0 0 0-2.1Z" fill="#F14E32" />
      </svg>
    );
  }
  if (lower === "gemfile" || lower === "gemfile.lock" || lower === "rakefile" || lower === "config.ru" || ext === "rb" || ext === "erb") {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <path d="M6 4h12l4 5-10 11L2 9l4-5Z" fill="#E53935" />
        <path d="M6 4l6 16 6-16M2 9h20" stroke="#FFCDD2" strokeWidth="1.2" strokeOpacity="0.65" />
      </svg>
    );
  }
  if (lower === "readme.md" || lower === "readme") {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <circle cx="12" cy="12" r="9.5" fill="#1E88E5" />
        <circle cx="12" cy="7.5" r="1.3" fill="#fff" />
        <path d="M12 11v6" stroke="#fff" strokeWidth="2.2" strokeLinecap="round" />
      </svg>
    );
  }
  if (lower.startsWith("license")) {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
        <circle cx="12" cy="9" r="5.5" fill="#FFCA28" />
        <path d="M9 14l-1.5 7 4.5-2.5L16.5 21 15 14" fill="#FFA000" />
      </svg>
    );
  }
  if (lower === "makefile" || lower === "gnumakefile") {
    return <BadgeGlyph bg="#EF6C00" label="MK" size={size} className={className} fontSize={6.8} />;
  }
  if (lower === "go.mod" || lower === "go.sum" || ext === "go") {
    return <BadgeGlyph bg="#00ADD8" label="GO" size={size} className={className} fontSize={7} />;
  }

  // Extension-based Material Icon Theme colors & glyphs
  switch (ext) {
    case "php":
      return <BadgeGlyph bg="#777BB3" label="php" size={size} className={className} fontSize={5.8} />;
    case "ts":
    case "mts":
    case "cts":
      return <BadgeGlyph bg="#3178C6" label="TS" size={size} className={className} fontSize={7.4} />;
    case "tsx":
    case "jsx":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <circle cx="12" cy="12" r="2.2" fill="#61DAFB" />
          <ellipse cx="12" cy="12" rx="9.5" ry="3.8" stroke="#61DAFB" strokeWidth="1.5" />
          <ellipse cx="12" cy="12" rx="9.5" ry="3.8" transform="rotate(60 12 12)" stroke="#61DAFB" strokeWidth="1.5" />
          <ellipse cx="12" cy="12" rx="9.5" ry="3.8" transform="rotate(120 12 12)" stroke="#61DAFB" strokeWidth="1.5" />
        </svg>
      );
    case "js":
    case "mjs":
    case "cjs":
      return <BadgeGlyph bg="#F7DF1E" fg="#111827" label="JS" size={size} className={className} fontSize={7.5} />;
    case "vue":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <path d="M2 4h4.5L12 13.5 17.5 4H22L12 21 2 4Z" fill="#41B883" />
          <path d="M6.5 4h3.5L12 7.8 14 4h3.5L12 13.5 6.5 4Z" fill="#35495E" />
        </svg>
      );
    case "svelte":
      return <BadgeGlyph bg="#FF3E00" label="S" size={size} className={className} fontSize={8.5} />;
    case "html":
    case "htm":
    case "twig":
      return <BadgeGlyph bg="#E44D26" label="<>" size={size} className={className} fontSize={7.2} />;
    case "css":
      return <BadgeGlyph bg="#264DE4" label="#" size={size} className={className} fontSize={8.8} />;
    case "scss":
    case "sass":
    case "less":
      return <BadgeGlyph bg="#CF649A" label="S" size={size} className={className} fontSize={8.5} />;
    case "json":
    case "jsonc":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <path d="M8 4C6 4 5 5 5 7v3c0 1.2-.8 2-2 2 1.2 0 2 .8 2 2v3c0 2 1 3 3 3" stroke="#FBC02D" strokeWidth="2.2" strokeLinecap="round" />
          <path d="M16 4c2 0 3 1 3 3v3c0 1.2.8 2 2 2-1.2 0-2 .8-2 2v3c0 2-1 3-3 3" stroke="#FBC02D" strokeWidth="2.2" strokeLinecap="round" />
        </svg>
      );
    case "yml":
    case "yaml":
      return <BadgeGlyph bg="#CB171E" label="YML" size={size} className={className} fontSize={5.4} />;
    case "toml":
    case "ini":
    case "conf":
      return <BadgeGlyph bg="#78909C" label="CFG" size={size} className={className} fontSize={5.2} />;
    case "xml":
      return <BadgeGlyph bg="#FB8C00" label="XML" size={size} className={className} fontSize={5.2} />;
    case "sql":
    case "sqlite":
    case "sqlite3":
    case "db":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <ellipse cx="12" cy="6" rx="7.5" ry="3" fill="#26C6DA" />
          <path d="M4.5 6v12c0 1.66 3.36 3 7.5 3s7.5-1.34 7.5-3V6" stroke="#26C6DA" strokeWidth="1.8" fill="#00838F" fillOpacity="0.45" />
          <path d="M4.5 12c0 1.66 3.36 3 7.5 3s7.5-1.34 7.5-3" stroke="#26C6DA" strokeWidth="1.6" />
        </svg>
      );
    case "py":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <path d="M11.8 3C8.2 3 8.5 4.6 8.5 4.6v2.1h3.5v.8H6.5S4 7.2 4 10.9s2.2 3.6 2.2 3.6h1.3v-2c0-1.6 1.3-2.9 3-2.9h4c1.3 0 2.3-1 2.3-2.3V5.2C16.8 3.6 15.2 3 11.8 3Z" fill="#3776AB" />
          <path d="M12.2 21c3.6 0 3.3-1.6 3.3-1.6v-2.1H12v-.8h5.5s2.5.3 2.5-3.4-2.2-3.6-2.2-3.6h-1.3v2c0 1.6-1.3 2.9-3 2.9h-4c-1.3 0-2.3 1-2.3 2.3v2.1c0 1.6 1.6 2.2 5 2.2Z" fill="#FFD43B" />
        </svg>
      );
    case "rs":
      return <BadgeGlyph bg="#DEA584" fg="#111827" label="RS" size={size} className={className} fontSize={7.2} />;
    case "java":
    case "kt":
      return <BadgeGlyph bg="#F44336" label={ext === "kt" ? "KT" : "JV"} size={size} className={className} fontSize={7} />;
    case "cs":
      return <BadgeGlyph bg="#9B4F96" label="C#" size={size} className={className} fontSize={7.2} />;
    case "sh":
    case "bash":
    case "zsh":
    case "ps1":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <rect x="2.5" y="4" width="19" height="16" rx="2.5" fill="#1E293B" stroke="#4ADE80" strokeWidth="1.6" />
          <path d="M7 9l3.5 3L7 15m5.5 0H17" stroke="#4ADE80" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "md":
    case "mdx":
      return <BadgeGlyph bg="#42A5F5" label="MD" size={size} className={className} fontSize={6.8} />;
    case "graphql":
    case "gql":
      return <BadgeGlyph bg="#E535AB" label="QL" size={size} className={className} fontSize={7} />;
    case "svg":
      return <BadgeGlyph bg="#FFB300" fg="#111827" label="SVG" size={size} className={className} fontSize={5.2} />;
    case "png":
    case "jpg":
    case "jpeg":
    case "gif":
    case "webp":
    case "ico":
    case "bmp":
    case "avif":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <rect x="3" y="4" width="18" height="16" rx="2.5" fill="#26A69A" />
          <circle cx="8.5" cy="9.5" r="1.8" fill="#FFF176" />
          <path d="M4.5 18l5-5.5 3.5 3.5 2.5-2.5 4 4.5H4.5Z" fill="#004D40" fillOpacity="0.65" />
        </svg>
      );
    case "pdf":
      return <BadgeGlyph bg="#E53935" label="PDF" size={size} className={className} fontSize={5.2} />;
    case "zip":
    case "tar":
    case "gz":
    case "tgz":
    case "7z":
    case "rar":
      return <BadgeGlyph bg="#8D6E63" label="ZIP" size={size} className={className} fontSize={5.4} />;
    case "woff":
    case "woff2":
    case "ttf":
    case "otf":
      return <BadgeGlyph bg="#EC407A" label="Aa" size={size} className={className} fontSize={7.2} />;
    case "log":
    case "txt":
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <path d="M6 3h8l4 4v14H6V3Z" fill="#475569" stroke="#94A3B8" strokeWidth="1.4" />
          <path d="M9 11h6M9 14.5h6M9 18h4" stroke="#E2E8F0" strokeWidth="1.4" strokeLinecap="round" />
        </svg>
      );
    default:
      return (
        <svg width={size} height={size} viewBox="0 0 24 24" fill="none" className={cn("shrink-0", className)} aria-hidden="true">
          <path d="M6 3h8l4 4v14H6V3Z" fill="#334155" stroke="#94A3B8" strokeWidth="1.4" />
          <path d="M14 3v4h4" stroke="#94A3B8" strokeWidth="1.4" />
        </svg>
      );
  }
}

