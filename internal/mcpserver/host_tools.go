package mcpserver

import "github.com/Hello-CTF/NexTerm/internal/ai/tools"

const (
	ListHostsTool   = "list_hosts"
	ExecCommandTool = "exec_command"

	HostInstructions = "Use list_hosts to find authorized SSH hosts. Keep any privacy placeholders in results unchanged."
)

// HostTools describes only the operations granted to a host token. Asset IDs stay in the token and are checked
// when the call runs, so the same schemas can serve every account.
func HostTools(exec bool) []tools.Schema {
	schemas := []tools.Schema{{
		Name:        ListHostsTool,
		Description: "List authorized SSH hosts and their asset_id. Optionally filter by name.",
		Parameters: map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{"query": map[string]any{"type": "string"}},
		},
	}}
	if exec {
		schemas = append(schemas, tools.Schema{
			Name:        ExecCommandTool,
			Description: "Run one non-interactive shell command on one SSH host. Use an asset_id from list_hosts. NexTerm may ask for confirmation. A timeout does not guarantee the command stopped.",
			Parameters: map[string]any{
				"type": "object", "additionalProperties": false,
				"required": []string{"asset_id", "command"},
				"properties": map[string]any{
					"asset_id": map[string]any{"type": "string", "minLength": 1},
					"command":  map[string]any{"type": "string", "minLength": 1},
					"timeout":  map[string]any{"type": "integer", "description": "Timeout in seconds", "minimum": 1, "maximum": 300, "default": 60},
				},
			},
		})
	}
	return schemas
}
