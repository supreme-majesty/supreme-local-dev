package orchestrate

// RouterStaticConfig is the router's Traefik static configuration. SLD writes
// it to its data directory and starts the router with --configFile, so it
// can change without publishing a new router image (docker/router/traefik.yml
// is the image's built-in copy and is kept the same).
//
// The access log goes to stdout as JSON, one line per request; X-Ray streams
// it from the router container. Only non-sensitive headers needed for traffic
// filtering (User-Agent, X-Forwarded-Host, Cf-Ray, Content-Type) are kept.
const RouterStaticConfig = `entryPoints:
  web:
    address: ":80"
    forwardedHeaders:
      trustedIPs:
        - "127.0.0.1/32"
        - "10.0.0.0/8"
        - "172.16.0.0/12"
        - "192.168.0.0/16"
        - "::1/128"
        - "fc00::/7"
  websecure:
    address: ":443"
    forwardedHeaders:
      trustedIPs:
        - "127.0.0.1/32"
        - "10.0.0.0/8"
        - "172.16.0.0/12"
        - "192.168.0.0/16"
        - "::1/128"
        - "fc00::/7"
    http:
      middlewares:
        - sld-https@file

providers:
  docker:
    exposedByDefault: false
    network: "sld-global"
    watch: true
  file:
    directory: "/etc/traefik/dynamic"
    watch: true

api:
  dashboard: false

ping: {}

accessLog:
  format: json
  fields:
    defaultMode: keep
    headers:
      defaultMode: drop
      names:
        User-Agent: keep
        X-Forwarded-Host: keep
        Cf-Ray: keep
        Content-Type: keep
`

// RouterDynamicMiddlewares is written to /etc/traefik/dynamic/sld-middlewares.yml
// so every HTTPS (websecure) route automatically passes reverse-proxy TLS
// signals (X-Forwarded-Ssl, Front-End-Https) and upgrades any mixed-content
// http:// asset URLs emitted by backends that have not configured TrustProxies.
const RouterDynamicMiddlewares = `# Managed by SLD. Do not edit.
http:
  middlewares:
    sld-https:
      headers:
        customRequestHeaders:
          X-Forwarded-Ssl: "on"
          Front-End-Https: "on"
        contentSecurityPolicy: "upgrade-insecure-requests"
`
