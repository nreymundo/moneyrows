export const normName = (raw: string) =>
  raw
    .replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "")
    .replace(/\p{White_Space}+/gu, " ")
    .normalize("NFC");

export const validateName = (raw: string, label: string): string | null => {
  const s = normName(raw);
  if (!s)
    return `Enter ${/^[aeiou]/i.test(label) ? "an" : "a"} ${label.toLowerCase()}.`;
  return [...s].length > 200
    ? `${label} must be 200 characters or fewer.`
    : null;
};

export const parseAmount = (raw: string): number | string => {
  const s = raw.trim();
  const m = /^(?:(\d+)(?:[.,](\d+))?|[.,](\d+))$/.exec(s);
  const f = m?.[2] ?? m?.[3] ?? "";
  if (!s) return "Enter an amount.";
  if (!m) return "Enter €0.01–€9,999,999.99.";
  if (f.length > 2) return "Use at most two decimal places.";
  const w = (m[1] ?? "0").replace(/^0+/, "") || "0";
  const c = w.length > 7 ? 0 : Number(w) * 100 + Number(f.padEnd(2, "0"));
  return c >= 1 && c <= 999_999_999 ? c : "Must be €0.01–€9,999,999.99.";
};

export const parseDate = (raw: string): string | null => {
  const m = /^(\d{2})\/(\d{2})\/(\d{4})$/.exec(raw.trim());
  if (!m) return null;
  const iso = `${m[3]}-${m[2]}-${m[1]}`;
  const dt = new Date(`${iso}T00:00:00Z`);
  if (Number.isNaN(dt.getTime()) || !dt.toISOString().startsWith(iso))
    return null;
  return iso >= "1900-01-01" && iso <= "2100-12-31" ? iso : null;
};

export const validateDate = (raw: string): string | null =>
  parseDate(raw) ? null : "Enter DD/MM/YYYY (1900–2100).";

export const validateDateRangeEnd = (
  start: string,
  end: string,
  required = false,
): string | null => {
  const err = required || end.trim() ? validateDate(end) : null;
  if (err) return err;
  const s = parseDate(start),
    e = parseDate(end);
  return s && e && s > e ? "End date must be on or after start date." : null;
};
