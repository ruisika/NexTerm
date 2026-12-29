# Embedded Pi loop

NexTerm runs Pi Agent Core 1.12.0 in Goja inside the Go process. Desktop and mobile builds embed the same program as the server used by browser clients. The bundle is checked in, so starting a session never installs packages or starts a Node or Pi process.

- `bridge.mjs` calls Pi's `runAgentLoopContinue` for turn continuation, sequential tool dispatch and termination. Each run has its own VM. Only call IDs, tool names, stop conditions and projected message sizes and roles cross the VM boundary.
- `../pirunner` owns the actual messages and calls the configured streaming model and permission-checked tools. Eino types, middleware, event delivery and the checkpoint store remain at this boundary. `legacy.go` reads pre-Pi checkpoints and never starts the former agent.
- Pi Coding Agent's `findCutPoint` selects the retained suffix. NexTerm applies the provider budget, generates summaries through the configured model, and stores the number of retained messages alongside the existing summary. Manual summaries and older summaries without a retained count continue to replace the preceding history.
- Pi CLI extensions, local shell commands, session files and credentials are outside the embedded runtime. All tool access goes through NexTerm's registry.

## Updating the bundle

Run `node internal/ai/picore/generate.mjs --check` to verify the checked-in bundle. Regeneration requires Node, tar and access to the npm registry. Normal Go builds use the embedded file directly.

When updating Pi, pin the package versions and integrity digests in `generate.mjs`, review the upstream loop, cut-point functions and helper imports, and update the source hashes, licenses and third-party notices. Run `node internal/ai/picore/generate.mjs`, then verify the bundle and the agent, subagent and terminal takeover tests. The only use of the old chat agent constructor is a test fixture that produces real pre-upgrade checkpoints.
