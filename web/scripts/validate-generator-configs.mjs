#!/usr/bin/env node
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import yaml from "js-yaml";

const root = process.argv[2];
if (!root) {
  console.error("usage: node validate-generator-configs.mjs <repo-root>");
  process.exit(2);
}

const fail = (message) => {
  console.error(`error: ${message}`);
  process.exitCode = 1;
};

const isMapping = (value) =>
  value !== null && typeof value === "object" && !Array.isArray(value);

const safeRelativePath = (value, what) => {
  if (typeof value !== "string" || value === "") {
    fail(`${what} is missing`);
    return null;
  }
  if (value.startsWith("/")) {
    fail(`${what} must be a relative path, got absolute path: ${value}`);
    return null;
  }
  const parts = value.split("/");
  if (parts.some((p) => p === "" || p === "." || p === "..")) {
    fail(`${what} must not contain empty, "." or ".." components: ${value}`);
    return null;
  }
  if (parts.some((p) => p.startsWith(".") || p.startsWith("_"))) {
    fail(
      `${what} must not contain components starting with "." or "_" (ignored by the Go toolchain): ${value}`,
    );
    return null;
  }
  if (parts.some((p) => p === "testdata" || p === "vendor")) {
    fail(
      `${what} must not contain testdata or vendor components (skipped by go ./... package patterns, so generated sources there would never build): ${value}`,
    );
    return null;
  }
  if (parts.some((p) => /[\s\x00-\x1f\x7f]/.test(p))) {
    fail(`${what} must not contain whitespace or control characters: ${value}`);
    return null;
  }
  return value;
};

const loadConfig = (file) => {
  const path = join(root, file);
  if (!existsSync(path)) return null;
  let doc;
  try {
    doc = yaml.load(readFileSync(path, "utf8"));
  } catch (error) {
    fail(`${file} is not valid YAML: ${error.message}`);
    return null;
  }
  if (!isMapping(doc)) {
    fail(`${file} must be a YAML mapping`);
    return null;
  }
  return doc;
};

const validateSqlc = (doc) => {
  if (String(doc.version) !== "2") {
    fail(
      `sqlc.yaml version must be "2" (sqlc v2), got: ${JSON.stringify(doc.version)}`,
    );
  }
  if (doc.plugins !== undefined) {
    fail("sqlc.yaml must not declare custom plugins");
  }
  if (!Array.isArray(doc.sql) || doc.sql.length === 0) {
    fail("sqlc.yaml must declare a non-empty sql list");
    return;
  }
  doc.sql.forEach((entry, index) => {
    const what = `sqlc.yaml sql[${index}]`;
    if (!isMapping(entry)) {
      fail(`${what} must be a mapping`);
      return;
    }
    if (entry.codegen !== undefined) {
      fail(`${what} must not declare codegen (only gen.go is supported)`);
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
    const goGen = gen.go;
    if (isMapping(goGen)) {
      const overrides = Object.keys(goGen).filter((key) =>
        key.startsWith("output_"),
      );
      if (overrides.length > 0) {
        fail(
          `${what}.gen.go must not override output file names or paths (output_* keys), got: ${overrides.join(", ")}`,
        );
      }
    }
    const out = safeRelativePath(
      isMapping(goGen) ? goGen.out : undefined,
      `${what}.gen.go.out`,
    );
    if (out !== null && !(out.startsWith("internal/") && out.endsWith("/db"))) {
      fail(
        `${what}.gen.go.out must be under internal/**/db (a declared generated path), got: ${out}`,
      );
    }
  });
};

const sqlc = loadConfig("sqlc.yaml");
if (sqlc) validateSqlc(sqlc);

const oapi = loadConfig("api/oapi-codegen.yaml");
if (oapi) {
  const out = safeRelativePath(oapi.output, "api/oapi-codegen.yaml output");
  if (
    out !== null &&
    !(out.startsWith("internal/httpapi/generated/") && out.endsWith(".go"))
  ) {
    fail(
      `api/oapi-codegen.yaml output must be a .go file under internal/httpapi/generated (a declared generated path), got: ${out}`,
    );
  }
}
