# SLD Desktop — Native System Tray & Global Quick Launcher

Cross-platform **Tauri v2** desktop companion for Supreme Local Dev (Windows, macOS, Linux).

## Features
- Native **System Tray** icon with one-click access to the Dashboard and Quick Launcher.
- Global **`Ctrl+Shift+Space`** Spotlight-style overlay backed by `GET /api/v2/launcher`.
- Fuzzy search across running/stopped projects, `.test` URLs, Service Topology Map, Security Radar, X-Ray, Mail, and Database Studio.

## Prerequisites
- Rust toolchain (`rustup`)
- Node.js 20+
- Running SLD control plane at `http://127.0.0.1:2025`

## Run & Build
```bash
cd sld-desktop
npm install
npm run dev     # Run tray + launcher locally
npm run build   # Build native .msi / .dmg / .AppImage installer
```

