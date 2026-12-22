import type { BeforeMount } from "@monaco-editor/react";

type Monaco = Parameters<BeforeMount>[0];

interface SnippetSpec {
  label: string;
  insertText: string;
  detail: string;
  kind?: "snippet" | "keyword" | "function" | "class" | "property" | "variable" | "module";
  isSnippet?: boolean;
}

export interface ProjectAutocompleteContext {
  files: string[];
  envKeys: string[];
  routes: string[];
}

let activeProjectContext: ProjectAutocompleteContext = {
  files: [],
  envKeys: [],
  routes: [],
};

/**
 * Updates the live project context used by dynamic import-path, .env key, and
 * Laravel/Rails route completion providers without re-registering Monaco hooks.
 */
export function setProjectAutocompleteContext(ctx: ProjectAutocompleteContext) {
  activeProjectContext = ctx;
}

function computeRelativeImport(fromPath: string, targetPath: string): string {
  const fromParts = fromPath.replace(/^\/+/, "").split("/").slice(0, -1);
  const toParts = targetPath.replace(/^\/+/, "").split("/");
  let common = 0;
  while (common < fromParts.length && common < toParts.length && fromParts[common] === toParts[common]) {
    common++;
  }
  const ups = fromParts.length - common;
  const rel = [...Array(ups).fill(".."), ...toParts.slice(common)].join("/");
  return ups === 0 ? `./${rel}` : rel;
}

function stripScriptExt(p: string): string {
  return p.replace(/\.(?:ts|tsx|js|jsx|mjs|cjs)$/, "");
}

interface MonacoPosition {
  lineNumber: number;
  column: number;
}

interface MonacoTextModel {
  uri: { path: string };
  getLineContent(lineNumber: number): string;
  getWordUntilPosition(position: MonacoPosition): {
    word: string;
    startColumn: number;
    endColumn: number;
  };
}

