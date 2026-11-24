import { cpSync, mkdirSync, readFileSync, rmSync } from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";

const require = createRequire(import.meta.url);
const source = path.dirname(fileURLToPath(import.meta.url));
const files = ["worker.mjs", "origins.mjs", "package.json", "Dockerfile", "seccomp.json", "NOTICE"];

function build(output) {
  let dependency;
  try {
    dependency = require.resolve("playwright-core/package.json");
  } catch {
    throw new Error("Run npm ci in the repository root to install the pinned Playwright dependency");
  }
  const expected = JSON.parse(readFileSync(path.join(source, "package.json"), "utf8")).dependencies["playwright-core"];
  const installed = JSON.parse(readFileSync(dependency, "utf8")).version;
  if (installed !== expected) throw new Error(`The preview worker requires Playwright ${expected}. Run npm ci in the repository root.`);
  const dockerfile = readFileSync(path.join(source, "Dockerfile"), "utf8");
  if (!dockerfile.startsWith(`FROM mcr.microsoft.com/playwright:v${installed}-noble\n`)) throw new Error("The preview Docker image must match the Playwright dependency");

  const dest = path.resolve(output);
  if (dest === source || source.startsWith(`${dest}${path.sep}`)) throw new Error("Choose a separate bundle folder");
  mkdirSync(dest, { recursive: true });
  const browserLibrary = path.join(dest, "node_modules", "playwright-core");
  rmSync(browserLibrary, { recursive: true, force: true });
  mkdirSync(path.dirname(browserLibrary), { recursive: true });
  cpSync(path.dirname(dependency), browserLibrary, { recursive: true });
  for (const name of files) cpSync(path.join(source, name), path.join(dest, name));
  cpSync(path.join(path.dirname(dependency), "LICENSE"), path.join(dest, "LICENSE"));
}

try {
  const [flag, output, ...extra] = process.argv.slice(2);
  if (flag !== "--out" || !output || extra.length) throw new Error("Usage: node build.mjs --out <bundle folder>");
  build(output);
} catch (err) {
  console.error(err.message);
  process.exitCode = 1;
}
