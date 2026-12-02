# Custom ESLint Rules

Local ESLint plugin registered as `maestro` in [`eslint.config.mjs`](../eslint.config.mjs). Rules are defined in this directory and exported via [`plugin.mjs`](./plugin.mjs).

## Adding a rule

1. Create `<rule-name>.mjs`
2. Register it in [`plugin.mjs`](./plugin.mjs)
3. Enable it in [`eslint.config.mjs`](../eslint.config.mjs)
4. Add tests in `<rule-name>.test.mjs` and add to [`BUILD.bazel`](./BUILD.bazel)

## Testing

```bash
bazel test //eslint-rules:test
```
