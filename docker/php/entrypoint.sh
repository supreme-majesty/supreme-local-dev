#!/bin/sh
set -e

WWWUSER=${WWWUSER:-1000}
WWWGROUP=${WWWGROUP:-1000}

# Export tuned OPcache, realpath cache, and PHP-FPM defaults when unset
export OPCACHE_MEMORY_CONSUMPTION="${OPCACHE_MEMORY_CONSUMPTION:-256}"
export OPCACHE_INTERNED_STRINGS_BUFFER="${OPCACHE_INTERNED_STRINGS_BUFFER:-32}"
export OPCACHE_MAX_ACCELERATED_FILES="${OPCACHE_MAX_ACCELERATED_FILES:-30000}"
export OPCACHE_VALIDATE_TIMESTAMPS="${OPCACHE_VALIDATE_TIMESTAMPS:-1}"
export OPCACHE_REVALIDATE_FREQ="${OPCACHE_REVALIDATE_FREQ:-10}"
export OPCACHE_ENABLE_FILE_OVERRIDE="${OPCACHE_ENABLE_FILE_OVERRIDE:-1}"
export PHP_REALPATH_CACHE_SIZE="${PHP_REALPATH_CACHE_SIZE:-16M}"
export PHP_REALPATH_CACHE_TTL="${PHP_REALPATH_CACHE_TTL:-600}"
export PHP_FPM_PM_MAX_CHILDREN="${PHP_FPM_PM_MAX_CHILDREN:-12}"
export PHP_FPM_PM_START_SERVERS="${PHP_FPM_PM_START_SERVERS:-4}"
export PHP_FPM_PM_MIN_SPARE_SERVERS="${PHP_FPM_PM_MIN_SPARE_SERVERS:-2}"
export PHP_FPM_PM_MAX_SPARE_SERVERS="${PHP_FPM_PM_MAX_SPARE_SERVERS:-6}"

# Validate numeric UID/GID before modifying www-data
case "$WWWGROUP" in
    ''|*[!0-9]*) WWWGROUP=1000 ;;
esac
case "$WWWUSER" in
    ''|*[!0-9]*) WWWUSER=1000 ;;
esac

# Update www-data group GID if specified and different
if [ "$WWWGROUP" -ne 0 ] && [ "$WWWGROUP" -ne "$(id -g www-data 2>/dev/null || echo 0)" ]; then
    groupmod -o -g "$WWWGROUP" www-data 2>/dev/null || true
fi

# Update www-data user UID if specified and different
if [ "$WWWUSER" -ne 0 ] && [ "$WWWUSER" -ne "$(id -u www-data 2>/dev/null || echo 0)" ]; then
    usermod -o -u "$WWWUSER" -g "$WWWGROUP" www-data 2>/dev/null || true
fi

# Dynamically load Xdebug only when XDEBUG_MODE is active (not empty/off/0/false).
# Skips silently if the ini file is read-only bind-mounted by SLD's orchestrator.
if [ "$(id -u)" -eq 0 ] && [ -f /usr/local/etc/php/conf.d/xdebug.ini.disabled ]; then
    XDBG_ACTIVE=1
    case "$(printf '%s' "${XDEBUG_MODE:-off}" | tr '[:upper:]' '[:lower:]')" in
        ''|off|0|false|no) XDBG_ACTIVE=0 ;;
    esac
    if [ "$XDBG_ACTIVE" -eq 1 ]; then
        cp /usr/local/etc/php/conf.d/xdebug.ini.disabled /usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini 2>/dev/null || true
    else
        rm -f /usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini 2>/dev/null || true
    fi
fi

# If running as root for CLI commands (artisan, composer, bash), step down to www-data
if [ "$(id -u)" -eq 0 ]; then
    if [ "$1" != "php-fpm" ]; then
        exec gosu www-data "$@"
    fi
fi

exec "$@"
