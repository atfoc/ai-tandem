---
name: run
description: Start or attach to a named app and confirm it opens in Tandem Browser Preview.
---

Use Tandem's Preview tools when the task calls for the running web app.

1. Check the session's tools and list its launch configurations with the Preview MCP tools.
2. Start the requested configuration or explicitly attach to its development URL. If Tandem returns a pending approval, name the command or origin and direct the user to Preview to approve it.
3. Check the preview state and use the browser to confirm the app opened. Read dev server logs if startup fails.
4. If the Preview tools are missing or the browser cannot start, report the reason and mark the browser step blocked. If the user requests a server-only run, report that result separately.
