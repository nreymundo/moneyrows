import { clsx, type ClassValue } from "clsx";
import type { ComponentProps } from "react";
import { twMerge } from "tailwind-merge";

export const cn = (...inputs: ClassValue[]) => twMerge(clsx(inputs));

const BADGE = {
  secondary: "border-transparent bg-secondary text-secondary-foreground",
  outline: "border-border bg-background text-foreground",
  success:
    "border-emerald-600/30 bg-emerald-600/15 text-emerald-900 dark:bg-emerald-400/20 dark:text-emerald-100",
} as const;

export const Badge = ({
  className,
  variant = "outline",
  ...props
}: ComponentProps<"span"> & { variant?: keyof typeof BADGE }) => (
  <span
    data-slot="badge"
    className={cn(
      "inline-flex w-fit shrink-0 items-center justify-center gap-1 rounded-full border px-2 py-0.5 text-xs font-medium whitespace-nowrap [&>svg]:size-3",
      BADGE[variant],
      className,
    )}
    {...props}
  />
);
