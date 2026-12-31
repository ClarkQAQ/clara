# Downstream modules

Create a directory with a [module.json](../docs/modules.md) here. Keep business sources, tests, and extension bindings together. Commit the generated assembly and clients with the hand-written sources. No directory takes precedence over another.

For a [whole-module takeover](../docs/modules.md#take-over-a-shared-module), retain the original module ID, set `replaces` to its upstream directory and keep all required public contracts. For a [single CloudService method](../docs/modules.md#extend-the-original-cloudservice), embed the selected handler and override the method in your own package.

Use the [`$clara-custom` skill](../.agents/skills/clara-custom/SKILL.md). Try one of these prompts.

- `$clara-custom Override GetAuthMethods in custom/site and verify that other account methods still use the built-in handler.`
- `$clara-custom Preview the upgrade from the last integrated revision to upstream/master and report conflicts without changing files.`
- `$clara-custom Integrate upstream/master, preserve our custom behavior, regenerate clients, run the affected tests and report what needs review. Leave the changes uncommitted.`

Use the fork's actual upstream ref. For generated conflicts see [rebuild instructions](../docs/modules.md#rebuild-conflicted-outputs).
