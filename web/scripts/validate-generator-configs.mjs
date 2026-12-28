#!/usr/bin/env node
// Validate generator configs before any generator runs (invoked from
// scripts/generate.sh). Only the supported outputs are allowed, matching the
// directories declared in scripts/generated-paths.conf: sqlc v2 emitting Go
// under internal/**/db and oapi-codegen emitting a .go file under
// internal/httpapi/generated. Anything else — absolute paths, ".." escapes,
// missing outputs, other plugins or output modes, undeclared directories —
// is rejected so a config cannot redirect generation outside the declared
// generated paths. The YAML is parsed with the pinned js-yaml dependency,
// never with line-oriented pattern matching, so inline flow mappings, quoted
// keys and multiline scalars cannot bypass validation.
//
// Usage: node web/scripts/validate-generator-configs.mjs <repo-root>

import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import yaml from "js-yaml";

const root = process.argv[2];
if (!root) {
  console.error("usage: node validate-generator-configs.mjs <repo-root>");
  process.exit(2);
}

let failures = 0;
const fail = (message) => {
  console.error(`error: ${message}`);
  failures += 1;
};

const isMapping = (value) =>
  value !== null && typeof value === "object" && !Array.isArray(value);

// A safe output path is a non-empty relative path without "", "." or ".."
// components, so it cannot escape the repository root. Returns the path on
// success, null after reporting a failure.
const safeRelativePath = (value, what) => {
  if (typeof value !== "string" || value === "") {
    fail(`${what} is missing`);
    return null;
  }
  if (value.startsWith("/")) {
    fail(`${what} must be a relative path, got absolute path: ${value}`);
    return null;
  }
  if (value.split("/").some((part) => part === "" || part === "." || part === "..")) {
    fail(`${what} must not contain empty, "." or ".." components: ${value}`);
    return null;
  }
  return value;
};

const loadConfig = (path, what) => {
  let doc;
  try {
    doc = yaml.load(readFileSync(path, "utf8"));
  } catch (error) {
    fail(`${what} is not valid YAML: ${error.message}`);
    return null;
  }
  if (!isMapping(doc)) {
    fail(`${what} must be a YAML mapping`);
    return null;
  }
  return doc;
};

// sqlc v2: every sql entry generates Go into internal/**/db and nothing else.
const sqlcPath = join(root, "sqlc.yaml");
if (existsSync(sqlcPath)) {
  const doc = loadConfig(sqlcPath, "sqlc.yaml");
  if (doc) {
    if (String(doc.version) !== "2") {
      fail(`sqlc.yaml version must be "2" (sqlc v2), got: ${JSON.stringify(doc.version)}`);
    }
    if (doc.plugins !== undefined) {
      fail("sqlc.yaml must not declare custom plugins");
    }
    if (!Array.isArray(doc.sql) || doc.sql.length === 0) {
      fail("sqlc.yaml must declare a non-empty sql list");
    } else {
      doc.sql.forEach((entry, index) => {
        const what = `sqlc.yaml sql[${index}]`;
        if (!isMapping(entry)) {
          fail(`${what} must be a mapping`);
          return;
        }
        const gen = entry.gen;
        if (!isMapping(gen)) {
          fail(`${what}.gen is missing (only the go output is supported)`);
          return;
        }
        const modes = Object.keys(gen);
        if (modes.some((mode) => mode !== "go")) {
          fail(`${what}.gen supports only the go output, got: ${modes.join(", ")}`);
        }
        const out = safeRelativePath(isMapping(gen.go) ? gen.go.out : undefined, `${what}.gen.go.out`);
        if (out !== null && out !== "internal/db" && !(out.startsWith("internal/") && out.endsWith("/db"))) {
          fail(`${what}.gen.go.out must be under internal/**/db (a declared generated path), got: ${out}`);
        }
      });
    }
  }
}

// oapi-codegen: a single .go output under internal/httpapi/generated.
const oapiPath = join(root, "api", "oapi-codegen.yaml");
if (existsSync(oapiPath)) {
  const doc = loadConfig(oapiPath, "api/oapi-codegen.yaml");
  if (doc) {
    const out = safeRelativePath(doc.output, "api/oapi-codegen.yaml output");
    if (out !== null && !(out.startsWith("internal/httpapi/generated/") && out.endsWith(".go"))) {
      fail(
        `api/oapi-codegen.yaml output must be a .go file under internal/httpapi/generated (a declared generated path), got: ${out}`,
      );
    }
  }
}

if (failures > 0) {
  process.exit(1);
}
