// Integration excerpts from packages/runtime/src/desktop-runtime-closed-read-scene.ts
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L250 ExpressionStatement
await execute("config", input.readConfig ? async () => {
    const config = record(record(await input.readConfig!()).config), features = record(config.features);
    const provider = config.model_provider;
    const projection = {
      modelProvider: typeof provider === "string" && ["team_bridge", "openai", "codexpp_bridge"].includes(provider) ? provider : "other_or_missing",
      webSearch: typeof config.web_search === "string" && ["disabled", "cached", "live"].includes(config.web_search) ? config.web_search : "other_or_missing",
      sandboxMode: typeof config.sandbox_mode === "string" && ["read-only", "workspace-write", "danger-full-access"].includes(config.sandbox_mode)
        ? config.sandbox_mode : "other_or_missing",
      features: Object.fromEntries(DIAGNOSTIC_FEATURES.map(key => [key, typeof features[key] === "boolean" ? features[key] : null])),
    };
    result.config.projection = projection; result.config.projectionSha256 = digest(projection);
  } : undefined);