function registerDynamicProjectProviders(monaco: Monaco) {
  const codeLangs = ["javascript", "typescript", "php", "ruby", "python", "html", "ini"];

  for (const lang of codeLangs) {
    monaco.languages.registerCompletionItemProvider(lang, {
      triggerCharacters: ["'", '"', ".", "/", "@"],
      provideCompletionItems(model: MonacoTextModel, position: MonacoPosition) {
        const linePrefix = model.getLineContent(position.lineNumber).slice(0, position.column - 1);
        const suggestions: {
          label: string;
          kind: number;
          detail: string;
          insertText: string;
          range: {
            startLineNumber: number;
            endLineNumber: number;
            startColumn: number;
            endColumn: number;
          };
        }[] = [];

        // 1. Project .env keys inside env('...'), process.env., ENV['...'], os.getenv('...')
        const envQuote = linePrefix.match(/(?:env|getenv|ENV)\s*[([]\s*['"]([A-Za-z0-9_]*)$/);
        const envDot = linePrefix.match(/process\.env\.([A-Za-z0-9_]*)$/);
        if ((envQuote || envDot) && activeProjectContext.envKeys.length > 0) {
          const typed = envQuote ? envQuote[1] : envDot![1];
          const range = {
            startLineNumber: position.lineNumber,
            endLineNumber: position.lineNumber,
            startColumn: position.column - typed.length,
            endColumn: position.column,
          };
          for (const key of activeProjectContext.envKeys) {
            suggestions.push({
              label: key,
              kind: monaco.languages.CompletionItemKind.Variable,
              detail: "Project .env variable",
              insertText: key,
              range,
            });
          }
        }

        // 2. Laravel route('...') / to_route('...') named routes
        const routeMatch = linePrefix.match(/(?:route|to_route)\s*\(\s*['"]([a-zA-Z0-9_.:-]*)$/);
        if (routeMatch && activeProjectContext.routes.length > 0) {
          const typed = routeMatch[1];
          const range = {
            startLineNumber: position.lineNumber,
            endLineNumber: position.lineNumber,
            startColumn: position.column - typed.length,
            endColumn: position.column,
          };
          for (const r of activeProjectContext.routes) {
            suggestions.push({
              label: r,
              kind: monaco.languages.CompletionItemKind.Reference,
              detail: "Project named route",
              insertText: r,
              range,
            });
          }
        }

        // 3. Relative / @/ file path completion inside import/require/include strings
        const pathMatch = linePrefix.match(/(?:from|import|require|include|include_once|require_once)\s*\(?\s*['"]([.@/a-zA-Z0-9_-]*)$/);
        if (pathMatch && activeProjectContext.files.length > 0) {
          const typed = pathMatch[1];
          const currentPath = model.uri.path.replace(/^\/+/, "");
          const range = {
            startLineNumber: position.lineNumber,
            endLineNumber: position.lineNumber,
            startColumn: position.column - typed.length,
            endColumn: position.column,
          };
          const useAlias = typed.startsWith("@/");
          const isJS = lang === "javascript" || lang === "typescript";
          let count = 0;
          for (const f of activeProjectContext.files) {
            if (f === currentPath) continue;
            let insert = useAlias && f.startsWith("src/") ? `@/${f.slice(4)}` : computeRelativeImport(currentPath, f);
            if (isJS) insert = stripScriptExt(insert);
            suggestions.push({
              label: insert,
              kind: monaco.languages.CompletionItemKind.File,
              detail: f,
              insertText: insert,
              range,
            });
            if (++count >= 120) break;
          }
        }

        // 4. Rails route helpers (posts_path / posts_url) in Ruby / ERB
        if ((lang === "ruby" || lang === "html") && activeProjectContext.routes.length > 0) {
          const word = model.getWordUntilPosition(position);
          if (word.word.length >= 2) {
            const range = {
              startLineNumber: position.lineNumber,
              endLineNumber: position.lineNumber,
              startColumn: word.startColumn,
              endColumn: word.endColumn,
            };
            for (const r of activeProjectContext.routes) {
              if (r.endsWith("_path") || r.endsWith("_url")) {
                suggestions.push({
                  label: r,
                  kind: monaco.languages.CompletionItemKind.Reference,
                  detail: "Rails route helper",
                  insertText: r,
                  range,
                });
              }
            }
          }
        }

        return { suggestions };
      },
    });
  }
}

const registeredMonacos = new WeakSet<object>();

function mapKind(monaco: Monaco, kind?: SnippetSpec["kind"]) {
  const K = monaco.languages.CompletionItemKind;
  switch (kind) {
    case "keyword":
      return K.Keyword;
    case "function":
      return K.Function;
    case "class":
      return K.Class;
    case "property":
      return K.Property;
    case "variable":
      return K.Variable;
    case "module":
      return K.Module;
    default:
      return K.Snippet;
  }
}

const PHP_LARAVEL_SUGGESTIONS: SnippetSpec[] = [
  { label: "php", insertText: "<?php\n\n$0", detail: "PHP open tag", isSnippet: true },
  { label: "pubf", insertText: "public function ${1:name}(${2:}): ${3:void}\n{\n    $0\n}", detail: "Public method", isSnippet: true },
  { label: "prof", insertText: "protected function ${1:name}(${2:}): ${3:void}\n{\n    $0\n}", detail: "Protected method", isSnippet: true },
  { label: "prif", insertText: "private function ${1:name}(${2:}): ${3:void}\n{\n    $0\n}", detail: "Private method", isSnippet: true },
  { label: "class", insertText: "class ${1:ClassName}\n{\n    $0\n}", detail: "PHP class", kind: "class", isSnippet: true },
  { label: "foreach", insertText: "foreach ($${1:items} as $${2:item}) {\n    $0\n}", detail: "foreach loop", kind: "keyword", isSnippet: true },
  { label: "try", insertText: "try {\n    $1\n} catch (\\Throwable \\$e) {\n    $0\n}", detail: "try / catch Throwable", kind: "keyword", isSnippet: true },
  // Laravel Routing & HTTP
  { label: "Route::get", insertText: "Route::get('${1:/path}', [${2:Controller}::class, '${3:index}'])->name('${4:name}');", detail: "Laravel GET route", kind: "function", isSnippet: true },
  { label: "Route::post", insertText: "Route::post('${1:/path}', [${2:Controller}::class, '${3:store}'])->name('${4:name}');", detail: "Laravel POST route", kind: "function", isSnippet: true },
  { label: "Route::put", insertText: "Route::put('${1:/path/{id}}', [${2:Controller}::class, '${3:update}']);", detail: "Laravel PUT route", kind: "function", isSnippet: true },
  { label: "Route::delete", insertText: "Route::delete('${1:/path/{id}}', [${2:Controller}::class, '${3:destroy}']);", detail: "Laravel DELETE route", kind: "function", isSnippet: true },
  { label: "Route::resource", insertText: "Route::resource('${1:items}', ${2:ItemController}::class);", detail: "Laravel resource route", kind: "function", isSnippet: true },
  { label: "Route::middleware", insertText: "Route::middleware(['${1:auth}'])->group(function () {\n    $0\n});", detail: "Laravel middleware group", kind: "function", isSnippet: true },
  { label: "response()->json", insertText: "return response()->json([\n    '${1:data}' => $${2:result},\n], ${3:200});", detail: "Laravel JSON response", kind: "function", isSnippet: true },
  { label: "redirect()->route", insertText: "return redirect()->route('${1:home}')->with('${2:status}', '${3:Done}');", detail: "Laravel redirect to route", kind: "function", isSnippet: true },
  { label: "view()", insertText: "return view('${1:welcome}', compact('${2:items}'));", detail: "Laravel Blade view response", kind: "function", isSnippet: true },
  // Laravel DB / Eloquent / Migrations
  { label: "Schema::create", insertText: "Schema::create('${1:table_name}', function (Blueprint \\$table) {\n    \\$table->id();\n    $0\n    \\$table->timestamps();\n});", detail: "Laravel migration create table", kind: "function", isSnippet: true },
  { label: "Schema::table", insertText: "Schema::table('${1:table_name}', function (Blueprint \\$table) {\n    $0\n});", detail: "Laravel migration alter table", kind: "function", isSnippet: true },
  { label: "$table->string", insertText: "\\$table->string('${1:name}')${2:->nullable()};", detail: "Blueprint string column", kind: "property", isSnippet: true },
  { label: "$table->foreignId", insertText: "\\$table->foreignId('${1:user_id}')->constrained()->cascadeOnDelete();", detail: "Blueprint foreign key", kind: "property", isSnippet: true },
  { label: "DB::transaction", insertText: "DB::transaction(function () {\n    $0\n});", detail: "Laravel DB transaction", kind: "function", isSnippet: true },
  { label: "DB::table", insertText: "DB::table('${1:users}')->where('${2:id}', $${3:id})->first();", detail: "Laravel query builder", kind: "function", isSnippet: true },
  { label: "Cache::remember", insertText: "Cache::remember('${1:key}', now()->addMinutes(${2:10}), function () {\n    return $0;\n});", detail: "Laravel cache remember", kind: "function", isSnippet: true },
  { label: "Log::info", insertText: "Log::info('${1:message}', [${2:}]);", detail: "Laravel log info", kind: "function", isSnippet: true },
  { label: "Log::error", insertText: "Log::error('${1:message}', ['error' => \\$e->getMessage()]);", detail: "Laravel log error", kind: "function", isSnippet: true },
  { label: "Auth::user()", insertText: "Auth::user()", detail: "Authenticated Laravel user", kind: "function" },
  { label: "collect()", insertText: "collect($${1:items})", detail: "Create Laravel Collection", kind: "function", isSnippet: true },
  { label: "config()", insertText: "config('${1:app.name}')", detail: "Read Laravel config value", kind: "function", isSnippet: true },
  { label: "env()", insertText: "env('${1:APP_ENV}', '${2:local}')", detail: "Read environment variable", kind: "function", isSnippet: true },
  { label: "dd()", insertText: "dd($${1:var});", detail: "Dump and die", kind: "function", isSnippet: true },
  { label: "now()", insertText: "now()", detail: "Current Carbon timestamp", kind: "function" },
  { label: "Str::slug", insertText: "Str::slug($${1:title})", detail: "Generate URL slug", kind: "function", isSnippet: true },
  { label: "Arr::get", insertText: "Arr::get($${1:array}, '${2:key}', ${3:null})", detail: "Get nested array value", kind: "function", isSnippet: true },
  { label: "array_map", insertText: "array_map(fn($${1:item}) => $0, $${2:items})", detail: "PHP array_map", kind: "function", isSnippet: true },
  { label: "array_filter", insertText: "array_filter($${1:items}, fn($${2:item}) => $0)", detail: "PHP array_filter", kind: "function", isSnippet: true },
  { label: "json_encode", insertText: "json_encode($${1:data}, JSON_THROW_ON_ERROR)", detail: "Encode JSON safely", kind: "function", isSnippet: true },
  { label: "json_decode", insertText: "json_decode($${1:json}, true, 512, JSON_THROW_ON_ERROR)", detail: "Decode JSON safely", kind: "function", isSnippet: true },
];

const BLADE_HTML_SUGGESTIONS: SnippetSpec[] = [
  { label: "@if", insertText: "@if (${1:$condition})\n    $0\n@endif", detail: "Blade @if block", isSnippet: true },
  { label: "@ifelse", insertText: "@if (${1:$condition})\n    $2\n@else\n    $0\n@endif", detail: "Blade @if / @else block", isSnippet: true },
  { label: "@foreach", insertText: "@foreach (${1:$items} as ${2:$item})\n    $0\n@endforeach", detail: "Blade @foreach loop", isSnippet: true },
  { label: "@forelse", insertText: "@forelse (${1:$items} as ${2:$item})\n    $3\n@empty\n    $0\n@endforelse", detail: "Blade @forelse loop", isSnippet: true },
  { label: "@extends", insertText: "@extends('${1:layouts.app}')", detail: "Blade extend layout", isSnippet: true },
  { label: "@section", insertText: "@section('${1:content}')\n    $0\n@endsection", detail: "Blade section", isSnippet: true },
  { label: "@yield", insertText: "@yield('${1:content}')", detail: "Blade yield section", isSnippet: true },
  { label: "@include", insertText: "@include('${1:partials.header}')", detail: "Blade include partial", isSnippet: true },
  { label: "@csrf", insertText: "@csrf", detail: "Blade CSRF token input" },
  { label: "@method", insertText: "@method('${1:PUT}')", detail: "Blade HTTP method spoofing", isSnippet: true },
  { label: "@auth", insertText: "@auth\n    $0\n@endauth", detail: "Blade authenticated block", isSnippet: true },
  { label: "@guest", insertText: "@guest\n    $0\n@endguest", detail: "Blade guest block", isSnippet: true },
  { label: "@vite", insertText: "@vite(['${1:resources/css/app.css}', '${2:resources/js/app.js}'])", detail: "Laravel Vite directive", isSnippet: true },
  { label: "@props", insertText: "@props(['${1:title}' => '${2:}'])", detail: "Blade component props", isSnippet: true },
  { label: "{{ }}", insertText: "{{ $${1:var} }}", detail: "Blade escaped echo", isSnippet: true },
  { label: "{!! !!}", insertText: "{!! $${1:html} !!}", detail: "Blade raw unescaped echo", isSnippet: true },
  // ERB tags
  { label: "<%=", insertText: "<%= ${1:expression} %>", detail: "ERB output tag", isSnippet: true },
  { label: "<%", insertText: "<% ${1:code} %>", detail: "ERB scriptlet tag", isSnippet: true },
  { label: "<% each", insertText: "<% ${1:@items}.each do |${2:item}| %>\n  $0\n<% end %>", detail: "ERB each loop", isSnippet: true },
];

const RUBY_RAILS_SUGGESTIONS: SnippetSpec[] = [
  { label: "def", insertText: "def ${1:method_name}${2:(arg)}\n  $0\nend", detail: "Ruby method definition", kind: "keyword", isSnippet: true },
  { label: "class", insertText: "class ${1:ClassName}\n  $0\nend", detail: "Ruby class", kind: "class", isSnippet: true },
  { label: "module", insertText: "module ${1:ModuleName}\n  $0\nend", detail: "Ruby module", kind: "module", isSnippet: true },
  { label: "do", insertText: "do |${1:item}|\n  $0\nend", detail: "Ruby do...end block", kind: "keyword", isSnippet: true },
  { label: "each", insertText: "each do |${1:item}|\n  $0\nend", detail: "Enumerable#each", kind: "function", isSnippet: true },
  { label: "map", insertText: "map { |${1:item}| $0 }", detail: "Enumerable#map", kind: "function", isSnippet: true },
  { label: "select", insertText: "select { |${1:item}| $0 }", detail: "Enumerable#select", kind: "function", isSnippet: true },
  { label: "begin", insertText: "begin\n  $1\nrescue StandardError => e\n  $0\nend", detail: "Ruby begin/rescue", kind: "keyword", isSnippet: true },
  // Rails
  { label: "belongs_to", insertText: "belongs_to :${1:user}", detail: "ActiveRecord belongs_to", kind: "function", isSnippet: true },
  { label: "has_many", insertText: "has_many :${1:items}, dependent: :destroy", detail: "ActiveRecord has_many", kind: "function", isSnippet: true },
  { label: "has_one", insertText: "has_one :${1:profile}, dependent: :destroy", detail: "ActiveRecord has_one", kind: "function", isSnippet: true },
  { label: "validates", insertText: "validates :${1:name}, presence: true", detail: "ActiveRecord validation", kind: "function", isSnippet: true },
  { label: "scope", insertText: "scope :${1:active}, -> { where(${2:active: true}) }", detail: "ActiveRecord scope", kind: "function", isSnippet: true },
  { label: "before_action", insertText: "before_action :${1:set_record}, only: %i[${2:show edit update destroy}]", detail: "Rails controller before_action", kind: "function", isSnippet: true },
  { label: "render json:", insertText: "render json: ${1:@record}, status: :${2:ok}", detail: "Rails JSON render", kind: "function", isSnippet: true },
  { label: "redirect_to", insertText: "redirect_to ${1:root_path}, notice: \"${2:Saved successfully.}\"", detail: "Rails redirect_to", kind: "function", isSnippet: true },
  { label: "params.require", insertText: "params.require(:${1:model}).permit(:${2:name})", detail: "Rails strong parameters", kind: "function", isSnippet: true },
  { label: "resources", insertText: "resources :${1:posts}", detail: "Rails RESTful routes", kind: "function", isSnippet: true },
  { label: "create_table", insertText: "create_table :${1:items} do |t|\n  t.string :${2:name}, null: false\n  $0\n  t.timestamps\nend", detail: "Rails migration create_table", kind: "function", isSnippet: true },
  { label: "add_column", insertText: "add_column :${1:table}, :${2:column}, :${3:string}", detail: "Rails migration add_column", kind: "function", isSnippet: true },
  { label: "Rails.logger.info", insertText: "Rails.logger.info(\"${1:message}\")", detail: "Rails info logger", kind: "function", isSnippet: true },
  { label: "Rails.cache.fetch", insertText: "Rails.cache.fetch(\"${1:key}\", expires_in: ${2:10}.minutes) do\n  $0\nend", detail: "Rails cache fetch", kind: "function", isSnippet: true },
  { label: "gem", insertText: "gem \"${1:name}\", \"~> ${2:1.0}\"", detail: "Gemfile dependency", kind: "module", isSnippet: true },
];

const JS_TS_REACT_SUGGESTIONS: SnippetSpec[] = [
  { label: "useState", insertText: "const [${1:state}, set${1/(.*)/${1:/capitalize}/}] = useState(${2:null});", detail: "React useState hook", kind: "function", isSnippet: true },
  { label: "useEffect", insertText: "useEffect(() => {\n  $0\n}, [${1:}]);", detail: "React useEffect hook", kind: "function", isSnippet: true },
  { label: "useMemo", insertText: "const ${1:value} = useMemo(() => {\n  return $0;\n}, [${2:}]);", detail: "React useMemo hook", kind: "function", isSnippet: true },
  { label: "useCallback", insertText: "const ${1:handler} = useCallback((${2:}) => {\n  $0\n}, [${3:}]);", detail: "React useCallback hook", kind: "function", isSnippet: true },
  { label: "useRef", insertText: "const ${1:ref} = useRef<${2:HTMLDivElement | null}>(null);", detail: "React useRef hook", kind: "function", isSnippet: true },
  { label: "rfc", insertText: "export function ${1:ComponentName}() {\n  return (\n    <div>$0</div>\n  );\n}", detail: "React functional component", kind: "snippet", isSnippet: true },
  { label: "afn", insertText: "const ${1:name} = async (${2:}) => {\n  $0\n};", detail: "Async arrow function", kind: "function", isSnippet: true },
  { label: "tryc", insertText: "try {\n  $1\n} catch (err) {\n  console.error(err);$0\n}", detail: "try / catch block", kind: "keyword", isSnippet: true },
  { label: "clg", insertText: "console.log(${1:});", detail: "console.log()", kind: "function", isSnippet: true },
  { label: "fetchjson", insertText: "const res = await fetch(\"${1:/api/endpoint}\");\nif (!res.ok) throw new Error(res.statusText);\nconst data = await res.json();$0", detail: "Fetch JSON helper", kind: "function", isSnippet: true },
  { label: "interface", insertText: "export interface ${1:Name} {\n  $0\n}", detail: "TypeScript interface", kind: "class", isSnippet: true },
];

const PYTHON_SUGGESTIONS: SnippetSpec[] = [
  { label: "def", insertText: "def ${1:name}(${2:}) -> ${3:None}:\n    $0", detail: "Python function", kind: "keyword", isSnippet: true },
  { label: "adef", insertText: "async def ${1:name}(${2:}) -> ${3:None}:\n    $0", detail: "Python async function", kind: "keyword", isSnippet: true },
  { label: "class", insertText: "class ${1:ClassName}:\n    def __init__(self${2:}):\n        $0", detail: "Python class", kind: "class", isSnippet: true },
  { label: "ifmain", insertText: "if __name__ == \"__main__\":\n    $0", detail: "Python main guard", kind: "snippet", isSnippet: true },
  { label: "try", insertText: "try:\n    $1\nexcept Exception as exc:\n    $0", detail: "Python try/except", kind: "keyword", isSnippet: true },
  { label: "withopen", insertText: "with open(${1:path}, \"${2:r}\", encoding=\"utf-8\") as f:\n    $0", detail: "Open file safely", kind: "snippet", isSnippet: true },
  { label: "dataclass", insertText: "@dataclass\nclass ${1:Model}:\n    ${2:id}: int\n    $0", detail: "Python @dataclass", kind: "class", isSnippet: true },
];

const GO_SUGGESTIONS: SnippetSpec[] = [
  { label: "func", insertText: "func ${1:name}(${2:}) ${3:error} {\n\t$0\n}", detail: "Go function", kind: "keyword", isSnippet: true },
  { label: "iferr", insertText: "if err != nil {\n\treturn ${1:err}\n}", detail: "Go error check", kind: "keyword", isSnippet: true },
  { label: "struct", insertText: "type ${1:Name} struct {\n\t$0\n}", detail: "Go struct type", kind: "class", isSnippet: true },
  { label: "forr", insertText: "for ${1:i}, ${2:v} := range ${3:items} {\n\t$0\n}", detail: "Go for range loop", kind: "keyword", isSnippet: true },
  { label: "ctxtimeout", insertText: "ctx, cancel := context.WithTimeout(${1:ctx}, ${2:5}*time.Second)\ndefer cancel()\n$0", detail: "Context with timeout", kind: "function", isSnippet: true },
  { label: "httpHandler", insertText: "func ${1:handle}(w http.ResponseWriter, r *http.Request) {\n\t$0\n}", detail: "Go HTTP handler", kind: "function", isSnippet: true },
  { label: "testfn", insertText: "func Test${1:Name}(t *testing.T) {\n\t$0\n}", detail: "Go unit test", kind: "function", isSnippet: true },
];

const SQL_SUGGESTIONS: SnippetSpec[] = [
  { label: "SELECT", insertText: "SELECT ${1:*}\nFROM ${2:table_name}\nWHERE ${3:1 = 1}\nLIMIT ${4:100};", detail: "SELECT query", kind: "keyword", isSnippet: true },
  { label: "INSERT", insertText: "INSERT INTO ${1:table_name} (${2:col1, col2})\nVALUES (${3:'val1', 'val2'});", detail: "INSERT statement", kind: "keyword", isSnippet: true },
  { label: "UPDATE", insertText: "UPDATE ${1:table_name}\nSET ${2:column} = ${3:'value'}\nWHERE ${4:id = 1};", detail: "UPDATE statement", kind: "keyword", isSnippet: true },
  { label: "DELETE", insertText: "DELETE FROM ${1:table_name}\nWHERE ${2:id = 1};", detail: "DELETE statement", kind: "keyword", isSnippet: true },
  { label: "CREATE TABLE", insertText: "CREATE TABLE ${1:table_name} (\n  id BIGINT PRIMARY KEY AUTO_INCREMENT,\n  ${2:name} VARCHAR(255) NOT NULL,\n  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP\n);", detail: "CREATE TABLE DDL", kind: "keyword", isSnippet: true },
  { label: "ALTER TABLE", insertText: "ALTER TABLE ${1:table_name}\nADD COLUMN ${2:column_name} ${3:VARCHAR(255)};", detail: "ALTER TABLE DDL", kind: "keyword", isSnippet: true },
  { label: "LEFT JOIN", insertText: "LEFT JOIN ${1:other_table} ${2:o} ON ${2:o}.${3:id} = ${4:t}.${5:other_id}", detail: "LEFT JOIN clause", kind: "keyword", isSnippet: true },
  { label: "GROUP BY", insertText: "GROUP BY ${1:column}\nORDER BY COUNT(*) DESC", detail: "GROUP BY clause", kind: "keyword", isSnippet: true },
  { label: "TRANSACTION", insertText: "START TRANSACTION;\n\n$0\n\nCOMMIT;", detail: "SQL transaction block", kind: "keyword", isSnippet: true },
];

const YAML_SLD_SUGGESTIONS: SnippetSpec[] = [
  { label: "sld-v2", insertText: "version: 2\nname: ${1:my-app}\ndomain:\n  name: ${2:my-app.test}\n  tls: true\napps:\n  web:\n    runtime: ${3|php,node,ruby,python,go,static|}\n    version: \"${4:8.4}\"\nservices:\n  database:\n    type: ${5|mysql,mariadb,postgres|}\n    version: \"${6:8.0}\"\n", detail: "SLD V2 project config template", isSnippet: true },
  { label: "apps", insertText: "apps:\n  ${1:web}:\n    runtime: ${2|php,node,ruby,python,go,static|}\n    version: \"${3:8.4}\"\n    web_root: ${4:public}\n", detail: "SLD apps section", kind: "property", isSnippet: true },
  { label: "services", insertText: "services:\n  database:\n    type: ${1|mysql,mariadb,postgres|}\n    version: \"${2:8.0}\"\n  redis:\n    enabled: true\n", detail: "SLD services section", kind: "property", isSnippet: true },
  { label: "tasks", insertText: "tasks:\n  ${1:migrate}:\n    command: ${2:php artisan migrate}\n    description: ${3:Run migrations}\n", detail: "SLD dashboard tasks", kind: "property", isSnippet: true },
  { label: "workers", insertText: "workers:\n  ${1:queue}:\n    command: ${2:php artisan queue:work --tries=3}\n    autostart: true\n    description: ${3:Background queue worker}\n", detail: "SLD background workers", kind: "property", isSnippet: true },
  { label: "environment", insertText: "environment:\n  ${1:APP_ENV}: ${2:local}\n", detail: "Environment variables map", kind: "property", isSnippet: true },
  { label: "healthcheck", insertText: "healthcheck:\n  test: [\"CMD\", \"curl\", \"-f\", \"http://localhost:${1:8000}/health\"]\n  interval: 10s\n  timeout: 5s\n  retries: 5\n", detail: "Docker Compose healthcheck", kind: "property", isSnippet: true },
];

const ENV_INI_SUGGESTIONS: SnippetSpec[] = [
  { label: "APP_NAME", insertText: "APP_NAME=${1:Laravel}", detail: "Application name", kind: "variable", isSnippet: true },
  { label: "APP_ENV", insertText: "APP_ENV=${1|local,staging,production,testing|}", detail: "Application environment", kind: "variable", isSnippet: true },
  { label: "APP_DEBUG", insertText: "APP_DEBUG=${1|true,false|}", detail: "Enable debug mode", kind: "variable", isSnippet: true },
  { label: "APP_URL", insertText: "APP_URL=https://${1:app.test}", detail: "Application base URL", kind: "variable", isSnippet: true },
  { label: "DB_CONNECTION", insertText: "DB_CONNECTION=${1|mysql,pgsql,sqlite,mariadb|}", detail: "Database driver", kind: "variable", isSnippet: true },
  { label: "DB_HOST", insertText: "DB_HOST=${1:db}", detail: "Database host", kind: "variable", isSnippet: true },
  { label: "DB_PORT", insertText: "DB_PORT=${1|3306,5432|}", detail: "Database port", kind: "variable", isSnippet: true },
  { label: "DB_DATABASE", insertText: "DB_DATABASE=${1:app_db}", detail: "Database name", kind: "variable", isSnippet: true },
  { label: "DB_USERNAME", insertText: "DB_USERNAME=${1:root}", detail: "Database user", kind: "variable", isSnippet: true },
  { label: "DB_PASSWORD", insertText: "DB_PASSWORD=${1:secret}", detail: "Database password", kind: "variable", isSnippet: true },
  { label: "DATABASE_URL", insertText: "DATABASE_URL=${1:mysql://user:pass@db:3306/app_db}", detail: "Database connection URL", kind: "variable", isSnippet: true },
  { label: "REDIS_HOST", insertText: "REDIS_HOST=${1:redis}", detail: "Redis host", kind: "variable", isSnippet: true },
  { label: "REDIS_PORT", insertText: "REDIS_PORT=6379", detail: "Redis port", kind: "variable" },
  { label: "MAIL_MAILER", insertText: "MAIL_MAILER=smtp\nMAIL_HOST=mailpit\nMAIL_PORT=1025", detail: "SLD Mailpit SMTP config", kind: "variable" },
  { label: "QUEUE_CONNECTION", insertText: "QUEUE_CONNECTION=${1|redis,database,sync|}", detail: "Laravel queue driver", kind: "variable", isSnippet: true },
  { label: "CACHE_STORE", insertText: "CACHE_STORE=${1|redis,database,file|}", detail: "Laravel cache store", kind: "variable", isSnippet: true },
];

const DOCKERFILE_SUGGESTIONS: SnippetSpec[] = [
  { label: "FROM", insertText: "FROM ${1:node:22-alpine}", detail: "Base image", kind: "keyword", isSnippet: true },
  { label: "WORKDIR", insertText: "WORKDIR ${1:/app}", detail: "Set working directory", kind: "keyword", isSnippet: true },
  { label: "COPY", insertText: "COPY ${1:.} ${2:.}", detail: "Copy files into image", kind: "keyword", isSnippet: true },
  { label: "RUN", insertText: "RUN ${1:npm ci}", detail: "Execute build command", kind: "keyword", isSnippet: true },
  { label: "ENV", insertText: "ENV ${1:NODE_ENV}=${2:production}", detail: "Set environment variable", kind: "keyword", isSnippet: true },
  { label: "ARG", insertText: "ARG ${1:VERSION}=${2:latest}", detail: "Build-time argument", kind: "keyword", isSnippet: true },
  { label: "EXPOSE", insertText: "EXPOSE ${1:8080}", detail: "Expose container port", kind: "keyword", isSnippet: true },
  { label: "USER", insertText: "USER ${1:node}", detail: "Run as user", kind: "keyword", isSnippet: true },
  { label: "CMD", insertText: "CMD [\"${1:npm}\", \"${2:start}\"]", detail: "Default container command", kind: "keyword", isSnippet: true },
  { label: "ENTRYPOINT", insertText: "ENTRYPOINT [\"${1:/entrypoint.sh}\"]", detail: "Container entrypoint", kind: "keyword", isSnippet: true },
  { label: "HEALTHCHECK", insertText: "HEALTHCHECK --interval=10s --timeout=3s CMD curl -f http://localhost:${1:8000}/health || exit 1", detail: "Container healthcheck", kind: "keyword", isSnippet: true },
];

// High-frequency Tailwind utilities suggested inside class="..." / className="..."
const TAILWIND_CLASSES = [
  "flex", "inline-flex", "grid", "inline-grid", "block", "inline-block", "hidden",
  "flex-col", "flex-row", "flex-wrap", "flex-1", "shrink-0", "min-w-0", "min-h-0",
  "items-center", "items-start", "items-end", "items-stretch",
  "justify-between", "justify-center", "justify-end", "justify-start",
  "grid-cols-2", "grid-cols-3", "grid-cols-4", "col-span-2", "col-span-full",
  "gap-1", "gap-2", "gap-3", "gap-4", "gap-6", "space-y-2", "space-y-4", "space-x-2",
  "p-2", "p-3", "p-4", "p-6", "px-2", "px-3", "px-4", "py-1", "py-2", "py-3",
  "m-0", "mx-auto", "mt-2", "mt-4", "mb-2", "mb-4", "ml-auto",
  "w-full", "w-fit", "h-full", "h-screen", "max-w-md", "max-w-xl", "max-w-4xl", "max-w-7xl",
  "relative", "absolute", "fixed", "sticky", "inset-0", "z-10", "z-40", "z-50",
  "overflow-hidden", "overflow-auto", "overflow-y-auto", "truncate", "whitespace-nowrap",
  "rounded", "rounded-md", "rounded-lg", "rounded-xl", "rounded-2xl", "rounded-full",
  "border", "border-t", "border-b", "border-slate-700", "border-gray-200",
  "bg-white", "bg-slate-900", "bg-slate-800", "bg-blue-600", "bg-emerald-600", "bg-red-600",
  "text-xs", "text-sm", "text-base", "text-lg", "text-xl", "text-2xl",
  "font-normal", "font-medium", "font-semibold", "font-bold", "font-mono",
  "text-white", "text-slate-300", "text-slate-400", "text-blue-400", "text-emerald-400", "text-red-400",
  "shadow", "shadow-md", "shadow-lg", "shadow-xl", "backdrop-blur-sm",
  "cursor-pointer", "select-none", "transition-colors", "duration-150",
  "hover:bg-slate-800", "hover:text-white", "focus:outline-none", "focus:ring-2",
  "dark:bg-slate-900", "dark:text-white", "sm:flex", "md:grid-cols-2", "lg:grid-cols-3",
];

function registerSpecProvider(
  monaco: Monaco,
  languages: string[],
  specs: SnippetSpec[],
  triggerCharacters?: string[],
) {
  for (const lang of languages) {
    monaco.languages.registerCompletionItemProvider(lang, {
      triggerCharacters,
      provideCompletionItems(model: MonacoTextModel, position: MonacoPosition) {
        const word = model.getWordUntilPosition(position);
        const linePrefix = model.getLineContent(position.lineNumber).slice(0, position.column - 1);
        // Include leading @ / $ / < for Blade/PHP/ERB directive triggers
        let startColumn = word.startColumn;
        const charBefore = startColumn > 1 ? linePrefix[startColumn - 2] : "";
        if (charBefore === "@" || charBefore === "$" || charBefore === "<") {
          startColumn -= 1;
        }
        const range = {
          startLineNumber: position.lineNumber,
          endLineNumber: position.lineNumber,
          startColumn,
          endColumn: word.endColumn,
        };

        const suggestions = specs.map((s) => ({
          label: s.label,
          kind: mapKind(monaco, s.kind),
          detail: s.detail,
          insertText: s.insertText,
          insertTextRules: s.isSnippet
            ? monaco.languages.CompletionItemInsertTextRule.InsertAsSnippet
            : undefined,
          range,
        }));

        return { suggestions };
      },
    });
  }
}

function registerTailwindProvider(monaco: Monaco) {
  const langs = ["html", "php", "javascript", "typescript"];
  for (const lang of langs) {
    monaco.languages.registerCompletionItemProvider(lang, {
      triggerCharacters: ['"', "'", " ", ":", "-"],
      provideCompletionItems(model: MonacoTextModel, position: MonacoPosition) {
        const linePrefix = model.getLineContent(position.lineNumber).slice(0, position.column - 1);
        // Only activate inside class="..." or className="..."
        if (!/(?:class|className)\s*=\s*["'][^"']*$/.test(linePrefix)) {
          return { suggestions: [] };
        }
        const m = linePrefix.match(/([a-zA-Z0-9_:/-]+)$/);
        const startColumn = m ? position.column - m[1].length : position.column;
        const range = {
          startLineNumber: position.lineNumber,
          endLineNumber: position.lineNumber,
          startColumn,
          endColumn: position.column,
        };
        return {
          suggestions: TAILWIND_CLASSES.map((cls) => ({
            label: cls,
            kind: monaco.languages.CompletionItemKind.Value,
            detail: "Tailwind CSS utility",
            insertText: cls,
            range,
          })),
        };
      },
    });
  }
}

/**
 * Registers rich SLD multi-language autocomplete, framework snippets, Tailwind
 * class completion, and relaxed TypeScript/JS IntelliSense once per Monaco instance.
 */
export function registerSldAutocomplete(monaco: Monaco) {
  if (registeredMonacos.has(monaco)) return;
  registeredMonacos.add(monaco);

  // Configure built-in TypeScript & JavaScript IntelliSense for modern React/ESM projects
  // without flooding standalone files with missing-node_modules red squiggles.
  try {
    const tsLang = monaco.languages.typescript;
    if (tsLang) {
      const compilerOpts = {
        target: tsLang.ScriptTarget.ESNext,
        module: tsLang.ModuleKind.ESNext,
        moduleResolution: tsLang.ModuleResolutionKind.NodeJs,
        jsx: tsLang.JsxEmit.ReactJSX,
        allowJs: true,
        allowNonTsExtensions: true,
        allowSyntheticDefaultImports: true,
        esModuleInterop: true,
        resolveJsonModule: true,
        noEmit: true,
      };
      tsLang.typescriptDefaults.setCompilerOptions(compilerOpts);
      tsLang.javascriptDefaults.setCompilerOptions(compilerOpts);
      tsLang.typescriptDefaults.setEagerModelSync(true);
      tsLang.javascriptDefaults.setEagerModelSync(true);
      tsLang.typescriptDefaults.setDiagnosticsOptions({
        noSemanticValidation: true,
        noSyntaxValidation: false,
      });
      tsLang.javascriptDefaults.setDiagnosticsOptions({
        noSemanticValidation: true,
        noSyntaxValidation: false,
      });
    }
  } catch {
    // Ignore if Monaco TS worker APIs differ
  }

  registerSpecProvider(monaco, ["php"], PHP_LARAVEL_SUGGESTIONS, [":", ">", "$"]);
  registerSpecProvider(monaco, ["html", "php"], BLADE_HTML_SUGGESTIONS, ["@", "<", "{"]);
  registerSpecProvider(monaco, ["ruby"], RUBY_RAILS_SUGGESTIONS, [".", ":"]);
  registerSpecProvider(monaco, ["javascript", "typescript"], JS_TS_REACT_SUGGESTIONS);
  registerSpecProvider(monaco, ["python"], PYTHON_SUGGESTIONS, ["@", "."]);
  registerSpecProvider(monaco, ["go"], GO_SUGGESTIONS, ["."]);
  registerSpecProvider(monaco, ["sql"], SQL_SUGGESTIONS);
  registerSpecProvider(monaco, ["yaml"], YAML_SLD_SUGGESTIONS);
  registerSpecProvider(monaco, ["ini"], ENV_INI_SUGGESTIONS);
  registerSpecProvider(monaco, ["dockerfile"], DOCKERFILE_SUGGESTIONS);
  registerTailwindProvider(monaco);
  registerDynamicProjectProviders(monaco);
}

