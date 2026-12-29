import { runAgentLoopContinue } from "./agent/dist/agent-loop.js";
import { findCutPoint } from "./cut.mjs";

export function firstKept(entries, keepRecentTokens) {
  const projected = Array.from(entries, ({ Role, Tokens }) => ({ role: Role, Tokens }));
  return findCutPoint(projected, 0, projected.length, keepRecentTokens).firstKeptEntryIndex;
}

// Streamed text, arguments and approvals stay in the host. Only call identities
// cross the VM boundary. A completed stream exposes its final result to Pi.
export function run(host) {
  const tools = [];
  let truncated = false;
  let terminate = false;

  function stream() {
    const turn = host.Model();
    truncated = turn.Truncated;
    const content = Array.from(turn.Calls ?? [], ({ ID, Name }) => ({
      type: "toolCall", id: ID, name: Name, arguments: {},
    }));
    tools.length = 0;
    for (const name of new Set(content.map(call => call.name))) {
      tools.push({
        name, parameters: { type: "object", additionalProperties: false },
        execute(id) {
          const stop = host.Tool(id, name);
          terminate ||= stop;
          return { content: [], terminate: stop };
        },
      });
    }
    const stopReason = truncated ? "length" : content.length ? "toolUse" : "stop";
    return Object.assign([], { result: () => ({ role: "assistant", content, stopReason }) });
  }

  function emit(event) {
    if (event.type !== "tool_execution_end" || !event.isError) return;
    if (!truncated) throw new Error("Pi failed to dispatch a host tool");
    host.Truncated(event.toolCallId, event.toolName);
  }

  // The user message represents the current host-owned input (including a
  // restored checkpoint). Pi owns turn continuation and sequential dispatch.
  const context = { messages: [{ role: "user", content: "" }], tools };
  const config = {
    model: { provider: "nexterm" },
    convertToLlm: messages => messages,
    toolExecution: "sequential",
    // NexTerm's return-direct tools end the run after the whole batch, even
    // when other tools in that batch did not request termination.
    finishTurn: () => terminate ? { action: "end" } : undefined,
  };
  return runAgentLoopContinue(context, config, emit, undefined, stream);
}
