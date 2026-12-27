import js from "@eslint/js";
import jsxA11y from "eslint-plugin-jsx-a11y";
import reactHooks from "eslint-plugin-react-hooks";
import tseslint from "typescript-eslint";

// Type-aware linting for the frontend (#15): recommended correctness rules
// from ESLint and typescript-eslint plus react-hooks and jsx-a11y, with no
// arbitrary style rules. Generated API types (src/api/generated) are committed
// but never hand-edited: tsc still type-checks them while style linting exempts
// them (see .gitattributes and scripts/generated-paths.conf).
export default tseslint.config(
  {
    ignores: ["dist/", "node_modules/", "src/api/generated/"],
  },
  {
    files: ["src/**/*.{ts,tsx}", "vite.config.ts"],
    extends: [
      js.configs.recommended,
      ...tseslint.configs.recommendedTypeChecked,
      reactHooks.configs.flat.recommended,
      jsxA11y.flatConfigs.recommended,
    ],
    languageOptions: {
      parserOptions: {
        projectService: true,
        tsconfigRootDir: import.meta.dirname,
      },
    },
  },
);
