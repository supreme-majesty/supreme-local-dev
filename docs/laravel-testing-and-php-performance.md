# Laravel Testing Database Isolation & PHP-FPM Performance in SLD

## 1. How SLD Database Env Vars Interact with `.env` and `phpunit.xml`

When a project enables `services.database` in `.sld/config.yaml`, SLD injects OS-level connection variables into its app containers (`DB_CONNECTION`, `DB_HOST`, `DB_PORT`, `DB_DATABASE=<project>_db`, `DB_USERNAME`, `DB_PASSWORD`, and `DATABASE_URL`) so web requests and non-test CLI commands (`php artisan migrate`, `php artisan tinker`, queue workers) work with zero manual setup.

Because PHPUnit does **not** override existing OS-level environment variables unless `<env ... force="true"/>` is set, Laravel's default `phpunit.xml` (`<env name="DB_DATABASE" value="testing"/>`) would otherwise inherit the container's primary `DB_DATABASE` and `DATABASE_URL`, causing `RefreshDatabase` to wipe development data.

### How SLD Solves This Automatically

1. **Auto-Provisioned `testing` Database:**
   - Fresh MySQL, MariaDB, and PostgreSQL containers mount a `/docker-entrypoint-initdb.d/99-sld-testing.sh` script that automatically creates the `testing` database and grants full privileges (`GRANT ALL PRIVILEGES`) to the project's database user (`MYSQL_USER` / `POSTGRES_USER`).
   - Existing project database containers also receive the same `CREATE DATABASE IF NOT EXISTS` + `GRANT ALL PRIVILEGES` provisioning whenever the project starts (`ensureDatabaseExists`).
2. **Automatic Test Environment Isolation:**
   - Running `sld artisan test`, `sld phpunit`, `sld pest`, `sld exec ... php artisan test`, `composer test`, or the dashboard **Tasks → test** / **Artisan Console** automatically:
     - **Unsets** `DATABASE_URL` and `DB_URL` (`env -u DATABASE_URL -u DB_URL`) so Laravel's URL parser cannot fall back to the primary database.
     - Sets `APP_CONFIG_CACHE=/tmp/sld-phpunit-no-config-cache.php` so a cached `bootstrap/cache/config.php` (from `php artisan optimize` / `config:cache`) cannot force tests back onto `<project>_db` while keeping the web config cache intact.
     - Sets `APP_ENV=testing` and `DB_DATABASE=testing` by default.
   - **Explicit User Overrides Are Always Preserved** (highest precedence first):
     1. Inline/caller overrides (`SLD_TEST_DB_DATABASE=my_test sld artisan test`, or `DB_DATABASE=my_test php artisan test` in Dashboard Tasks).
     2. `.env.testing` (`DB_CONNECTION`, `DB_DATABASE`, `DATABASE_URL`).
     3. `phpunit.xml` / `phpunit.xml.dist` (`<php><env .../>`, including SQLite `:memory:` or custom test DB names).
     4. Default fallback: `DB_DATABASE=testing`.
   - Non-test commands (`php artisan migrate`, `php artisan db:seed`, `php artisan tinker`, web traffic) are **never** altered and continue targeting `<project>_db`.

## 2. PHP-FPM Performance Tuning & Zero-Overhead Xdebug

On Docker Desktop (Windows / macOS) bind mounts, PHP's default OPcache (`max_accelerated_files=10000`, `revalidate_freq=2`, `enable_file_override=0`) and small `realpath_cache_size=4096K` cause repeated `stat()` syscalls across `vendor/` trees (Laravel + Filament).

SLD applies tuned development defaults both in `docker/php/Dockerfile` (`insightifytech/sld-php:*`) **and** via read-only orchestrator mounts (`90-sld-opcache.ini`, `zz-sld-pool.conf`, and dynamic `docker-php-ext-xdebug.ini`) so existing images benefit immediately:

| Setting | Default in SLD | Override Env Var / Config |
| --- | --- | --- |
| `opcache.memory_consumption` | `256` | `OPCACHE_MEMORY_CONSUMPTION` or `php_ini` |
| `opcache.interned_strings_buffer` | `32` | `OPCACHE_INTERNED_STRINGS_BUFFER` or `php_ini` |
| `opcache.max_accelerated_files` | `30000` | `OPCACHE_MAX_ACCELERATED_FILES` or `php_ini` |
| `opcache.validate_timestamps` | `1` | `OPCACHE_VALIDATE_TIMESTAMPS` or `php_ini` |
| `opcache.revalidate_freq` | `10` | `OPCACHE_REVALIDATE_FREQ` or `php_ini` |
| `opcache.enable_file_override` | `1` | `OPCACHE_ENABLE_FILE_OVERRIDE` or `php_ini` |
| `realpath_cache_size` / `ttl` | `16M` / `600` | `PHP_REALPATH_CACHE_SIZE`, `PHP_REALPATH_CACHE_TTL` |
| PHP-FPM pool (`pm = dynamic`) | `12 / 4 / 2 / 6` | `PHP_FPM_PM_MAX_CHILDREN`, `START_SERVERS`, `MIN_SPARE_SERVERS`, `MAX_SPARE_SERVERS` |
| Xdebug Zend extension | **Unloaded** when off | Enabled dynamically when `debug_mode: debug` or `profile` |

### Customizing Per Project

Override any value in `.sld/config.yaml` without rebuilding images:

```yaml
apps:
  web:
    runtime: php
    version: "8.4"
    environment:
      OPCACHE_REVALIDATE_FREQ: "2"
      PHP_FPM_PM_MAX_CHILDREN: "16"
    php_ini:
      memory_limit: "1024M"
```

