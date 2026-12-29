// Select only the platform-neutral Pi AI helpers used by the loop.
export { EventStream } from "./ai/dist/utils/event-stream.js";
export { mergeClientIdentity, PI_ATTRIBUTION } from "./ai/dist/utils/identity.js";
export { getCurrentTools, getToolStateChanges, normalizeContext, toToolDeclaration } from "./ai/dist/utils/transcript.js";

// The dispatch schema has no fields. The host validates the original arguments
// against the scoped tool and approval rules, without exposing them to JS.
export function validateToolArguments(_tool, call) {
  if (Object.keys(call.arguments).length !== 0) throw new Error("Unexpected host tool arguments");
  return {};
}
