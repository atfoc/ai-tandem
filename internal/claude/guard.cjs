const { readFileSync } = require("node:fs");
const { isAbsolute, relative, sep } = require("node:path");

const [appRoot, base, source, gitDir, commonDir, appReason, sourceReason] = process.argv.slice(1);
const { tool_name: tool, tool_input: input = {} } = JSON.parse(readFileSync(0, "utf8"));

function within(folder, path) {
  if (!folder || typeof path !== "string" || path === "") return false;
  const rel = relative(folder, path);
  return !isAbsolute(rel) && rel !== ".." && !rel.startsWith(".." + sep);
}

// Match the same shell commands and file operations as the CLI deny rules. Search tools
// can also name a path directly. Ignore transcript metadata and payloads such as file contents.
const command = tool === "Bash" && typeof input.command === "string" ? input.command : "";
const path = input.file_path ?? input.path;
const writes = tool === "Edit" || tool === "Write";
const reads = tool === "Read" || tool === "Grep" || tool === "Glob";

let reason;
if ((base && command.includes(base)) || ((reads || writes) && within(appRoot, path))) {
  reason = appReason;
} else if (source && (command.includes(source) || (writes && within(source, path)) ||
    ((reads || writes) && (within(gitDir, path) || within(commonDir, path))))) {
  reason = sourceReason;
}

if (reason) {
  console.log(JSON.stringify({
    hookSpecificOutput: {
      hookEventName: "PreToolUse",
      permissionDecision: "deny",
      permissionDecisionReason: reason,
    },
  }));
}
