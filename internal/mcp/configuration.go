package mcp

import (
	"maps"
	"time"

	"kamacu/internal/quota"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerConfigurationTools(s *mcp.Server, b *bridge) {
	host := b.withTimeout(2 * time.Minute)
	b.tool(s, "get_settings", readOnly, "Read preferences and defaults. ide_editor lists all preset options and detected editors on the Kamacu host. Automatic mode (auto) uses the first detected editor.", object(nil), b.endpoint("GET /api/settings"))
	b.tool(s, "set_setting", destructive|idempotent|openWorld, "Save a single preference, including shell, branch template, retention, GitHub, notifications or prompts. Diff uses ide_editor, ide_ssh_host (blank for local) and ide_url_template ({path}, {file}, {line}, {host}) for custom editors. Read get_settings first. Reset by passing its default value.",
		object(fields{"key": nonempty("Setting key returned by get_settings."), "value": str("Setting as a string, including serialized JSON for custom prompts.")}, "key", "value"),
		b.endpoint("PUT /api/settings/{key}"))
	b.tool(s, "get_global", readOnly, "Read the Scratchpad root, selected agent and live session counts.", object(nil), b.endpoint("GET /api/global"))
	b.tool(s, "get_assistant", readOnly, "Read the Kamacu assistant's selected agent and startup prompts keyed by agent ID.", object(nil), b.endpoint("GET /api/assistant"))
	b.tool(s, "update_assistant", destructive|idempotent|openWorld, "Select an agent and save its startup prompt for the next assistant launch. Obtain approval before changing the command sent to a terminal. An empty prompt means manual input.",
		object(fields{"agent_id": integer(1, "Agent from list_agents."), "prompt": str("Startup text or slash command, up to 4096 characters.")}, "agent_id", "prompt"), b.endpoint("PUT /api/assistant"))
	b.tool(s, "update_global", destructive|openWorld, "Change Scratchpad settings. Use either root_path or repo. Check get_global for live sessions before changing roots.",
		object(fields{"root_path": str("Absolute local directory or empty to clear."), "repo": nonempty("GitHub repository for a managed clone."), "agent_id": integer(1, "Scratchpad agent.")}),
		host.endpoint("PUT /api/global"))
	b.tool(s, "list_integrations", readOnly, "Inspect the managed agent integrations on the server host.", object(nil), b.endpoint("GET /api/integrations"))
	b.tool(s, "manage_integration", destructive|openWorld, "Enable, repair or remove Kamacu's managed MCP and instruction entries in the selected client's user configuration. Confirm host changes first.",
		object(fields{"engine": enum("claude", "codex", "opencode", "pi", "antigravity"), "action": enum("enable", "repair", "remove")}, "engine", "action"),
		host.endpoint("POST /api/integrations/{engine}/{action}"))
	b.tool(s, "get_usage", readOnly|openWorld, "Read one provider's quota and usage on this host. Defaults to Claude. Check state for availability.",
		object(fields{"provider": enum(quota.ProviderIDs()...), "refresh": boolean("Request fresh usage.")}), host.endpoint("GET /api/usage"))
	b.tool(s, "get_telegram", readOnly, "Read Telegram bot, pairing and delivery status without the bot token.", object(nil), b.endpoint("GET /api/telegram"))
	b.tool(s, "configure_telegram", destructive|openWorld,
		"Enable, pair, pause (disable) or disconnect Telegram. Requires explicit approval. Initial setup reads KAMACU_TELEGRAM_BOT_TOKEN from the MCP process. Never include a token in arguments. Share a pairing link only with the user.",
		object(fields{"action": enum("enable", "pair", "disable", "disconnect")}, "action"),
		host.endpoint("PUT /api/telegram", func(a arguments) error {
			if a["action"] == "enable" {
				a["token"] = b.telegramToken
			}
			return nil
		}))
	b.tool(s, "get_health", readOnly, "Check Kamacu connectivity and the running server version.", object(nil), b.endpoint("GET /api/healthz"))
	b.tool(s, "get_update_status", readOnly|openWorld, "Read the running version, release check result, update offer and installation progress. While checking, poll without refresh.",
		object(fields{"refresh": boolean("Check GitHub now, even on development builds. Never installs an update.")}), b.endpoint("GET /api/update"))
	b.tool(s, "install_update", destructive|openWorld, "Install the offered release and restart Kamacu. Requires explicit approval for that version. Check get_update_status and get_health, including after a disconnect.",
		object(fields{"version": nonempty("Exact offered version from get_update_status.")}, "version"), host.endpoint("POST /api/update"))
}

func registerAgentTools(s *mcp.Server, b *bridge) {
	agentID := integer(1, "Agent ID from list_agents.")
	agent := object(fields{"agent_id": agentID}, "agent_id")
	engine := enum("claude", "codex", "opencode", "pi", "antigravity", "custom")
	models := array(nonempty("Model ID."), 0)
	models["maxItems"] = 200
	config := fields{
		"name": nonempty("Unique agent name."), "command": nonempty("Launch command on the server."),
		"models": models, "model_argument": str("Model flag template, for example --model {{model}}."),
		"model_discovery_command": str("Optional command to list supported models."),
	}
	changes := maps.Clone(config)
	changes["agent_id"] = agentID
	changes["engine"] = engine
	changes["extra_params"] = str("Extra launch parameters where supported.")
	b.tool(s, "list_agents", readOnly, "List configured agents, executable availability, model options and the global default.", object(nil), b.endpoint("GET /api/agents"))
	b.tool(s, "list_agent_statuses", readOnly, "Read task agent activity, live sessions, monitoring state and resume availability.", object(nil), b.endpoint("GET /api/agents/status"))
	b.tool(s, "create_agent", additive|openWorld, "Register a custom agent and its host commands with the user's approval. Does not launch it.",
		object(config, "name", "command"), b.endpoint("POST /api/agents"))
	b.tool(s, "update_agent", destructive|openWorld, "Change supplied agent settings and commands. System engines are locked. Custom agents can switch between custom and claude.",
		object(changes, "agent_id"), b.endpoint("PATCH /api/agents/{agent_id}"))
	b.tool(s, "delete_agent", destructive, "Remove a custom agent after user approval. Kamacu checks protected agents and references.", agent, b.endpoint("DELETE /api/agents/{agent_id}"))
	b.tool(s, "set_default_agent", destructive|idempotent, "Set the global default agent.", agent, b.endpoint("POST /api/agents/{agent_id}/default"))
	b.tool(s, "discover_agent_models", destructive|openWorld, "Execute model discovery on the server, without saving suggestions. Confirm the exact command and provider with the user before execution.",
		object(fields{"engine": engine, "command": config["command"], "model_discovery_command": config["model_discovery_command"]}, "engine"),
		b.withTimeout(time.Minute).endpoint("POST /api/agents/discover-models"))
}

func registerMonitorTools(s *mcp.Server, b *bridge) {
	profile := object(fields{
		"id": integer(0, "Saved profile ID. Omit or set to 0 for a new profile."), "revision": integer(0, "Saved revision."),
		"name": nonempty("Profile name."), "backend": enum("claude_cli", "codex_cli", "openai_compatible", "anthropic_api"),
		"model": str("Model ID, required for APIs."), "endpoint": str("Trusted API base URL without credentials or query."),
		"executable": str("CLI executable on the host."), "credential_env": fields{"type": "string", "pattern": "^([A-Za-z_][A-Za-z0-9_]*)?$", "description": "Provider credential environment variable name on the server. Never enter the secret itself."},
	}, "name", "backend")
	b.tool(s, "get_monitor", readOnly, "Read model profiles, usage, default and workspace monitoring selections.", object(nil), b.endpoint("GET /api/monitor"))
	b.tool(s, "save_monitor_profile", destructive|openWorld, "Create or fully replace a model profile. Confirm the host executable or API endpoint and credential source. Monitoring may send terminal text to this provider.", profile,
		b.endpoint("POST /api/monitor/profiles"))
	b.tool(s, "test_monitor_profile", destructive|openWorld, "Run a sample classification without saving. This executes the specified CLI or sends an authenticated request to the specified API. Confirm the destination and credential source first.", profile,
		b.withTimeout(35*time.Second).endpoint("POST /api/monitor/test"))
	b.tool(s, "delete_monitor_profile", destructive, "Delete an unused monitoring profile after user approval.", object(fields{"profile_id": integer(1, "ID from get_monitor.")}, "profile_id"),
		b.endpoint("DELETE /api/monitor/profiles/{profile_id}"))
	b.tool(s, "set_monitor_selection", destructive|idempotent|openWorld, "Choose the monitoring profile that receives terminal text. Omit workspace_id to change the global default.",
		object(fields{"profile_id": optionalID("Profile ID, or null to clear a workspace override."), "workspace_id": integer(0, "Workspace ID. Zero selects the global default.")}, "profile_id"),
		b.endpoint("PUT /api/monitor/selection"))
}
