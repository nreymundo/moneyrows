import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import yaml from "js-yaml";

test("v1 automation compatibility", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "automation-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const baseline = "api/openapi.yaml";
  const candidate = join(dir, "candidate.json");
  const spec = yaml.load(readFileSync(baseline, "utf8"));
  function check(mutate, expected) {
    const next = structuredClone(spec);
    mutate(next.paths, next.components.schemas);
    writeFileSync(candidate, JSON.stringify(next));
    const result = spawnSync(
      process.execPath,
      ["web/scripts/check-compatibility.mjs", baseline, candidate],
      { encoding: "utf8" },
    );
    assert.equal(result.status, expected, result.stderr);
    if (expected) assert.match(result.stderr, /breaking change/);
  }
  check((paths, schemas) => {
    delete paths["/transactions"].get;
    delete schemas.CreateTransactionRequest.properties.counterparty_id;
    schemas.CreateTransactionRequest.properties.memo = { type: "string" };
    schemas.ActiveCategory.properties.label = { type: "string" };
    const responses = paths["/transactions"].post.responses;
    responses[503] = responses.default;
    paths["/transactions"].post["x-moneyrows-submission"].max_bytes++;
  }, 0);
  check((paths) => delete paths["/categories"].get, 1);
  check((paths) => paths["/transactions"].post.security.pop(), 1);
  check((paths) => delete paths["/transactions"].post.responses[200], 1);
  check((paths) => {
    paths["/transactions"].post.responses[503] = {
      description: "Unavailable",
      content: { "text/plain": { schema: { type: "string" } } },
    };
  }, 1);
  check((paths) => paths["/transactions"].post.parameters.pop(), 1);
  check(
    (paths) =>
      paths["/transactions"].post["x-moneyrows-submission"].max_bytes--,
    1,
  );
  check(
    (_, schemas) => schemas.CreateTransactionRequest.required.push("notes"),
    1,
  );
  check((_, schemas) => schemas.TransactionType.enum.pop(), 1);
  check((_, schemas) => schemas.ActiveCategory.required.pop(), 1);
  check((_, schemas) => delete schemas.FieldError.properties.code, 1);
  check(
    (paths) => delete paths["/transactions"].post["x-moneyrows-submission"],
    1,
  );
});
