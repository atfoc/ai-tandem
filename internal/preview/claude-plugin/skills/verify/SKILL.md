---
name: verify
description: Verify a web app through browser interactions, DOM inspection, console checks, and screenshots in Tandem.
---

Use the Tandem Preview MCP tools to verify the requested browser behavior.

1. Check session tool availability and use the Tandem run skill if the app needs to start.
2. Use an accessibility snapshot to select controls and exercise the requested flow. Use the phone preset for a 375 × 812 CSS viewport with touch and device pixel ratio 3, or set the dimensions the user requested.
3. Check the resulting UI and recent browser errors. Capture screenshots for visual checks so the user can open them in the chat.
4. Report each check as passed, failed, or blocked, with what you observed. If the requested interaction or emulation is unavailable, report **browser verification blocked** with the reason and the checks you completed. A screenshot-only fallback can provide visual evidence within its reported device capabilities.
