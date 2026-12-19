# Go single binary with embedded HTMX frontend

Moulinette is a Go application compiled to a single binary, served with `./moulinette -serve`. The web frontend uses Go templates + HTMX, embedded via `embed.FS` — no Node.js build step, no separate frontend server. This keeps deployment trivial on a NAS: copy one binary, run it.

Considered: Python/FastAPI (rejected — user wants Go for single-binary distribution), React/Svelte SPA (rejected — adds Node.js build chain for a mostly status-display UI).
