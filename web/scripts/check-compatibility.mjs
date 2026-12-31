import { readFileSync } from "node:fs";
import { isDeepStrictEqual as equal } from "node:util";
import yaml from "js-yaml";

const read = (file) => yaml.load(readFileSync(file, "utf8"));

async function published() {
  const releases = "https://api.github.com/repos/nreymundo/moneyrows/releases";
  const get = (url) => fetch(url, { signal: AbortSignal.timeout(30000) });
  const latest = await get(`${releases}/latest`);
  if (latest.status === 404) {
    const list = await get(`${releases}?per_page=1`);
    if (list.ok && equal(await list.json(), [])) {
      console.log(
        "No published release yet; checking the v1 automation surface.",
      );
      process.exit(0);
    }
  }
  if (!latest.ok)
    throw new Error(`Latest release lookup failed: ${latest.status}`);
  const release = await latest.json();
  const asset = release.assets.find((a) => a.name === "openapi.yaml");
  if (!asset) throw new Error(`Missing openapi.yaml on ${release.tag_name}`);
  const response = await get(asset.browser_download_url);
  if (!response.ok)
    throw new Error(`Contract download failed: ${response.status}`);
  console.log(`Checking automation against ${release.tag_name}`);
  return yaml.load(await response.text());
}

function requireCompatible(ok, location) {
  if (!ok) throw new Error(`breaking change: ${location}`);
}

function resolve(spec, value) {
  if (!value || typeof value !== "object") return value;
  if (Array.isArray(value)) return value.map((v) => resolve(spec, v));
  const { $ref, ...fields } = value;
  if ($ref) {
    const target = $ref
      .split("/")
      .slice(1)
      .reduce((obj, k) => obj?.[k], spec);
    requireCompatible(
      $ref.startsWith("#/components/") && target && !Object.keys(fields).length,
      $ref,
    );
    return resolve(spec, target);
  }
  return Object.fromEntries(
    Object.entries(fields).map(([k, v]) => [k, resolve(spec, v)]),
  );
}

function operations(spec) {
  const result = {};
  const bearer = spec.components.securitySchemes.bearerAuth;
  requireCompatible(
    bearer?.type === "http" && bearer.scheme === "bearer",
    "bearerAuth",
  );
  for (const [path, item] of Object.entries(spec.paths)) {
    for (const [method, operation] of Object.entries(item)) {
      const key = `${method} ${path}`;
      const marked = operation["x-moneyrows-automation"] === true;
      const security = operation.security ?? spec.security ?? [];
      requireCompatible(
        marked === security.some((s) => "bearerAuth" in s),
        key,
      );
      if (!marked) continue;
      requireCompatible(
        security.some((s) => equal(s, { bearerAuth: [] })),
        key,
      );
      const servers = operation.servers ?? item.servers ?? spec.servers;
      requireCompatible(
        servers?.some((s) => s.url === "/api/v1"),
        key,
      );
      const parameters = [
        ...(item.parameters ?? []),
        ...(operation.parameters ?? []),
      ];
      result[key] = resolve(spec, { ...operation, parameters });
    }
  }
  requireCompatible(
    equal(Object.keys(result).sort(), [
      "get /categories",
      "post /transactions",
    ]),
    "automation routes",
  );
  return result;
}

function schema(old, next, request, location) {
  requireCompatible(next, location);
  const [narrow, wide] = request ? [old, next] : [next, old];
  for (const field of wide.required ?? []) {
    requireCompatible(
      narrow.required?.includes(field),
      `${location} required ${field}`,
    );
  }
  if (wide.enum) {
    requireCompatible(
      narrow.enum?.every((v) => wide.enum.includes(v)),
      `${location} enum`,
    );
  }
  for (const [field, previous] of Object.entries(old.properties ?? {})) {
    if (request && field === "counterparty_id") continue;
    schema(previous, next.properties?.[field], request, `${location}.${field}`);
  }
  if (old.items) schema(old.items, next.items, request, `${location}[]`);
  for (const key of new Set([...Object.keys(old), ...Object.keys(next)])) {
    if (
      [
        "required",
        "enum",
        "properties",
        "items",
        "description",
        "example",
        "examples",
        "title",
      ].includes(key)
    )
      continue;
    let ok = equal(old[key], next[key]);
    if (["minimum", "minLength", "minItems"].includes(key)) {
      ok = wide[key] == null || narrow[key] >= wide[key];
    } else if (["maximum", "maxLength", "maxItems"].includes(key)) {
      ok = wide[key] == null || narrow[key] <= wide[key];
    }
    requireCompatible(ok, `${location} ${key}`);
  }
}

function content(old, next, request, location) {
  for (const [type, media] of Object.entries(old.content)) {
    schema(
      media.schema,
      next?.content?.[type]?.schema,
      request,
      `${location} ${type}`,
    );
  }
}

const [baseline, candidate = "api/openapi.yaml"] = process.argv.slice(2);
const current = operations(read(candidate));
const previous = operations(baseline ? read(baseline) : await published());
for (const [name, old] of Object.entries(previous)) {
  const next = current[name];
  for (const [key, value] of Object.entries(
    old["x-moneyrows-submission"] ?? {},
  )) {
    const updated = next["x-moneyrows-submission"]?.[key];
    if (key === "errors" || key === "outcomes") {
      for (const [status, code] of Object.entries(value)) {
        requireCompatible(
          updated?.[status] === code,
          `${name} ${status} ${code}`,
        );
      }
    } else if (key === "max_bytes") {
      requireCompatible(
        Number.isSafeInteger(updated) && updated >= value,
        `${name} ${key}`,
      );
    } else {
      requireCompatible(equal(value, updated), `${name} ${key}`);
    }
  }
  const parameterKey = (p) => `${p.in} ${p.name}`;
  const params = new Map(next.parameters.map((p) => [parameterKey(p), p]));
  for (const param of old.parameters) {
    const key = parameterKey(param);
    const updated = params.get(key);
    requireCompatible(
      updated && updated.required === param.required,
      `${name} ${key}`,
    );
    schema(param.schema, updated.schema, true, `${name} ${key}`);
    params.delete(key);
  }
  for (const param of params.values())
    requireCompatible(!param.required, `${name} ${param.name}`);
  requireCompatible(
    Boolean(old.requestBody?.required) === Boolean(next.requestBody?.required),
    `${name} body`,
  );
  if (old.requestBody) content(old.requestBody, next.requestBody, true, name);
  for (const status of Object.keys({ ...old.responses, ...next.responses })) {
    const response =
      old.responses[status] ??
      old.responses[`${status[0]}XX`] ??
      old.responses.default;
    if (response)
      content(response, next.responses[status], false, `${name} ${status}`);
  }
}
