import createClient from "openapi-fetch";
import type { paths } from "./generated/types";

export const api = createClient<paths>({
  baseUrl: `${window.location.origin}/api/v1`,
  fetch: (input) => globalThis.fetch(input),
});
