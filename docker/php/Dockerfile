ARG PHP_VERSION=8.3
FROM php:${PHP_VERSION}-fpm-bookworm
LABEL org.opencontainers.image.source="https://github.com/supreme-majesty/supreme-local-dev" \
      org.opencontainers.image.title="SLD PHP" \
      org.opencontainers.image.description="PHP-FPM runtime for Supreme Local Dev projects"

# Install mlocati/docker-php-extension-installer
ADD --chmod=0755 https://github.com/mlocati/docker-php-extension-installer/releases/latest/download/install-php-extensions /usr/local/bin/

# Install system dependencies, tools, and extensions
RUN apt-get update && apt-get install -y --no-install-recommends \
        git \
        curl \
        unzip \
        libfcgi-bin \
        gosu \
    && rm -rf /var/lib/apt/lists/* \
    && install-php-extensions \
        pdo_mysql \
        pdo_pgsql \
        redis \
        gd \
        zip \
        bcmath \
        intl \
        mbstring \
        opcache \
        pcntl \
        exif \
        soap \
        sockets \
        xdebug \
    && install-php-extensions @composer

# Tuned development defaults (all overridable via env vars or .sld/config.yaml php_ini)
ENV XDEBUG_MODE=off \
    OPCACHE_MEMORY_CONSUMPTION=256 \
    OPCACHE_INTERNED_STRINGS_BUFFER=32 \
    OPCACHE_MAX_ACCELERATED_FILES=30000 \
    OPCACHE_VALIDATE_TIMESTAMPS=1 \
    OPCACHE_REVALIDATE_FREQ=10 \
    OPCACHE_ENABLE_FILE_OVERRIDE=1 \
    PHP_REALPATH_CACHE_SIZE=16M \
    PHP_REALPATH_CACHE_TTL=600 \
    PHP_FPM_PM_MAX_CHILDREN=12 \
    PHP_FPM_PM_START_SERVERS=4 \
    PHP_FPM_PM_MIN_SPARE_SERVERS=2 \
    PHP_FPM_PM_MAX_SPARE_SERVERS=6

# Configure PHP-FPM ping endpoint and tuned pool for concurrent Laravel/Filament requests
RUN { \
        echo "[www]"; \
        echo "ping.path = /ping"; \
        echo "ping.response = pong"; \
    } > /usr/local/etc/php-fpm.d/zz-sld-ping.conf \
    && { \
        echo "[www]"; \
        echo "pm = dynamic"; \
        echo "pm.max_children = \${PHP_FPM_PM_MAX_CHILDREN}"; \
        echo "pm.start_servers = \${PHP_FPM_PM_START_SERVERS}"; \
        echo "pm.min_spare_servers = \${PHP_FPM_PM_MIN_SPARE_SERVERS}"; \
        echo "pm.max_spare_servers = \${PHP_FPM_PM_MAX_SPARE_SERVERS}"; \
        echo "pm.max_requests = 500"; \
    } > /usr/local/etc/php-fpm.d/zz-sld-pool.conf

# Keep Xdebug disabled at startup when XDEBUG_MODE=off to eliminate idle Zend
# extension overhead; sld-php-entrypoint enables it dynamically when toggled on.
RUN rm -f /usr/local/etc/php/conf.d/docker-php-ext-xdebug.ini \
    && { \
        echo "zend_extension=xdebug.so"; \
        echo "xdebug.mode=\${XDEBUG_MODE}"; \
        echo "xdebug.start_with_request=yes"; \
        echo "xdebug.client_host=host.docker.internal"; \
    } > /usr/local/etc/php/conf.d/xdebug.ini.disabled

# Tuned OPcache & realpath cache defaults for Docker Desktop / Windows / macOS bind mounts
RUN { \
        echo "opcache.enable=1"; \
        echo "opcache.enable_cli=0"; \
        echo "opcache.memory_consumption=\${OPCACHE_MEMORY_CONSUMPTION}"; \
        echo "opcache.interned_strings_buffer=\${OPCACHE_INTERNED_STRINGS_BUFFER}"; \
        echo "opcache.max_accelerated_files=\${OPCACHE_MAX_ACCELERATED_FILES}"; \
        echo "opcache.validate_timestamps=\${OPCACHE_VALIDATE_TIMESTAMPS}"; \
        echo "opcache.revalidate_freq=\${OPCACHE_REVALIDATE_FREQ}"; \
        echo "opcache.enable_file_override=\${OPCACHE_ENABLE_FILE_OVERRIDE}"; \
        echo "opcache.fast_shutdown=1"; \
        echo "realpath_cache_size=\${PHP_REALPATH_CACHE_SIZE}"; \
        echo "realpath_cache_ttl=\${PHP_REALPATH_CACHE_TTL}"; \
    } > /usr/local/etc/php/conf.d/90-sld-opcache.ini

# Development PHP ini overrides
RUN { \
        echo "upload_max_filesize = 128M"; \
        echo "post_max_size = 128M"; \
        echo "memory_limit = 512M"; \
        echo "max_execution_time = 600"; \
        echo "variables_order = 'EGPCS'"; \
    } > /usr/local/etc/php/conf.d/sld-dev.ini

COPY entrypoint.sh /usr/local/bin/sld-php-entrypoint
COPY sld-php-healthcheck /usr/local/bin/sld-php-healthcheck
RUN sed -i 's/\r$//' /usr/local/bin/sld-php-entrypoint /usr/local/bin/sld-php-healthcheck \
    && chmod +x /usr/local/bin/sld-php-entrypoint /usr/local/bin/sld-php-healthcheck

WORKDIR /app

EXPOSE 9000

HEALTHCHECK --interval=5s --timeout=2s --start-period=5s --retries=3 \
    CMD /usr/local/bin/sld-php-healthcheck || exit 1

ENTRYPOINT ["/usr/local/bin/sld-php-entrypoint"]
CMD ["php-fpm"]
