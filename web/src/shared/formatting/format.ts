const formatScaled2 = (n: number): [string, string] => {
  const b = BigInt(n);
  const neg = b < 0n;
  const abs = neg ? -b : b;
  const whole = (abs / 100n).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  const frac = (abs % 100n).toString().padStart(2, "0");
  return [neg ? "-" : "", `${whole}.${frac}`];
};

export const formatEurCents = (cents: number): string => {
  const [sign, text] = formatScaled2(cents);
  return `${sign}€${text}`;
};

export const formatOptionalEurCents = (cents: number | null): string =>
  cents === null ? "—" : formatEurCents(cents);

export const formatAxisEurCents = (value: number): string =>
  Number.isFinite(value) ? formatEurCents(Math.round(value)) : "";

const COMPACT = new Intl.NumberFormat("en-US", {
  notation: "compact",
  maximumFractionDigits: 1,
});

export const formatAxisTick = (value: number): string =>
  !Number.isFinite(value) || Math.abs(value) < 100_000
    ? formatAxisEurCents(value)
    : `${value < 0 ? "-" : ""}€${COMPACT.format(Math.abs(value) / 100)}`;

const MONTHS = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split(" ");

export const formatYearMonth = (ym: string): string => {
  const [y, m] = ym.split("-");
  const name = MONTHS[Number(m) - 1];
  return y && name ? `${name} ${y}` : ym;
};

export const formatAmountInput = (cents: number): string =>
  formatEurCents(cents).replace(/[€,]/g, "");

export const formatRateBps = (bps: number | null): string => {
  if (bps === null) return "—";
  const [sign, text] = formatScaled2(bps);
  return `${sign}${text}%`;
};

const pad2 = (n: number) => String(n).padStart(2, "0");

export const localTodayISO = (d = new Date()): string =>
  `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;

export const localToday = (d = new Date()): string =>
  `${pad2(d.getDate())}/${pad2(d.getMonth() + 1)}/${d.getFullYear()}`;

export const formatLocalInstant = (iso: string): string => {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return `${localToday(d)} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
};

export const formatCalendarDate = (iso: string): string => {
  const [y, m, d] = iso.split("-");
  return y && m && d ? `${d}/${m}/${y}` : iso;
};

export const msUntilNextLocalMidnight = (now = new Date()): number => {
  const next = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate() + 1,
    0,
    0,
    0,
    0,
  );
  return Math.max(1, next.getTime() - now.getTime());
};
